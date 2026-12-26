package cognitoidp_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdentityProviderCompile(t *testing.T) {
	_, valid := cognitoFactory(t, "identity/valid")
	require.NoError(t, valid.References(nil).Err())
	require.NoError(t, valid.LiteralConstraints().Err())
	_, invalid := cognitoFactory(t, "identity/invalid")
	err := invalid.References(nil).Err()
	for _, field := range []string{
		"user-pool-id", "provider-name", "provider-type", "provider-details",
	} {
		assert.ErrorContains(t, err, `missing required input "`+field+`"`)
	}
	assert.Equal(t, 4, strings.Count(err.Error(), "got null"))
	assert.Equal(t, 3, strings.Count(err.Error(), "expected string, got integer"))
	assert.Equal(t, 3, strings.Count(err.Error(), "expected string, got boolean"))
	_, rules := cognitoFactory(t, "identity/rules")
	require.NoError(t, rules.References(nil).Err())
	err = rules.LiteralConstraints().Err()
	for _, s := range []string{
		"resource.wrong", "provider-name must contain", "provider-type is invalid",
		"idp-identifiers contains invalid characters",
	} {
		assert.ErrorContains(t, err, s)
	}
}

func providerExecutor(t *testing.T) *runtime.Executor {
	t.Helper()
	e, c := cognitoFactory(t, "identity/evaluated")
	require.NoError(t, c.References(nil).Err())
	require.NoError(t, c.LiteralConstraints().Err())
	e.Inputs = map[string]any{
		"pool": "pool", "name": "Example", "kind": "OIDC", "region": "us-east-1",
		"endpoint": "http://localhost", "mapping": nil, "identifiers": nil,
		"details": map[string]any{"client_secret": "initial-secret"},
	}
	return e
}

func TestIdentityProviderEvaluated(t *testing.T) {
	e := providerExecutor(t)
	ids := make([]any, 51)
	for i := range ids {
		ids[i] = strings.Repeat("x", 40)
	}
	ids[0] = " \t_.+=@-"
	for _, kind := range []string{
		"OIDC", "SAML", "Facebook", "Google", "LoginWithAmazon", "SignInWithApple",
	} {
		e.Inputs["kind"] = kind
		_, err := e.Plan(t.Context())
		require.NoError(t, err)
	}
	for _, input := range []struct {
		field   string
		value   any
		message string
	}{
		{"pool", "", ""}, {"details", map[string]any{}, ""},
		{"name", strings.Repeat("東", 32), ""}, {"name", "\x01a\x02", ""},
		{"name", "", "provider-name must contain"},
		{"name", strings.Repeat("東", 33), "provider-name must contain"},
		{"name", "\x01", "provider-name contains no matching character"},
		{"kind", "google", "provider-type is invalid"},
		{"identifiers", []any{}, ""}, {"identifiers", ids[:50], ""},
		{"identifiers", ids, "idp-identifiers holds at most 50"},
		{"identifiers", []any{""}, "idp-identifiers entries must contain"},
		{"identifiers", []any{strings.Repeat("x", 41)}, "idp-identifiers entries must contain"},
		{"identifiers", []any{"ok", "bad/id"}, "idp-identifiers contains invalid characters"},
		{"identifiers", []any{"é"}, "idp-identifiers contains invalid characters"},
	} {
		saved := e.Inputs[input.field]
		e.Inputs[input.field] = input.value
		_, err := e.Plan(t.Context())
		e.Inputs[input.field] = saved
		if input.message == "" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "resource.provider: schema: constraints")
			require.ErrorContains(t, err, input.message)
		}
	}
}

type providerServer struct {
	current map[string]any
	region  string
	changes []string
}

