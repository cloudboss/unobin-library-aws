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
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type connectionAPI struct {
	mu          sync.Mutex
	calls       []busPolicyRequest
	connections map[string]map[string]any
	regions     []string
	failRead    bool
}

func connectionEndpoint(t *testing.T) (string, *connectionAPI) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	api := &connectionAPI{connections: map[string]map[string]any{}}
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
		case "CreateConnection":
			body = maps.Clone(body)
			body["ConnectionArn"] = "arn:aws:events:us-east-1:123456789012:connection/" + name + "/id"
			body["SecretArn"], body["ConnectionState"] = "secret-arn", "AUTHORIZED"
			api.connections[name] = body
			_, _ = w.Write([]byte(`{}`))
		case "UpdateConnection":
			maps.Copy(api.connections[name], body)
			_, _ = w.Write([]byte(`{}`))
		case "DescribeConnection":
			if api.connections[name] == nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"__type":"ResourceNotFoundException"}`))
				return
			}
			if api.failRead {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"__type":"InternalException","message":"read failed"}`))
				return
			}
			encoded, err := json.Marshal(api.connections[name])
			require.NoError(t, err)
			var observed map[string]any
			require.NoError(t, json.Unmarshal(encoded, &observed))
			if auth, ok := observed["AuthParameters"].(map[string]any); ok {
				for _, branch := range []string{"BasicAuthParameters", "ApiKeyAuthParameters",
					"OAuthParameters"} {
					if b, ok := auth[branch].(map[string]any); ok {
						delete(b, "Password")
						delete(b, "ApiKeyValue")
						if c, ok := b["ClientParameters"].(map[string]any); ok {
							delete(c, "ClientSecret")
						}
					}
				}
			}
			require.NoError(t, json.NewEncoder(w).Encode(observed))
		case "DeleteConnection":
			delete(api.connections, name)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, api
}

func (api *connectionAPI) mutations() []busPolicyRequest {
	api.mu.Lock()
	defer api.mu.Unlock()
	var calls []busPolicyRequest
	for _, call := range api.calls {
		if call.Operation != "DescribeConnection" {
			calls = append(calls, call)
		}
	}
	api.calls = nil
	return calls
}

func connectionExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(),
		"github.com/cloudboss/unobin-library-aws//service/eventbridge")
	lib.Schema = readLibrarySchema(t)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.connection": lib.Schema.Resources["connection"].Constraints,
	}
	libs := map[string]*runtime.Library{"eventbridge": lib,
		"test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[putEventsSeed, map[string]any, *awscfg.Configuration](),
		}}}
	path := filepath.Join("testdata", "ub", "connection", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	checker := check.NewSyntax(body, libs, nil, "")
	require.NoError(t, checker.References(nil).Err())
	require.NoError(t, checker.LiteralConstraints().Err())
	store, err := local.NewStore(t.TempDir(), "connection", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: checker.DAG(), SyntaxSource: &body, Libraries: libs, Store: store,
		Factory: state.FactoryInfo{Name: "connection", Version: "v0", ContentRevision: "test"}}
}

func connectionBasicInput(username, password any) map[string]any {
	return map[string]any{"basic": map[string]any{"username": username, "password": password}}
}

func connectionInputs(endpoint string) map[string]any {
	return map[string]any{"endpoint": endpoint, "name": "old", "authorization": "BASIC",
		"auth": connectionBasicInput("user", "secret-marker"), "description": "initial",
		"key": "alias/key", "connectivity": nil, "trigger": "first", "region": "us-east-1"}
}

func connectionCall(operation, name, username, password string) busPolicyRequest {
	body := map[string]any{"Name": name, "AuthorizationType": "BASIC", "Description": "initial",
		"KmsKeyIdentifier": "alias/key", "AuthParameters": map[string]any{
			"BasicAuthParameters": map[string]any{"Username": username, "Password": password}}}
	return busPolicyRequest{operation, body}
}

func connectionStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.connection" {
			return step
		}
	}
	t.Fatal("missing connection step")
	return runtime.PlanStep{}
}

func savedConnectionPlan(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	encoded, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}

