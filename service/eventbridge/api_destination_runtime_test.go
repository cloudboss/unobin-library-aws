package eventbridge

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/check"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const destinationConnection = "arn:aws:events:us-east-1:123456789012:connection/test/id"

type destinationAPI struct {
	mu           sync.Mutex
	calls        []busPolicyRequest
	destinations map[string]map[string]any
	regions      []string
	failRead     bool
}

func destinationEndpoint(t *testing.T) (string, *destinationAPI) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	api := &destinationAPI{destinations: map[string]map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AWSEvents.")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.calls = append(api.calls, busPolicyRequest{operation, body})
		api.regions = append(api.regions, strings.Split(r.Header.Get("Authorization"), "/")[2])
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		name, _ := body["Name"].(string)
		switch operation {
		case "CreateApiDestination":
			body = maps.Clone(body)
			body["ApiDestinationArn"] = "arn:aws:events:us-east-1:123456789012:api-destination/" + name
			api.destinations[name] = body
			_, _ = w.Write([]byte(`{"ApiDestinationArn":"ignored"}`))
		case "UpdateApiDestination":
			maps.Copy(api.destinations[name], body)
			_, _ = w.Write([]byte(`{}`))
		case "DescribeApiDestination":
			if api.failRead {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"__type":"InternalException","message":"read failed"}`))
				return
			}
			if api.destinations[name] == nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"__type":"ResourceNotFoundException"}`))
				return
			}
			require.NoError(t, json.NewEncoder(w).Encode(api.destinations[name]))
		case "DeleteApiDestination":
			delete(api.destinations, name)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, api
}

func (api *destinationAPI) mutations() []busPolicyRequest {
	api.mu.Lock()
	defer api.mu.Unlock()
	var calls []busPolicyRequest
	for _, call := range api.calls {
		if call.Operation != "DescribeApiDestination" {
			calls = append(calls, call)
		}
	}
	api.calls = nil
	return calls
}

func destinationExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(),
		"github.com/cloudboss/unobin-library-aws//service/eventbridge")
	lib.Schema = readLibrarySchema(t)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.api-destination": lib.Schema.Resources["api-destination"].Constraints,
	}
	lib.Defaults = map[string][]lang.DefaultSpec{
		"resource.api-destination": lib.Schema.Resources["api-destination"].Defaults,
	}
	libs := map[string]*runtime.Library{"eventbridge": lib,
		"test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[putEventsSeed, map[string]any, *awscfg.Configuration](),
		}}}
	path := filepath.Join("testdata", "ub", "api-destination", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	checker := check.NewSyntax(body, libs, nil, "")
	require.NoError(t, checker.References(nil).Err())
	require.NoError(t, checker.LiteralConstraints().Err())
	store, err := local.NewStore(t.TempDir(), "destination", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: checker.DAG(), SyntaxSource: &body, Libraries: libs, Store: store,
		Factory: state.FactoryInfo{Name: "destination", Version: "v0", ContentRevision: "test"}}
}

func destinationInputs(endpoint string) map[string]any {
	return map[string]any{"endpoint": endpoint, "region": "us-east-1", "name": "old",
		"connection": destinationConnection, "method": "POST", "url": "https://endpoint.invalid",
		"description": "initial", "rate": int64(300), "trigger": "first"}
}

func destinationCall(operation, name string) busPolicyRequest {
	return busPolicyRequest{operation, map[string]any{"Name": name,
		"ConnectionArn": destinationConnection, "HttpMethod": "POST",
		"InvocationEndpoint": "https://endpoint.invalid", "Description": "initial",
		"InvocationRateLimitPerSecond": float64(300)}}
}

func destinationStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.destination" {
			return step
		}
	}
	t.Fatal("missing destination step")
	return runtime.PlanStep{}
}

