package dynamodb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

type tableConsumer struct {
	URI string `ub:"uri"`
}

func (r *tableConsumer) Create(context.Context, any) (*tableConsumer, error) {
	return r, nil
}

func (*tableConsumer) Read(
	_ context.Context, _ any, prior runtime.Prior[tableConsumer, *tableConsumer, any],
) (*tableConsumer, error) {
	return prior.Outputs, nil
}

func (r *tableConsumer) Update(
	context.Context, any, runtime.Prior[tableConsumer, *tableConsumer, any],
) (*tableConsumer, error) {
	return r, nil
}

func (*tableConsumer) Delete(
	context.Context, any, runtime.Prior[tableConsumer, *tableConsumer, any],
) error {
	return nil
}

type tableSeed struct{ Name *string }
type tableSeedOutput struct{ Value *string }

func (r *tableSeed) Run(context.Context, any) (*tableSeedOutput, error) {
	return &tableSeedOutput{Value: r.Name}, nil
}

type tableRequest struct {
	operation string
	body      map[string]any
}

type tableEndpoint struct {
	url   string
	mu    sync.Mutex
	calls []tableRequest
	arn   string
}

func tableTestEndpoint(t *testing.T) *tableEndpoint {
	t.Helper()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "fake-access-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-secret-key")
	t.Setenv("AWS_SESSION_TOKEN", "")
	api := &tableEndpoint{arn: "arn"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/", r.URL.RequestURI())
		require.Contains(t, r.Header.Get("Authorization"), "Credential=fake-access-key/")
		require.Contains(t, r.Header.Get("Authorization"), "/us-gov-west-1/dynamodb/aws4_request")
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "DynamoDB_20120810.")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.mu.Lock()
		defer api.mu.Unlock()
		api.calls = append(api.calls, tableRequest{operation, body})
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		var response any
		switch operation {
		case "DescribeTable":
			response = map[string]any{"Table": map[string]any{
				"TableName": "returned", "TableArn": api.arn,
			}}
		case "DescribeContinuousBackups", "DescribeTimeToLive":
			response = map[string]any{}
		case "ListTagsOfResource":
			response = map[string]any{"Tags": []any{
				map[string]any{"Key": "ordinary", "Value": "value"},
				map[string]any{"Key": "empty", "Value": ""},
				map[string]any{"Key": "aws:hidden", "Value": "reserved"},
			}}
		default:
			t.Errorf("unexpected operation %q", operation)
		}
		require.NoError(t, json.NewEncoder(w).Encode(response))
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (a *tableEndpoint) requireReads(t *testing.T, names ...string) {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	var want []tableRequest
	for _, name := range names {
		want = append(want,
			tableRequest{"DescribeTable", map[string]any{"TableName": name}},
			tableRequest{"DescribeContinuousBackups", map[string]any{"TableName": "returned"}},
			tableRequest{"DescribeTimeToLive", map[string]any{"TableName": "returned"}},
			tableRequest{"ListTagsOfResource", map[string]any{"ResourceArn": a.arn}},
		)
	}
	require.Equal(t, want, a.calls)
	a.calls = nil
}

func tableRuntimeLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.Schema = readLibrarySchema(t)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"data-source.table": lib.Schema.DataSources["table"].Constraints,
	}
	return map[string]*runtime.Library{
		"dynamodb": lib,
		"test": {
			Resources: map[string]runtime.ResourceRegistration{
				"value": runtime.MakeResource(runtime.ResourceDefinition[
					tableConsumer, *tableConsumer, any,
				]{SchemaVersion: 1}),
			},
			Actions: map[string]runtime.ActionRegistration{
				"seed": runtime.MakeAction[tableSeed, *tableSeedOutput, any](),
			},
		},
	}
}

func tableExecutor(
	t *testing.T, fixture string, api *tableEndpoint, libs map[string]*runtime.Library,
	store *local.Store, input any,
) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata", "ub", "table-lookup", "runtime", fixture, "factory.ub")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, data)
	require.NoError(t, err)
	body := file.Factory.Body
	return &runtime.Executor{
		DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body, Libraries: libs,
		Inputs: map[string]any{"endpoint": api.url, "lookup": input}, Store: store,
	}
}

func tableSavedPlan(t *testing.T, exec *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := exec.Plan(t.Context())
	require.NoError(t, err)
	encoded, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded,
		func(*runtime.StateRef) (encrypt.Encrypter, error) { return encrypters.Noop{}, nil })
	require.NoError(t, err)
	return saved
}

func tableStep(t *testing.T, plan *runtime.PlanFile, address string) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == address {
			return step
		}
	}
	t.Fatalf("missing plan step %s", address)
	return runtime.PlanStep{}
}

func requireTableOutputs(t *testing.T, got map[string]any) {
	t.Helper()
	require.Equal(t, map[string]any{
		"table-name": "returned", "table-arn": "arn", "deletion-protection-enabled": false,
		"attribute-definitions": []any{}, "billing-mode-summary": map[string]any{
			"billing-mode": "PROVISIONED",
		},
		"provisioned-throughput": nil, "hash-key": "", "range-key": "",
		"local-secondary-indexes": []any{}, "global-secondary-indexes": []any{},
		"on-demand-throughput": nil, "warm-throughput": nil,
		"stream-specification": map[string]any{"stream-enabled": false, "stream-view-type": ""},
		"latest-stream-arn":    "", "latest-stream-label": "", "sse-description": nil,
		"replicas": []any{}, "table-class-summary": map[string]any{"table-class": "STANDARD"},
		"point-in-time-recovery": map[string]any{"enabled": false, "recovery-period-in-days": int64(0)},
		"ttl":                    map[string]any{"enabled": false, "attribute-name": ""},
		"tags":                   map[string]any{"ordinary": "value", "empty": ""},
	}, got)
}