func TestConnectionNativeLifecycle(t *testing.T) {
	endpoint, api := connectionEndpoint(t)
	executor := connectionExecutor(t, "evaluated")
	executor.Inputs = connectionInputs(endpoint)
	created := savedConnectionPlan(t, executor)
	assert.Equal(t, runtime.DecisionCreate, connectionStep(t, created).Decision)
	assert.Equal(t, []string{"auth-parameters"}, connectionStep(t, created).SensitiveInputs)
	assert.Equal(t, []string{"auth-parameters"}, connectionStep(t, created).SensitiveOutputs)
	_, err := executor.ApplyPlan(t.Context(), created)
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{connectionCall("CreateConnection", "old", "user",
		"secret-marker")},
		api.mutations())
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": "old",
		"connection-arn":     "arn:aws:events:us-east-1:123456789012:connection/old/id",
		"authorization-type": "BASIC", "description": "initial", "kms-key-identifier": "alias/key",
		"secret-arn": "secret-arn", "invocation-connectivity-parameters": nil,
		"auth-parameters": map[string]any{"api-key-auth-parameters": nil, "oauth-parameters": nil,
			"invocation-http-parameters": nil, "connectivity-parameters": nil,
			"basic-auth-parameters": map[string]any{"username": "user", "password": "secret-marker"}}},
		snapshot.Find("resource.connection").Outputs)
	unchanged := savedConnectionPlan(t, executor)
	assert.Equal(t, runtime.DecisionNoOp, connectionStep(t, unchanged).Decision)
	executor.Inputs = nil
	_, err = executor.ApplyPlan(t.Context(), unchanged)
	require.NoError(t, err)
	assert.Empty(t, api.mutations())
	executor.Inputs = connectionInputs(endpoint)
	executor.Inputs["auth"] = connectionBasicInput("user", "rotated-secret")
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{connectionCall("UpdateConnection", "old", "user",
		"rotated-secret")},
		api.mutations())
	snapshot, err = executor.Store.Current()
	require.NoError(t, err)
	auth := snapshot.Find("resource.connection").Outputs["auth-parameters"].(map[string]any)
	assert.Equal(t, map[string]any{"username": "user", "password": "rotated-secret"},
		auth["basic-auth-parameters"])
	assert.Equal(t, runtime.DecisionNoOp, connectionStep(t, savedConnectionPlan(t, executor)).Decision)
	api.mu.Lock()
	api.connections["old"]["Description"] = "drift"
	api.connections["old"]["AuthParameters"].(map[string]any)["BasicAuthParameters"] =
		map[string]any{"Username": "remote-user", "Password": "rotated-secret"}
	api.mu.Unlock()
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{connectionCall("UpdateConnection", "old", "user",
		"rotated-secret")},
		api.mutations())
	executor.Inputs["name"] = "new"
	replaced := savedConnectionPlan(t, executor)
	assert.Equal(t, runtime.DecisionReplace, connectionStep(t, replaced).Decision)
	_, err = executor.ApplyPlan(t.Context(), replaced)
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "old"}},
		connectionCall("CreateConnection", "new", "user", "rotated-secret")}, api.mutations())
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "new"}}},
		api.mutations())
}

