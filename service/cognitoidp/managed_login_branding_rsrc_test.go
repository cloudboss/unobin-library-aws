package cognitoidp_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/check"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	"github.com/cloudboss/unobin-library-aws/service/cognitoidp"
)

func brandingFactory(t *testing.T, name string) (*runtime.Executor, *check.Checker) {
	t.Helper()
	lib := runtime.LibraryWithPath(cognitoidp.Library(),
		"github.com/cloudboss/unobin-library-aws//service/cognitoidp")
	lib.Schema = testutil.ReadLibrarySchema(t)
	lib.Constraints = map[string][]lang.ConstraintSpec{}
	for key, schema := range lib.Schema.Resources {
		lib.Constraints["resource."+key] = schema.Constraints
	}
	libs := map[string]*runtime.Library{"idp": lib}
	path := filepath.Join("testdata", "ub", name, "factory.ub")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, src)
	require.NoError(t, err)
	body := file.Factory.Body
	checker := check.NewSyntax(body, libs, nil, "")
	store, err := local.NewStore(t.TempDir(), "branding", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{
		DAG: checker.DAG(), SyntaxSource: &body, Libraries: libs, Store: store,
		Factory: state.FactoryInfo{Name: "branding", Version: "v0", ContentRevision: "test"},
	}, checker
}

func TestBrandingCompile(t *testing.T) {
	_, valid := brandingFactory(t, "valid")
	require.NoError(t, valid.References(nil).Err())
	require.NoError(t, valid.LiteralConstraints().Err())
	_, invalid := brandingFactory(t, "invalid")
	err := invalid.References(nil).Err()
	for _, field := range []string{
		`missing required input "user-pool-id"`, `missing required input "client-id"`,
		`missing required field "category"`, `missing required field "color-mode"`,
		`missing required field "extension"`,
	} {
		assert.ErrorContains(t, err, field)
	}
	assert.Equal(t, 3, strings.Count(err.Error(), "expected string, got integer"))
	assert.Equal(t, 2, strings.Count(err.Error(), "expected string, got boolean"))
	_, rules := brandingFactory(t, "rules")
	require.NoError(t, rules.References(nil).Err())
	err = rules.LiteralConstraints().Err()
	for _, message := range []string{
		"resource.neither", "resource.both", "resource.json", "resource.empty", "resource.bytes",
		"resource.wrong", "exactly-one-of [settings, use-cognito-provided-values]",
		"settings must be JSON", "bytes must be base64",
		"category is invalid", "color-mode is invalid", "extension is invalid",
	} {
		assert.ErrorContains(t, err, message)
	}
}

func brandingExecutor(t *testing.T) *runtime.Executor {
	t.Helper()
	executor, checker := brandingFactory(t, "evaluated")
	require.NoError(t, checker.References(nil).Err())
	require.NoError(t, checker.LiteralConstraints().Err())
	executor.Inputs = map[string]any{
		"pool": "pool", "client": "client", "settings": "{}", "defaults": nil, "assets": []any{},
	}
	return executor
}

func brandingPlan(t *testing.T, e *runtime.Executor, want runtime.Decision) *runtime.Plan {
	t.Helper()
	plan, err := e.Plan(t.Context())
	require.NoError(t, err)
	var style *runtime.PlanStep
	for _, step := range plan.Steps {
		if step.Address == "resource.style" {
			style = step
		}
	}
	require.NotNil(t, style)
	require.Equal(t, want, style.Decision)
	return plan
}

func applyCognitoPlan(t *testing.T, e *runtime.Executor, plan *runtime.Plan) error {
	t.Helper()
	data, err := runtime.EncodePlan(plan)
	require.NoError(t, err)
	pf, err := runtime.DecodePlan(data)
	require.NoError(t, err)
	_, err = e.ApplyPlan(t.Context(), pf)
	return err
}

func inputAsset() map[string]any {
	return map[string]any{
		"category": "FORM_LOGO", "color-mode": "LIGHT", "extension": "PNG", "bytes": "YQ==",
	}
}

func TestBrandingEvaluated(t *testing.T) {
	e := brandingExecutor(t)
	e.Inputs["endpoint"] = "http://localhost"
	assets := make([]any, 41)
	for i := range assets {
		assets[i] = inputAsset()
	}
	for _, n := range []int{0, 40, 41} {
		e.Inputs["assets"] = assets[:n]
		_, err := e.Plan(t.Context())
		if n == 41 {
			require.ErrorContains(t, err, "resource.style: schema: constraints")
			require.ErrorContains(t, err, "assets holds at most 40 entries")
		} else {
			require.NoError(t, err)
		}
	}
	for _, field := range []string{"category", "color-mode", "extension", "bytes"} {
		item := inputAsset()
		item[field] = "unknown!"
		e.Inputs["assets"] = []any{item}
		_, err := e.Plan(t.Context())
		require.ErrorContains(t, err, "resource.style: schema: constraints")
		require.ErrorContains(t, err, "asset "+field)
	}
	e.Inputs["assets"] = []any{}
	e.Inputs["defaults"] = false
	_, err := e.Plan(t.Context())
	require.ErrorContains(t, err, "exactly-one-of")
	e.Inputs["settings"] = nil
	brandingPlan(t, e, runtime.DecisionCreate)
}

type brandingServer struct {
	style    string
	client   string
	assets   []any
	settings any
	changes  []string
}