func requireTableNameRule(t *testing.T, err error) {
	t.Helper()
	require.ErrorContains(t, err, "data-source.lookup: schema: constraints[0] (predicate)")
	require.ErrorContains(t, err, "name is required")
}

func TestTableLookupNativeLifecycle(t *testing.T) {
	api := tableTestEndpoint(t)
	libs := tableRuntimeLibraries(t)
	store, err := local.NewStore(t.TempDir(), "lookup", "test", encrypters.Noop{})
	require.NoError(t, err)
	executor := tableExecutor(t, "resolved", api, libs, store, "selector")
	initial := tableSavedPlan(t, executor)
	require.Equal(t, runtime.DecisionCreate,
		tableStep(t, initial, "resource.consumer").Decision)
	applied, err := executor.ApplyPlan(t.Context(), initial)
	require.NoError(t, err)
	requireTableOutputs(t, applied.Outputs)
	api.requireReads(t, "selector", "selector")

	unchanged := tableSavedPlan(t, executor)
	require.Equal(t, runtime.DecisionNoOp, tableStep(t, unchanged, "resource.consumer").Decision)
	requireTableOutputs(t, tableStep(t, unchanged, "data-source.lookup").ObservedOutputs)
	applied, err = executor.ApplyPlan(t.Context(), unchanged)
	require.NoError(t, err)
	requireTableOutputs(t, applied.Outputs)
	api.requireReads(t, "selector", "selector")

	invalid := tableExecutor(t, "resolved", api, libs, store, nil)
	_, err = invalid.Plan(t.Context())
	requireTableNameRule(t, err)
	api.requireReads(t)
	saved := tableSavedPlan(t, executor)
	require.Equal(t, runtime.DecisionNoOp, tableStep(t, saved, "resource.consumer").Decision)
	api.requireReads(t, "selector")
	_, err = invalid.ApplyPlan(t.Context(), saved)
	requireTableNameRule(t, err)
	api.requireReads(t)

	drift := tableSavedPlan(t, executor)
	api.requireReads(t, "selector")
	api.mu.Lock()
	api.arn = "changed-arn"
	api.mu.Unlock()
	_, err = executor.ApplyPlan(t.Context(), drift)
	require.ErrorContains(t, err, "data source data-source.lookup changed since the plan was computed")
	api.requireReads(t, "selector")

	snapshot, err := store.Current()
	require.NoError(t, err)
	snapshot.Find("data-source.lookup").Inputs["name"] = nil
	revision, err := store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, store.SetCurrent(revision))
	invalid.Destroy = true
	_, err = invalid.ApplyPlan(t.Context(), tableSavedPlan(t, invalid))
	require.NoError(t, err)
	api.requireReads(t)
}

func TestTableLookupNativeDeferred(t *testing.T) {
	api := tableTestEndpoint(t)
	libs := tableRuntimeLibraries(t)
	for _, input := range []any{"", "selector", nil} {
		store, err := local.NewStore(t.TempDir(), "lookup", "test", encrypters.Noop{})
		require.NoError(t, err)
		executor := tableExecutor(t, "deferred", api, libs, store, input)
		saved := tableSavedPlan(t, executor)
		ds := tableStep(t, saved, "data-source.lookup")
		require.Equal(t, map[string][]string{"name": {"action.seed.value"}}, ds.UnresolvedInputs)
		require.Nil(t, ds.ObservedOutputs)
		api.requireReads(t)
		applied, err := executor.ApplyPlan(t.Context(), saved)
		if input == nil {
			requireTableNameRule(t, err)
			api.requireReads(t)
			continue
		}
		require.NoError(t, err)
		requireTableOutputs(t, applied.Outputs)
		api.requireReads(t, input.(string))
	}
}

func TestTableLookupCompiledCLIEnvelope(t *testing.T) {
	api := tableTestEndpoint(t)
	dir := tableLookupBuild(t, "cli")
	config, err := os.ReadFile(filepath.Join("testdata", "ub", "table-lookup", "cli", "config.ub"))
	require.NoError(t, err)
	config = []byte(strings.ReplaceAll(string(config), "ENDPOINT", api.url))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.ub"), config, 0o600))
	binary := filepath.Join(dir, "cli")
	command := exec.CommandContext(t.Context(), binary, "plan", "-c", "config.ub", "-o", "saved.json",
		"--allow-version-mismatch")
	command.Dir = dir
	out, err := command.CombinedOutput()
	require.NoError(t, err, "%s", out)
	encoded, err := os.ReadFile(filepath.Join(dir, "saved.json"))
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded,
		func(*runtime.StateRef) (encrypt.Encrypter, error) { return encrypters.Noop{}, nil })
	require.NoError(t, err)
	requireTableOutputs(t, tableStep(t, saved, "data-source.lookup").ObservedOutputs)
	api.requireReads(t, "selector")
	command = exec.CommandContext(t.Context(), binary, "apply", "saved.json")
	command.Dir = dir
	out, err = command.CombinedOutput()
	require.NoError(t, err, "%s", out)
	api.requireReads(t, "selector")
}