var connectionInvalid = []struct {
	name, field string
	value       any
	diagnostic  string
}{
	{"null name", "name", nil, "name is required"},
	{"empty name", "name", "", "name must be 1-64 bytes"},
	{"long name", "name", strings.Repeat("a", 65), "name must be 1-64 bytes"},
	{"invalid prefix", "name", "!name", "name must start"},
	{"null type", "authorization", nil, "authorization-type must be"},
	{"wrong enum", "authorization", "basic", "authorization-type must be"},
	{"null auth", "auth", nil, "auth-parameters is required"},
	{"zero branches", "auth", map[string]any{}, "exactly one"},
	{"two branches", "auth", map[string]any{
		"basic":   map[string]any{"username": "u", "password": "p"},
		"api-key": map[string]any{"key": "k", "value": "v"}}, "exactly one"},
	{"null username", "auth", connectionBasicInput(nil, "secret-marker"),
		"basic username and password"},
	{"null password", "auth", connectionBasicInput("u", nil), "basic username and password"},
	{"empty password", "auth", connectionBasicInput("u", ""), "basic username and password"},
	{"basic bytes", "auth", connectionBasicInput(strings.Repeat("é", 257), "p"), "1-512 bytes"},
	{"key null", "auth", map[string]any{"api-key": map[string]any{"key": nil, "value": nil}},
		"api-key key and value"},
	{"key bytes", "auth", map[string]any{"api-key": map[string]any{"key": "k",
		"value": strings.Repeat("é", 257)}}, "1-512 bytes"},
	{"oauth required", "auth", map[string]any{"oauth": map[string]any{}}, "oauth requires"},
	{"oauth null", "auth", map[string]any{"oauth": map[string]any{
		"authorization-endpoint": nil, "http-method": nil, "oauth-http-parameters": nil}},
		"oauth requires"},
	{"oauth bytes", "auth", map[string]any{"oauth": map[string]any{
		"authorization-endpoint": strings.Repeat("é", 1025), "http-method": "POST",
		"oauth-http-parameters": map[string]any{"body": []any{}}}}, "1-2048 byte"},
	{"client null", "auth", map[string]any{"oauth": map[string]any{
		"authorization-endpoint": "x", "http-method": "GET",
		"oauth-http-parameters": map[string]any{"body": []any{}},
		"client-parameters":     map[string]any{"client-id": nil, "client-secret": nil}}},
		"client-id and client-secret"},
	{"client bytes", "auth", map[string]any{"oauth": map[string]any{
		"authorization-endpoint": "x", "http-method": "PUT",
		"oauth-http-parameters": map[string]any{"body": []any{}},
		"client-parameters": map[string]any{"client-id": "id", "client-secret": strings.Repeat("é",
			257)}}}, "1-512 bytes"},
	{"http omitted", "auth", map[string]any{"basic": map[string]any{"username": "u", "password": "p"},
		"invocation-http-parameters": map[string]any{}}, "invocation-http-parameters requires"},
	{"oauth http omitted", "auth", map[string]any{"oauth": map[string]any{
		"authorization-endpoint": "x", "http-method": "POST",
		"oauth-http-parameters": map[string]any{}}}, "oauth-http-parameters requires"},
	{"connectivity null resource", "connectivity", map[string]any{"resource-parameters": nil},
		"invocation connectivity requires"},
	{"connectivity null arn", "connectivity",
		map[string]any{"resource-parameters": map[string]any{"resource-configuration-arn": nil}},
		"invocation connectivity requires"},
	{"auth connectivity null", "auth", map[string]any{"basic": map[string]any{"username": "u",
		"password": "p"},
		"connectivity-parameters": map[string]any{"resource-parameters": nil}},
		"auth connectivity requires"},
	{"description bytes", "description", strings.Repeat("é", 257), "512 bytes"},
	{"kms bytes", "key", strings.Repeat("a", 2049), "2048 bytes"},
	{"kms syntax", "key", "key!", "contains invalid characters"},
}

func TestConnectionNativeInvalidSavedNoOp(t *testing.T) {
	endpoint, api := connectionEndpoint(t)
	executor := connectionExecutor(t, "evaluated")
	executor.Inputs = connectionInputs(endpoint)
	_, err := executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	for _, tt := range connectionInvalid {
		t.Run(tt.name, func(t *testing.T) {
			executor.Inputs = connectionInputs(endpoint)
			saved := savedConnectionPlan(t, executor)
			require.Equal(t, runtime.DecisionNoOp, connectionStep(t, saved).Decision)
			executor.Inputs[tt.field] = tt.value
			_, err := executor.Plan(t.Context())
			require.ErrorContains(t, err, tt.diagnostic)
			require.ErrorContains(t, err, "resource.connection")
			require.ErrorContains(t, err, "constraints[")
			assert.NotContains(t, err.Error(), "secret-marker")
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, tt.diagnostic)
			require.ErrorContains(t, err, "constraints[")
			assert.Empty(t, api.mutations())
		})
	}
	executor.Inputs = connectionInputs(endpoint)
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	resource := snapshot.Find("resource.connection")
	resource.Inputs["name"], resource.Inputs["auth-parameters"] = "!historical", nil
	revision, err := executor.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, executor.Store.SetCurrent(revision))
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "old"}}},
		api.mutations())
}

func TestConnectionNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		for _, tt := range append(connectionInvalid, struct {
			name, field string
			value       any
			diagnostic  string
		}{name: "valid"}) {
			t.Run(stage+" "+tt.name, func(t *testing.T) {
				endpoint, api := connectionEndpoint(t)
				executor := connectionExecutor(t, "deferred")
				executor.Inputs = connectionInputs(endpoint)
				if stage != "create" {
					_, err := executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
					require.NoError(t, err)
					api.mutations()
				}
				executor.Inputs["trigger"] = "second"
				if stage == "update" {
					executor.Inputs["auth"] = connectionBasicInput("updated", "secret-marker")
				}
				if stage == "replace" {
					executor.Inputs["name"] = "new"
				}
				if tt.field != "" {
					executor.Inputs[tt.field] = tt.value
				}
				saved := savedConnectionPlan(t, executor)
				assert.Equal(t, map[string][]string{
					"name":                               {"action.seed.value.name"},
					"authorization-type":                 {"action.seed.value.authorization"},
					"auth-parameters":                    {"action.seed.value.auth"},
					"description":                        {"action.seed.value.description"},
					"kms-key-identifier":                 {"action.seed.value.key"},
					"invocation-connectivity-parameters": {"action.seed.value.connectivity"},
				}, connectionStep(t, saved).UnresolvedInputs)
				executor.Inputs = nil
				_, err := executor.ApplyPlan(t.Context(), saved)
				if tt.diagnostic != "" {
					require.ErrorContains(t, err, tt.diagnostic)
					require.ErrorContains(t, err, "resource.connection")
					require.ErrorContains(t, err, "constraints[")
					assert.Empty(t, api.mutations())
				} else {
					require.NoError(t, err)
					var want []busPolicyRequest
					switch stage {
					case "create":
						want = []busPolicyRequest{connectionCall("CreateConnection", "old", "user", "secret-marker")}
					case "update":
						want = []busPolicyRequest{connectionCall("UpdateConnection", "old", "updated",
							"secret-marker")}
					case "replace":
						want = []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "old"}},
							connectionCall("CreateConnection", "new", "user", "secret-marker")}
					}
					assert.Equal(t, want, api.mutations())
				}
			})
		}
	}
}

func TestConnectionNativePreflight(t *testing.T) {
	for _, fixture := range []string{"evaluated", "deferred"} {
		for _, location := range []string{"invocation", "auth"} {
			t.Run(fixture+location, func(t *testing.T) {
				endpoint, api := connectionEndpoint(t)
				executor := connectionExecutor(t, fixture)
				executor.Inputs = connectionInputs(endpoint)
				_, err := executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
				require.NoError(t, err)
				api.mutations()
				executor.Inputs["name"], executor.Inputs["trigger"] = "replacement", "second"
				bad := map[string]any{"resource-parameters": map[string]any{
					"resource-configuration-arn": "bad"}}
				if location == "invocation" {
					executor.Inputs["connectivity"] = bad
				} else {
					executor.Inputs["auth"].(map[string]any)["connectivity-parameters"] = bad
				}
				saved := savedConnectionPlan(t, executor)
				_, err = executor.ApplyPlan(t.Context(), saved)
				require.ErrorContains(t, err, "resource-configuration-arn must be a valid ARN")
				assert.Empty(t, api.mutations())
				assert.NotNil(t, api.connections["old"])
			})
		}
	}
}

func TestConnectionNativeCreateFailureCleanup(t *testing.T) {
	endpoint, api := connectionEndpoint(t)
	executor := connectionExecutor(t, "evaluated")
	executor.Inputs = connectionInputs(endpoint)
	saved := savedConnectionPlan(t, executor)
	api.failRead = true
	_, err := executor.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "read failed")
	assert.Equal(t, []busPolicyRequest{connectionCall("CreateConnection", "old", "user",
		"secret-marker"),
		{"DeleteConnection", map[string]any{"Name": "old"}}}, api.mutations())
	assert.Empty(t, api.connections)
	snapshot, err := executor.Store.Current()
	if err == nil {
		assert.Nil(t, snapshot.Find("resource.connection"))
	} else {
		require.ErrorContains(t, err, "no current snapshot")
	}
}

func TestConnectionNativeRemoval(t *testing.T) {
	endpoint, api := connectionEndpoint(t)
	executor := connectionExecutor(t, "evaluated")
	executor.Inputs = connectionInputs(endpoint)
	connectivity := map[string]any{"resource-parameters": map[string]any{
		"resource-configuration-arn": "arn:aws:example:us-east-1:123456789012:resource/x"}}
	executor.Inputs["connectivity"] = connectivity
	executor.Inputs["auth"].(map[string]any)["connectivity-parameters"] = connectivity
	_, err := executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	executor.Inputs["description"], executor.Inputs["key"], executor.Inputs["connectivity"] = nil,
		nil, nil
	delete(executor.Inputs["auth"].(map[string]any), "connectivity-parameters")
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	want := connectionCall("UpdateConnection", "old", "user", "secret-marker")
	delete(want.Body, "Description")
	delete(want.Body, "KmsKeyIdentifier")
	assert.Equal(t, []busPolicyRequest{want}, api.mutations())
	api.mu.Lock()
	assert.Equal(t, "initial", api.connections["old"]["Description"])
	assert.Equal(t, "alias/key", api.connections["old"]["KmsKeyIdentifier"])
	assert.Equal(t, map[string]any{"ResourceParameters": map[string]any{
		"ResourceConfigurationArn": "arn:aws:example:us-east-1:123456789012:resource/x"}},
		api.connections["old"]["InvocationConnectivityParameters"])
	api.mu.Unlock()
	require.Equal(t, runtime.DecisionNoOp, connectionStep(t, savedConnectionPlan(t,
		executor)).Decision)
	assert.Empty(t, api.mutations())
}