func startBranding(t *testing.T) (*runtime.Executor, *brandingServer) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	s := &brandingServer{style: "style", client: "client", settings: map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
			return
		}
		_, op, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
		result := map[string]any{}
		style := map[string]any{
			"UserPoolId": "pool", "ManagedLoginBrandingId": s.style, "Settings": s.settings,
		}
		if s.assets != nil {
			style["Assets"] = s.assets
		}
		switch op {
		case "CreateManagedLoginBranding":
			s.changes = append(s.changes, "create "+body["ClientId"].(string))
			assert.NotContains(t, body, "UseCognitoProvidedValues")
			result["ManagedLoginBranding"] = style
		case "DescribeManagedLoginBranding", "DescribeManagedLoginBrandingByClient":
			result["ManagedLoginBranding"] = style
		case "ListUserPoolClients":
			result["UserPoolClients"] = []any{map[string]any{"ClientId": s.client}}
		case "DeleteManagedLoginBranding":
			assert.Equal(t, map[string]any{"UserPoolId": "pool", "ManagedLoginBrandingId": "style"}, body)
			s.changes = append(s.changes, "delete style")
		case "UpdateManagedLoginBranding":
			s.changes = append(s.changes, "update")
			s.settings = body["Settings"]
		default:
			t.Errorf("unexpected request %s", op)
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		assert.NoError(t, json.NewEncoder(w).Encode(result))
	}))
	t.Cleanup(server.Close)
	e := brandingExecutor(t)
	e.Inputs["endpoint"] = server.URL
	return e, s
}

func TestBrandingPlanAndDrift(t *testing.T) {
	e, s := startBranding(t)
	first := inputAsset()
	second := inputAsset()
	second["bytes"] = "Yg=="
	e.Inputs["assets"] = []any{second, first, second}
	e.Inputs["settings"] = ` { "b": 2, "a":1 } `
	s.settings = map[string]any{"a": 1, "b": 2}
	s.assets = []any{
		map[string]any{
			"Category": "FORM_LOGO", "ColorMode": "LIGHT", "Extension": "PNG", "Bytes": "Yg==",
		},
		map[string]any{
			"Category": "FORM_LOGO", "ColorMode": "LIGHT", "Extension": "PNG", "Bytes": "YQ==",
		},
	}
	err := applyCognitoPlan(t, e, brandingPlan(t, e, runtime.DecisionCreate))
	require.NoError(t, err)
	e.Inputs["assets"] = []any{first, second}
	e.Inputs["settings"] = `{"a":1,"b":2}`
	brandingPlan(t, e, runtime.DecisionNoOp)
	for field, value := range map[string]string{
		"category": "FAVICON_ICO", "color-mode": "DARK", "extension": "SVG",
		"bytes": "Yw==", "resource-id": "",
	} {
		edited := inputAsset()
		edited[field] = value
		e.Inputs["assets"] = []any{edited, second}
		brandingPlan(t, e, runtime.DecisionReplace)
	}
	e.Inputs["assets"] = []any{first}
	brandingPlan(t, e, runtime.DecisionReplace)
	e.Inputs["assets"] = []any{first, second, map[string]any{
		"category": "", "color-mode": "", "extension": "",
	}}
	brandingPlan(t, e, runtime.DecisionReplace)
	e.Inputs["assets"] = []any{first, second}
	e.Inputs["pool"] = "other"
	brandingPlan(t, e, runtime.DecisionReplace)
	e.Inputs["pool"] = "pool"
	s.client = "drift"
	brandingPlan(t, e, runtime.DecisionReplace)
	s.client = "client"
	s.assets = nil
	brandingPlan(t, e, runtime.DecisionReplace)
	replacement := brandingPlan(t, e, runtime.DecisionReplace)
	s.style = "unexpected"
	err = applyCognitoPlan(t, e, replacement)
	require.ErrorContains(t, err, "stable ID changed")
	_, err = e.Plan(t.Context())
	require.ErrorContains(t, err, "stable ID changed")
	assert.Equal(t, []string{"create client"}, s.changes)
}

func TestBrandingUpdateAndReplacementPreflight(t *testing.T) {
	e, s := startBranding(t)
	err := applyCognitoPlan(t, e, brandingPlan(t, e, runtime.DecisionCreate))
	require.NoError(t, err)
	e.Inputs["settings"] = `{"new":true}`
	err = applyCognitoPlan(t, e, brandingPlan(t, e, runtime.DecisionUpdate))
	require.NoError(t, err)
	brandingPlan(t, e, runtime.DecisionNoOp)
	e.Inputs["settings"] = "1e999"
	e.Inputs["client"] = "new"
	err = applyCognitoPlan(t, e, brandingPlan(t, e, runtime.DecisionReplace))
	require.ErrorContains(t, err, "decode managed login settings")
	assert.Equal(t, []string{"create client", "update"}, s.changes)
}

func TestBrandingChangedPool(t *testing.T) {
	e, s := startBranding(t)
	err := applyCognitoPlan(t, e, brandingPlan(t, e, runtime.DecisionCreate))
	require.NoError(t, err)
	e.Inputs["pool"] = "other"
	e.Inputs["client"] = "new"
	err = applyCognitoPlan(t, e, brandingPlan(t, e, runtime.DecisionReplace))
	require.NoError(t, err)
	assert.Equal(t, []string{"create client", "delete style", "create new"}, s.changes)
}