func startProvider(t *testing.T) (*runtime.Executor, *providerServer) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	s := &providerServer{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&in)) {
			return
		}
		_, op, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
		pool := in["UserPoolId"].(string)
		name := in["ProviderName"].(string)
		region := strings.Split(r.Header.Get("Authorization"), "/")[2]
		assert.Contains(t, r.UserAgent(), "aws-sdk-go-v2")
		result := map[string]any{}
		if op != "DescribeIdentityProvider" {
			s.changes = append(s.changes, strings.TrimSuffix(op, "IdentityProvider")+" "+region+
				" "+pool+"/"+name)
		}
		switch op {
		case "CreateIdentityProvider":
			s.current = in
			s.region = region
		case "DeleteIdentityProvider":
			s.current = nil
		case "UpdateIdentityProvider":
			maps.Copy(s.current, in)
		case "DescribeIdentityProvider":
			if s.current != nil {
				assert.Equal(t, s.region, region)
				assert.Equal(t, s.current["UserPoolId"], pool)
				assert.Equal(t, s.current["ProviderName"], name)
				result["IdentityProvider"] = s.current
			}
		default:
			t.Errorf("unexpected operation %s", op)
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		assert.NoError(t, json.NewEncoder(w).Encode(result))
	}))
	t.Cleanup(server.Close)
	e := providerExecutor(t)
	e.Inputs["endpoint"] = server.URL
	return e, s
}

func providerPlan(t *testing.T, e *runtime.Executor, want runtime.Decision) *runtime.Plan {
	t.Helper()
	p, err := e.Plan(t.Context())
	require.NoError(t, err)
	var provider *runtime.PlanStep
	for _, step := range p.Steps {
		if step.Address == "resource.provider" {
			provider = step
		}
	}
	require.NotNil(t, provider)
	require.Equal(t, want, provider.Decision)
	return p
}

func applyProvider(t *testing.T, e *runtime.Executor, want runtime.Decision) {
	t.Helper()
	err := applyCognitoPlan(t, e, providerPlan(t, e, want))
	require.NoError(t, err)
}

func TestIdentityProviderSDKAndSensitivity(t *testing.T) {
	e, s := startProvider(t)
	e.Inputs["details"] = map[string]any{}
	err := applyCognitoPlan(t, e, providerPlan(t, e, runtime.DecisionCreate))
	require.ErrorContains(t, err, "ProviderDetails")
	assert.Nil(t, s.changes)
	e.Inputs["details"] = map[string]any{"client_secret": "initial-secret"}
	applyProvider(t, e, runtime.DecisionCreate)
	plan := providerPlan(t, e, runtime.DecisionNoOp)
	for _, step := range plan.Steps {
		if step.Address == "resource.provider" {
			assert.Equal(t, []string{"provider-details"}, step.SensitiveInputs)
			assert.Equal(t, []string{"provider-details"}, step.SensitiveOutputs)
			assert.Equal(t, map[string]any{"client_secret": "initial-secret"},
				step.ObservedOutputs["provider-details"])
		}
	}
	assert.Equal(t, []string{"Create us-east-1 pool/Example"}, s.changes)
}

func TestIdentityProviderPlanChanges(t *testing.T) {
	e, s := startProvider(t)
	applyProvider(t, e, runtime.DecisionCreate)
	providerPlan(t, e, runtime.DecisionNoOp)
	for field, value := range map[string]string{
		"pool": "other", "name": "new", "kind": "SAML", "region": "us-west-2",
	} {
		old := e.Inputs[field]
		e.Inputs[field] = value
		providerPlan(t, e, runtime.DecisionReplace)
		e.Inputs[field] = old
	}
	s.current["AttributeMapping"] = map[string]string{"username": "sub"}
	applyProvider(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []string{"Create us-east-1 pool/Example"}, s.changes)
	e.Inputs["mapping"] = map[string]any{"email": "mail"}
	applyProvider(t, e, runtime.DecisionUpdate)
	providerPlan(t, e, runtime.DecisionNoOp)
	s.current["AttributeMapping"] = map[string]string{"email": "changed"}
	applyProvider(t, e, runtime.DecisionUpdate)
	providerPlan(t, e, runtime.DecisionNoOp)
	assert.Equal(t, map[string]any{"email": "mail"}, s.current["AttributeMapping"])
	e.Inputs["pool"] = "other"
	e.Inputs["name"] = "new"
	e.Inputs["region"] = "us-west-2"
	applyProvider(t, e, runtime.DecisionReplace)
	assert.Equal(t, []string{
		"Create us-east-1 pool/Example", "Update us-east-1 pool/Example",
		"Update us-east-1 pool/Example", "Delete us-east-1 pool/Example",
		"Create us-west-2 other/new",
	}, s.changes)
	s.current = nil
	providerPlan(t, e, runtime.DecisionCreate)
}