func TestConnectionNativeRegionalReplacement(t *testing.T) {
	for _, savedRegion := range []bool{true, false} {
		t.Run(map[bool]string{true: "configuration", false: "ARN"}[savedRegion], func(t *testing.T) {
			oldEndpoint, oldAPI := connectionEndpoint(t)
			newEndpoint, newAPI := connectionEndpoint(t)
			executor := connectionExecutor(t, "evaluated")
			executor.Inputs = connectionInputs(oldEndpoint)
			_, err := executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
			require.NoError(t, err)
			oldAPI.mutations()
			if !savedRegion {
				snapshot, err := executor.Store.Current()
				require.NoError(t, err)
				snapshot.Find("resource.connection").Configuration.Members["region"] =
					state.Projection{Kind: state.ProjectionKnown, Type: "null"}
				revision, err := executor.Store.Write(snapshot)
				require.NoError(t, err)
				require.NoError(t, executor.Store.SetCurrent(revision))
			}
			executor.Inputs["endpoint"], executor.Inputs["region"] = newEndpoint, "us-west-2"
			saved := savedConnectionPlan(t, executor)
			require.Equal(t, runtime.DecisionReplace, connectionStep(t, saved).Decision)
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.NoError(t, err)
			assert.Equal(t, []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "old"}}},
				oldAPI.mutations())
			assert.Equal(t, []busPolicyRequest{connectionCall("CreateConnection", "old", "user",
				"secret-marker")},
				newAPI.mutations())
			assert.Equal(t, []string{"us-east-1", "us-east-1", "us-east-1", "us-east-1", "us-east-1",
				"us-east-1", "us-east-1"},
				oldAPI.regions)
			assert.Equal(t, []string{"us-west-2", "us-west-2", "us-west-2"}, newAPI.regions)
		})
	}
}

func TestConnectionNativeBoundariesAndOptionalClient(t *testing.T) {
	endpoint, api := connectionEndpoint(t)
	executor := connectionExecutor(t, "evaluated")
	executor.Inputs = connectionInputs(endpoint)
	executor.Inputs["name"] = strings.Repeat("a", 64)
	executor.Inputs["auth"] = connectionBasicInput(strings.Repeat("é", 256), strings.Repeat("é", 256))
	executor.Inputs["description"] = strings.Repeat("é", 256)
	executor.Inputs["key"] = strings.Repeat("k", 2048)
	_, err := executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	executor.Inputs["name"], executor.Inputs["key"] = "a!", ""
	executor.Inputs["auth"] = map[string]any{"api-key": map[string]any{
		"key": strings.Repeat("é", 256), "value": strings.Repeat("é", 256)},
		"invocation-http-parameters": map[string]any{"body": []any{}}}
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	// A BASIC authorization type with API key parameters is accepted by native checks.
	executor.Inputs["auth"] = map[string]any{"oauth": map[string]any{
		"authorization-endpoint": strings.Repeat("é", 1024), "http-method": "POST",
		"oauth-http-parameters": map[string]any{"body": []any{}},
		"client-parameters": map[string]any{"client-id": strings.Repeat("é", 256),
			"client-secret": strings.Repeat("é", 256)}}}
	_, err = executor.ApplyPlan(t.Context(), savedConnectionPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	executor.Inputs["name"] = "new-oauth"
	delete(executor.Inputs["auth"].(map[string]any)["oauth"].(map[string]any), "client-parameters")
	saved := savedConnectionPlan(t, executor)
	_, err = executor.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "ClientParameters")
	// SDK validation belongs to Create; a replacement may delete its predecessor.
	assert.Equal(t, []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "a!"}}},
		api.mutations())
}