var destinationInvalid = []struct {
	name, field string
	value       any
	diagnostic  string
}{
	{"null name", "name", nil, "name is required"},
	{"empty name", "name", "", "name must be 1-64 bytes"},
	{"long name", "name", strings.Repeat("x", 65), "name must be 1-64 bytes"},
	{"invalid prefix", "name", "!bad", "name must start"},
	{"null connection", "connection", nil, "connection-arn is required"},
	{"null method", "method", nil, "http-method is required"},
	{"lowercase method", "method", "post", "http-method must be"},
	{"unknown method", "method", "UNKNOWN", "http-method must be"},
	{"null endpoint", "url", nil, "invocation-endpoint is required"},
	{"long description", "description", strings.Repeat("é", 257), "512 bytes"},
	{"null rate", "rate", nil, "field \"invocation-rate-limit-per-second\": required but is null"},
	{"zero rate", "rate", int64(0), "must be at least 1"},
	{"negative rate", "rate", int64(-1), "must be at least 1"},
}

func TestApiDestinationNativeLifecycle(t *testing.T) {
	endpoint, api := destinationEndpoint(t)
	executor := destinationExecutor(t, "evaluated")
	executor.Inputs = destinationInputs(endpoint)
	_, err := executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{destinationCall("CreateApiDestination", "old")},
		api.mutations())
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": "old",
		"api-destination-arn": "arn:aws:events:us-east-1:123456789012:api-destination/old",
		"connection-arn":      destinationConnection, "http-method": "POST",
		"invocation-endpoint": "https://endpoint.invalid", "description": "initial",
		"invocation-rate-limit-per-second": int64(300)}, snapshot.Find("resource.destination").Outputs)
	saved := savedArchivePlan(t, executor)
	require.Equal(t, runtime.DecisionNoOp, destinationStep(t, saved).Decision)
	executor.Inputs = nil
	_, err = executor.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	assert.Empty(t, api.mutations())
	for _, tt := range destinationInvalid {
		t.Run(tt.name, func(t *testing.T) {
			executor.Inputs = destinationInputs(endpoint)
			saved := savedArchivePlan(t, executor)
			require.Equal(t, runtime.DecisionNoOp, destinationStep(t, saved).Decision)
			executor.Inputs[tt.field] = tt.value
			_, err := executor.Plan(t.Context())
			require.ErrorContains(t, err, tt.diagnostic)
			require.ErrorContains(t, err, "resource.destination")
			if tt.field != "rate" || tt.value != nil {
				require.ErrorContains(t, err, "constraints[")
			}
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, tt.diagnostic)
			if tt.field != "rate" || tt.value != nil {
				require.ErrorContains(t, err, "constraints[")
			}
			assert.Empty(t, api.mutations())
		})
	}
	executor.Inputs = destinationInputs(endpoint)
	api.mu.Lock()
	api.destinations["old"]["ConnectionArn"] = "drift"
	api.mu.Unlock()
	saved = savedArchivePlan(t, executor)
	require.Equal(t, runtime.DecisionUpdate, destinationStep(t, saved).Decision)
	_, err = executor.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{destinationCall("UpdateApiDestination", "old")},
		api.mutations())
	api.mu.Lock()
	delete(api.destinations, "old")
	api.mu.Unlock()
	saved = savedArchivePlan(t, executor)
	require.Equal(t, runtime.DecisionCreate, destinationStep(t, saved).Decision)
	_, err = executor.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{destinationCall("CreateApiDestination", "old")},
		api.mutations())
	snapshot, err = executor.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.destination").Inputs["name"] = "!historical"
	revision, err := executor.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, executor.Store.SetCurrent(revision))
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{{"DeleteApiDestination", map[string]any{"Name": "old"}}},
		api.mutations())
}

func TestApiDestinationNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		for _, tt := range append(destinationInvalid, struct {
			name, field string
			value       any
			diagnostic  string
		}{name: "valid"}) {
			t.Run(stage+" "+tt.name, func(t *testing.T) {
				endpoint, api := destinationEndpoint(t)
				executor := destinationExecutor(t, "deferred")
				executor.Inputs = destinationInputs(endpoint)
				if stage != "create" {
					_, err := executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
					require.NoError(t, err)
					api.mutations()
				}
				executor.Inputs["trigger"] = "second"
				if stage == "update" {
					executor.Inputs["description"] = "updated"
				}
				if stage == "replace" {
					executor.Inputs["name"] = "new"
				}
				if tt.field != "" {
					executor.Inputs[tt.field] = tt.value
				}
				saved := savedArchivePlan(t, executor)
				assert.Equal(t, map[string][]string{
					"name": {"action.seed.value.name"}, "connection-arn": {"action.seed.value.connection"},
					"http-method": {"action.seed.value.method"}, "invocation-endpoint": {"action.seed.value.url"},
					"description":                      {"action.seed.value.description"},
					"invocation-rate-limit-per-second": {"action.seed.value.rate"},
				}, destinationStep(t, saved).UnresolvedInputs)
				executor.Inputs = nil
				_, err := executor.ApplyPlan(t.Context(), saved)
				if tt.diagnostic != "" {
					require.ErrorContains(t, err, tt.diagnostic)
					require.ErrorContains(t, err, "resource.destination")
					if tt.field != "rate" || tt.value != nil {
						require.ErrorContains(t, err, "constraints[")
					}
					assert.Empty(t, api.mutations())
				} else {
					require.NoError(t, err)
					var want []busPolicyRequest
					switch stage {
					case "create":
						want = []busPolicyRequest{destinationCall("CreateApiDestination", "old")}
					case "replace":
						want = []busPolicyRequest{
							{"DeleteApiDestination", map[string]any{"Name": "old"}},
							destinationCall("CreateApiDestination", "new")}
					case "update":
						call := destinationCall("UpdateApiDestination", "old")
						call.Body["Description"] = "updated"
						want = []busPolicyRequest{call}
					}
					assert.Equal(t, want, api.mutations())
				}
			})
		}
	}
}

func TestApiDestinationNativeRemovalAndBoundaries(t *testing.T) {
	endpoint, api := destinationEndpoint(t)
	executor := destinationExecutor(t, "evaluated")
	executor.Inputs = destinationInputs(endpoint)
	executor.Inputs["rate"] = int64(1)
	_, err := executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
	require.NoError(t, err)
	call := destinationCall("CreateApiDestination", "old")
	call.Body["InvocationRateLimitPerSecond"] = float64(1)
	assert.Equal(t, []busPolicyRequest{call}, api.mutations())
	defaults := destinationExecutor(t, "default")
	defaults.Store, defaults.Inputs = executor.Store, destinationInputs(endpoint)
	defaults.Inputs["description"] = nil
	saved := savedArchivePlan(t, defaults)
	require.Equal(t, runtime.DecisionUpdate, destinationStep(t, saved).Decision)
	assert.Equal(t, int64(300), destinationStep(t, saved).Inputs["invocation-rate-limit-per-second"])
	_, err = defaults.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	call = destinationCall("UpdateApiDestination", "old")
	delete(call.Body, "Description")
	assert.Equal(t, []busPolicyRequest{call}, api.mutations())
	assert.Equal(t, "initial", api.destinations["old"]["Description"])
	require.Equal(t, runtime.DecisionNoOp,
		destinationStep(t, savedArchivePlan(t, defaults)).Decision)
	assert.Empty(t, api.mutations())
	for _, method := range []string{"POST", "GET", "HEAD", "OPTIONS", "PUT", "PATCH", "DELETE"} {
		executor.Inputs = destinationInputs(endpoint)
		executor.Inputs["name"] = "a!"
		executor.Inputs["method"] = method
		executor.Inputs["rate"] = int64(2147483648)
		executor.Inputs["description"] = strings.Repeat("é", 256)
		executor.Inputs["url"] = "literal endpoint"
		_, err := executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
		require.NoError(t, err)
		want := destinationCall("UpdateApiDestination", "a!")
		if method == "POST" {
			want.Operation = "CreateApiDestination"
		}
		want.Body["HttpMethod"] = method
		want.Body["InvocationRateLimitPerSecond"] = float64(-2147483648)
		want.Body["Description"] = strings.Repeat("é", 256)
		want.Body["InvocationEndpoint"] = "literal endpoint"
		calls := []busPolicyRequest{want}
		if method == "POST" {
			calls = append([]busPolicyRequest{
				{"DeleteApiDestination", map[string]any{"Name": "old"}}}, calls...)
		}
		assert.Equal(t, calls, api.mutations())
		require.Equal(t, runtime.DecisionNoOp,
			destinationStep(t, savedArchivePlan(t, executor)).Decision)
	}
}

