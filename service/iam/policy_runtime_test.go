package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

type policySeed struct{ NextArn, NextName, NextPath *string }
type policySeedOutput struct{ Arn, Name, Path *string }

func (s *policySeed) Run(context.Context, any) (*policySeedOutput, error) {
	return &policySeedOutput{Arn: s.NextArn, Name: s.NextName, Path: s.NextPath}, nil
}

type policyCloud struct {
	endpoint string
	mu       sync.Mutex
	calls    []url.Values
}

func newPolicyCloud(t *testing.T) *policyCloud {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	cloud := &policyCloud{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		cloud.mu.Lock()
		cloud.calls = append(cloud.calls, r.PostForm)
		cloud.mu.Unlock()
		action := r.PostForm.Get("Action")
		fields := ""
		switch action {
		case "ListPolicies":
			fields = `<Policies><member><Arn>arn:aws:iam::aws:policy/selected</Arn>` +
				`<PolicyName>Canonical</PolicyName></member></Policies><IsTruncated>false</IsTruncated>`
		case "GetPolicy":
			fields = `<Policy><Arn>arn:aws:iam::aws:policy/canonical</Arn>` +
				`<PolicyName>Canonical</PolicyName>` +
				`<DefaultVersionId>v2</DefaultVersionId></Policy>`
		case "GetPolicyVersion":
			fields = `<PolicyVersion><Document>%7B%22z%22%3A1%2C%22a%22%3A2%7D</Document></PolicyVersion>`
		default:
			t.Errorf("unexpected action %q", action)
		}
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprintf(w, "<%[1]sResponse><%[1]sResult>%s</%[1]sResult></%[1]sResponse>", action, fields)
	}))
	t.Cleanup(server.Close)
	cloud.endpoint = server.URL
	return cloud
}

func (c *policyCloud) take() []url.Values {
	c.mu.Lock()
	defer c.mu.Unlock()
	got := c.calls
	c.calls = nil
	return got
}

func (c *policyCloud) requireReads(t *testing.T, n int) {
	t.Helper()
	var want []url.Values
	for range n {
		want = append(want,
			url.Values{"Action": {"ListPolicies"}, "Version": {"2010-05-08"}, "PathPrefix": {"/team/"}},
			url.Values{"Action": {"GetPolicy"}, "Version": {"2010-05-08"},
				"PolicyArn": {"arn:aws:iam::aws:policy/selected"}},
			url.Values{"Action": {"GetPolicyVersion"}, "Version": {"2010-05-08"},
				"PolicyArn": {"arn:aws:iam::aws:policy/canonical"}, "VersionId": {"v2"}})
	}
	require.Equal(t, want, c.take())
}

func policyLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	libraries := roleLookupLibraries(t)
	lib := libraries["iam"]
	schema := lib.Schema.DataSources["policy"]
	require.NotNil(t, schema)
	lib.Constraints["data-source.policy"] = schema.Constraints
	libraries["test"].Actions["policy-seed"] = runtime.MakeAction[policySeed, *policySeedOutput, any]()
	return libraries
}

func policyExecutor(t *testing.T, fixture string, cloud *policyCloud,
	libraries map[string]*runtime.Library) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata", "ub", "policy", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, err := syntax.ParseSource(path, source)
	require.NoError(t, err)
	store, err := local.NewStore(t.TempDir(), "policy", "test", encrypters.Noop{})
	require.NoError(t, err)
	body := &file.Factory.Body
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(*body, libraries), SyntaxSource: body,
		Libraries: libraries, Store: store,
		Inputs: map[string]any{"endpoint": cloud.endpoint, "arn": nil, "name": nil, "path": "/team/"}}
}

func policySaved(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	body, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}

type policyInvalid struct {
	name, field string
	value       any
	rule        string
}

func policyInvalidInputs() []policyInvalid {
	return []policyInvalid{
		{"empty path", "path", "", "constraints[1] (predicate)"},
		{"invalid path", "path", "/team//", "constraints[1] (predicate)"},
		{"long path", "path", "/" + strings.Repeat("a", 511) + "/", "constraints[2] (predicate)"},
		{"ARN conflicts with path", "arn", "", "constraints[0] (forbidden-with)"},
	}
}
func requirePolicyViolation(t *testing.T, err error, rule string) {
	t.Helper()
	require.ErrorContains(t, err, "data-source.lookup: schema: "+rule)
}