func TestApiDestinationNativeRegionalReplacement(t *testing.T) {
	for _, savedRegion := range []bool{true, false} {
		t.Run(map[bool]string{true: "saved configuration", false: "saved ARN"}[savedRegion],
			func(t *testing.T) {
				oldEndpoint, oldAPI := destinationEndpoint(t)
				newEndpoint, newAPI := destinationEndpoint(t)
				executor := destinationExecutor(t, "evaluated")
				executor.Inputs = destinationInputs(oldEndpoint)
				_, err := executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
				require.NoError(t, err)
				oldAPI.mutations()
				if !savedRegion {
					snapshot, err := executor.Store.Current()
					require.NoError(t, err)
					snapshot.Find("resource.destination").Configuration.Members["region"] =
						state.Projection{Kind: state.ProjectionKnown, Type: "null"}
					revision, err := executor.Store.Write(snapshot)
					require.NoError(t, err)
					require.NoError(t, executor.Store.SetCurrent(revision))
				}
				executor.Inputs["endpoint"], executor.Inputs["region"] = newEndpoint, "us-west-2"
				executor.Inputs["name"] = "new"
				saved := savedArchivePlan(t, executor)
				require.Equal(t, runtime.DecisionReplace, destinationStep(t, saved).Decision)
				assert.Equal(t, []string{"name", "region"}, destinationStep(t, saved).ReplacementReasons)
				_, err = executor.ApplyPlan(t.Context(), saved)
				require.NoError(t, err)
				assert.Equal(t, []busPolicyRequest{
					{"DeleteApiDestination", map[string]any{"Name": "old"}}}, oldAPI.mutations())
				assert.Equal(t, []busPolicyRequest{destinationCall("CreateApiDestination", "new")},
					newAPI.mutations())
				for _, region := range oldAPI.regions {
					assert.Equal(t, "us-east-1", region)
				}
				assert.Equal(t, []string{"us-west-2", "us-west-2"}, newAPI.regions)
			})
	}
}

func TestApiDestinationDomainPreflight(t *testing.T) {
	for _, fixture := range []string{"evaluated", "deferred"} {
		t.Run(fixture, func(t *testing.T) {
			endpoint, api := destinationEndpoint(t)
			executor := destinationExecutor(t, fixture)
			executor.Inputs = destinationInputs(endpoint)
			_, err := executor.ApplyPlan(t.Context(), savedArchivePlan(t, executor))
			require.NoError(t, err)
			api.mutations()
			executor.Inputs["name"], executor.Inputs["trigger"] = "replacement", "second"
			executor.Inputs["connection"] = "invalid ARN"
			saved := savedArchivePlan(t, executor)
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, "connection-arn must be a valid ARN")
			assert.Empty(t, api.mutations())
			assert.NotNil(t, api.destinations["old"])
		})
	}
}

func TestApiDestinationNativeAcceptedCreateFailure(t *testing.T) {
	endpoint, api := destinationEndpoint(t)
	executor := destinationExecutor(t, "evaluated")
	executor.Inputs = destinationInputs(endpoint)
	saved := savedArchivePlan(t, executor)
	api.failRead = true
	_, err := executor.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "read failed")
	assert.Equal(t, []busPolicyRequest{destinationCall("CreateApiDestination", "old"),
		{"DeleteApiDestination", map[string]any{"Name": "old"}}}, api.mutations())
	assert.Empty(t, api.destinations)
	snapshot, err := executor.Store.Current()
	if err == nil {
		assert.Nil(t, snapshot.Find("resource.destination"))
	} else {
		require.ErrorContains(t, err, "no current snapshot")
	}
}