func TestPolicyLookupNativePlanAndSaved(t *testing.T) {
	cloud := newPolicyCloud(t)
	libraries := policyLibraries(t)
	executor := policyExecutor(t, "evaluated", cloud, libraries)
	initial := policySaved(t, executor)
	require.Equal(t, runtime.DecisionRead, roleLookupStep(t, initial, "data-source.lookup").Decision)
	got, err := executor.ApplyPlan(t.Context(), initial)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"name": "Canonical"}, got.Outputs)
	cloud.requireReads(t, 2)
	unchanged := policySaved(t, executor)
	require.Equal(t, runtime.DecisionNoOp, roleLookupStep(t, unchanged, "resource.consumer").Decision)
	require.Equal(t, `{"a":2,"z":1}`,
		roleLookupStep(t, unchanged, "data-source.lookup").ObservedOutputs["document"])
	_, err = executor.ApplyPlan(t.Context(), unchanged)
	require.NoError(t, err)
	cloud.requireReads(t, 2)
	for _, tc := range policyInvalidInputs() {
		t.Run(tc.name, func(t *testing.T) {
			executor.Inputs = map[string]any{"endpoint": cloud.endpoint,
				"arn": nil, "name": nil, "path": "/team/"}
			executor.Inputs[tc.field] = tc.value
			_, err := executor.Plan(t.Context())
			requirePolicyViolation(t, err, tc.rule)
			cloud.requireReads(t, 0)
			executor.Inputs = map[string]any{"endpoint": cloud.endpoint,
				"arn": nil, "name": nil, "path": "/team/"}
			saved := policySaved(t, executor)
			require.Equal(t, runtime.DecisionNoOp, roleLookupStep(t, saved, "resource.consumer").Decision)
			cloud.requireReads(t, 1)
			saved.Inputs[tc.field] = tc.value
			executor.Inputs = nil
			_, err = executor.ApplyPlan(t.Context(), saved)
			requirePolicyViolation(t, err, tc.rule)
			cloud.requireReads(t, 0)
		})
	}
}

func TestPolicyLookupNativeDeferred(t *testing.T) {
	cloud := newPolicyCloud(t)
	libraries := policyLibraries(t)
	for _, tc := range append(policyInvalidInputs(), policyInvalid{name: "valid"}) {
		t.Run(tc.name, func(t *testing.T) {
			executor := policyExecutor(t, "deferred", cloud, libraries)
			if tc.field != "" {
				executor.Inputs[tc.field] = tc.value
			}
			saved := policySaved(t, executor)
			step := roleLookupStep(t, saved, "data-source.lookup")
			require.Equal(t, runtime.DecisionRead, step.Decision)
			require.Equal(t, map[string][]string{"arn": {"action.seed.arn"},
				"policy-name": {"action.seed.name"}, "path-prefix": {"action.seed.path"}},
				step.UnresolvedInputs)
			require.Nil(t, step.ObservedOutputs)
			cloud.requireReads(t, 0)
			got, err := executor.ApplyPlan(t.Context(), saved)
			if tc.field != "" {
				requirePolicyViolation(t, err, tc.rule)
				cloud.requireReads(t, 0)
				return
			}
			require.NoError(t, err)
			require.Equal(t, map[string]any{"name": "Canonical"}, got.Outputs)
			cloud.requireReads(t, 1)
		})
	}
}

func TestPolicyLookupCompiledSavedEnvelope(t *testing.T) {
	cloud := newPolicyCloud(t)
	build := t.TempDir()
	module, unobin := libraryModuleRoot(t), unobinModuleRoot(t)
	result, err := compile.RunResult(compile.Options{
		FactoryPath: filepath.Join("testdata", "ub", "policy", "compiled", "factory.ub"),
		OutDir:      build, CLIVersion: "v0.13.0", GoVersion: "1.26.2", Build: true,
		StackName: "policy", Version: "v0.0.0", ReplaceUnobin: unobin.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	source, err := os.ReadFile(filepath.Join("testdata", "ub", "policy", "compiled", "config.ub"))
	require.NoError(t, err)
	config := strings.ReplaceAll(string(source), "__ENDPOINT__", cloud.endpoint)
	config = strings.ReplaceAll(config, "__REVISION__", result.ContentRevision)
	require.NoError(t, os.WriteFile(filepath.Join(build, "config.ub"), []byte(config), 0o600))
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = build
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}
	run("plan", "-c", "config.ub", "-o", "saved.ubp")
	body, err := os.ReadFile(filepath.Join(build, "saved.ubp"))
	require.NoError(t, err)
	open := func() *runtime.PlanFile {
		t.Helper()
		saved, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	require.Equal(t, runtime.DecisionRead, roleLookupStep(t, open(), "data-source.lookup").Decision)
	run("apply", "saved.ubp")
	cloud.requireReads(t, 2)
	run("plan", "-c", "config.ub", "-o", "saved.ubp")
	body, err = os.ReadFile(filepath.Join(build, "saved.ubp"))
	require.NoError(t, err)
	cloud.requireReads(t, 1)
	for _, tc := range policyInvalidInputs() {
		t.Run(tc.name, func(t *testing.T) {
			saved := open()
			saved.Inputs[tc.field] = tc.value
			encoded, err := json.Marshal(saved)
			require.NoError(t, err)
			envelope, err := state.Seal(encoded, state.PayloadTypePlan, encrypters.Noop{})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(build, "invalid.ubp"), envelope, 0o600))
			cmd := exec.CommandContext(t.Context(), result.BinaryPath, "apply", "invalid.ubp")
			cmd.Dir = build
			out, err := cmd.CombinedOutput()
			require.Error(t, err, string(out))
			require.Contains(t, string(out), "data-source.lookup")
			require.Contains(t, string(out), tc.rule)
			cloud.requireReads(t, 0)
		})
	}
}
