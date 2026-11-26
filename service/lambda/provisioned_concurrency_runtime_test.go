package lambda

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/sourcecheck"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func concurrencyExecutor(
	t *testing.T, fixture string, api *eventInvokeAPI, store state.Backend,
) *runtime.Executor {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("testdata/ub/provisioned-concurrency", fixture))
	require.NoError(t, err)
	src, err := os.ReadFile(filepath.Join(dir, "factory.ub"))
	require.NoError(t, err)
	file, err := syntax.ParseSource("factory.ub", src)
	require.NoError(t, err)
	body := &file.Factory.Body
	module := libraryModuleRoot(t)
	checked, err := sourcecheck.AnalyzeFactoryBody(*body, sourcecheck.Options{
		ProjectDir:  dir,
		Versions:    map[string]string{module.Path: "v0.0.0"},
		Resolver:    eventInvokeFixtureResolver{module.Dir, module.Path},
		SchemaCache: sourcecheck.NewSchemaCache(module, unobinModuleRoot(t)),
	})
	require.NoError(t, err)
	if store == nil {
		store, err = local.NewStore(t.TempDir(), "test", "test", encrypters.Noop{})
		require.NoError(t, err)
	}
	lib := Library()
	lib.Schema = checked.Imports.Libraries["lambda"].Schema
	lib.Constraints = map[string][]lang.ConstraintSpec{}
	lib.Defaults = map[string][]lang.DefaultSpec{}
	for name, schema := range lib.Schema.Resources {
		lib.Constraints["resource."+name] = schema.Constraints
		lib.Defaults["resource."+name] = schema.Defaults
	}
	for name, schema := range lib.Schema.Actions {
		lib.Constraints["action."+name] = schema.Constraints
		lib.Defaults["action."+name] = schema.Defaults
	}
	inputs := map[string]any{
		"endpoint": api.server.URL, "region": "us-east-1", "name": "fn",
		"qualifier": "1", "count": int64(9), "retain": false,
	}
	if fixture == "deferred" {
		inputs["status"], inputs["field"] = int64(200), "name"
	}
	return &runtime.Executor{
		DAG: checked.DAG, SyntaxSource: body, Store: store,
		Libraries: map[string]*runtime.Library{"lambda": lib}, Inputs: inputs,
	}
}

func concurrencyAPI(t *testing.T) *eventInvokeAPI {
	t.Helper()
	api := newEventInvokeAPI(t)
	api.setGet(http.StatusOK,
		`{"Status":"READY","AllocatedProvisionedConcurrentExecutions":9}`)
	return api
}

func concurrencyCall(method, name, qualifier string) eventInvokeCall {
	c := eventInvokeCall{method: method, qualifier: qualifier,
		path: "/2019-09-30/functions/" + name + "/provisioned-concurrency"}
	if method == http.MethodPut {
		c.body = map[string]any{"ProvisionedConcurrentExecutions": float64(9)}
	}
	return c
}

func TestConcurrencyNativeLifecycle(t *testing.T) {
	api := concurrencyAPI(t)
	e := concurrencyExecutor(t, "runtime", api, nil)
	applyEventInvokePlan(t, e, runtime.DecisionCreate)
	get, put := concurrencyCall("GET", "fn", "1"), concurrencyCall("PUT", "fn", "1")
	assert.Equal(t, []eventInvokeCall{put, get, get}, api.takeCalls())
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"function-name": "fn", "qualifier": "1", "region": "us-east-1",
		"allocated-provisioned-concurrent-executions": int64(9)},
		snapshot.Find(eventInvokeAddress).Outputs)
	assert.Equal(t, false, snapshot.Find(eventInvokeAddress).Inputs["skip-destroy"])
	applyEventInvokePlan(t, e, runtime.DecisionNoOp)
	assert.Equal(t, []eventInvokeCall{get}, api.takeCalls())
	e.Inputs["retain"] = true
	applyEventInvokePlan(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []eventInvokeCall{get, put, get, get}, api.takeCalls())
	api.setGet(http.StatusOK, `{"Status":"READY","AllocatedProvisionedConcurrentExecutions":3}`)
	applyEventInvokePlan(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []eventInvokeCall{get, put, get, get}, api.takeCalls())
	api.setGet(http.StatusOK, `{"Status":"READY","AllocatedProvisionedConcurrentExecutions":9}`)
	e.Inputs["name"], e.Inputs["qualifier"], e.Inputs["region"] = "replacement", "2", "us-west-2"
	plan := saveEventInvokePlan(t, e)
	assert.ElementsMatch(t, []string{"function-name", "qualifier", "region"},
		eventInvokePlanStep(t, plan.Steps).ReplacementReasons)
	assert.Equal(t, []eventInvokeCall{get}, api.takeCalls())
	e.Inputs["region"] = "us-east-1"
	plan = saveEventInvokePlan(t, e)
	assert.Equal(t, []eventInvokeCall{get}, api.takeCalls())
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	nextGet, nextPut := concurrencyCall("GET", "replacement", "2"),
		concurrencyCall("PUT", "replacement", "2")
	assert.Equal(t, []eventInvokeCall{get, nextPut, nextGet, nextGet}, api.takeCalls())
	e.Destroy = true
	applyEventInvokePlan(t, e, runtime.DecisionDestroy)
	assert.Equal(t, []eventInvokeCall{nextGet, nextGet}, api.takeCalls())
}

func TestConcurrencyNativeInputs(t *testing.T) {
	api := concurrencyAPI(t)
	for _, tc := range []struct {
		field string
		value any
		rule  string
	}{
		{"name", nil, "function-name"}, {"name", "", "function-name"},
		{"qualifier", nil, "qualifier"}, {"qualifier", "", "qualifier"},
		{"count", nil, "at least 1"}, {"count", int64(0), "at least 1"},
		{"count", int64(-1), "at least 1"},
	} {
		t.Run(tc.field+"/"+tc.rule, func(t *testing.T) {
			e := concurrencyExecutor(t, "runtime", api, nil)
			e.Inputs[tc.field] = tc.value
			_, err := e.Plan(t.Context())
			require.ErrorContains(t, err, "resource.settings: schema: constraints[")
			require.ErrorContains(t, err, tc.rule)
			assert.Empty(t, api.takeCalls())
		})
	}
}

func TestConcurrencyNativeNoOpSavedAndHistoricalDestroy(t *testing.T) {
	api := concurrencyAPI(t)
	e := concurrencyExecutor(t, "runtime", api, nil)
	applyEventInvokePlan(t, e, runtime.DecisionCreate)
	api.takeCalls()
	for _, tc := range []struct{ field, stored, rule string }{
		{"name", "function-name", "function-name"}, {"qualifier", "qualifier", "qualifier"},
		{"count", "provisioned-concurrent-executions", "at least 1"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			snapshot, err := e.Store.Current()
			require.NoError(t, err)
			original := snapshot.Find(eventInvokeAddress).Inputs[tc.stored]
			snapshot.Find(eventInvokeAddress).Inputs[tc.stored] = nil
			e.Inputs[tc.field] = nil
			rev, err := e.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, e.Store.SetCurrent(rev))
			lib := e.Libraries["lambda"]
			constraints := lib.Constraints
			lib.Constraints = nil
			historical := saveEventInvokePlan(t, e)
			assert.Equal(t, runtime.DecisionNoOp, eventInvokePlanStep(t, historical.Steps).Decision)
			lib.Constraints = constraints
			_, err = e.Plan(t.Context())
			require.ErrorContains(t, err, "resource.settings: schema: constraints[")
			require.ErrorContains(t, err, tc.rule)
			api.takeCalls()
			_, err = e.ApplyPlan(t.Context(), historical)
			require.ErrorContains(t, err, "schema: constraints[")
			require.ErrorContains(t, err, tc.rule)
			assert.Empty(t, api.takeCalls())
			if tc.field == "count" {
				return
			}
			snapshot.Find(eventInvokeAddress).Inputs[tc.stored] = original
			e.Inputs[tc.field] = original
			rev, err = e.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, e.Store.SetCurrent(rev))
		})
	}
	e.Destroy = true
	applyEventInvokePlan(t, e, runtime.DecisionDestroy)
	get := concurrencyCall("GET", "fn", "1")
	assert.Equal(t, []eventInvokeCall{get, get, concurrencyCall("DELETE", "fn", "1")}, api.takeCalls())
}

func TestConcurrencyNativeDeferred(t *testing.T) {
	for _, tc := range []struct {
		field  string
		status int64
		valid  bool
	}{
		{"name", 200, true}, {"name", 201, false}, {"qualifier", 201, false}, {"count", 201, false},
	} {
		t.Run(tc.field, func(t *testing.T) {
			api := concurrencyAPI(t)
			initial := concurrencyExecutor(t, "runtime", api, nil)
			applyEventInvokePlan(t, initial, runtime.DecisionCreate)
			api.takeCalls()
			e := concurrencyExecutor(t, "deferred", api, initial.Store)
			e.Inputs["field"], e.Inputs["status"] = tc.field, tc.status
			plan := saveEventInvokePlan(t, e)
			step := eventInvokePlanStep(t, plan.Steps)
			key := map[string]string{"name": "function-name", "qualifier": "qualifier",
				"count": "provisioned-concurrent-executions"}[tc.field]
			assert.Equal(t, map[string][]string{key: {"action.seed.status-code"}}, step.UnresolvedInputs)
			get := concurrencyCall("GET", "fn", "1")
			assert.Equal(t, []eventInvokeCall{get}, api.takeCalls())
			_, err := e.ApplyPlan(t.Context(), plan)
			invoke := eventInvokeCall{method: "POST", path: "/2015-03-31/functions/seed/invocations",
				body: map[string]any{}}
			if !tc.valid {
				require.ErrorContains(t, err, "resource.settings: schema: constraints[")
				assert.Equal(t, []eventInvokeCall{invoke}, api.takeCalls())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []eventInvokeCall{invoke, get, concurrencyCall("DELETE", "fn", "1"),
				concurrencyCall("PUT", "replacement", "1"), concurrencyCall("GET", "replacement", "1"),
				concurrencyCall("GET", "replacement", "1")}, api.takeCalls())
		})
	}
}

func TestConcurrencyNativeCreateFailureCleanup(t *testing.T) {
	for _, stage := range []string{"readiness", "final-read", "canceled", "cleanup-error"} {
		t.Run(stage, func(t *testing.T) {
			api := concurrencyAPI(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			polls := 0
			api.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet {
					polls++
					switch stage {
					case "readiness", "cleanup-error":
						api.setGet(http.StatusOK, `{"Status":"FAILED","StatusReason":"failed allocation"}`)
					case "final-read":
						if polls == 2 {
							api.setGet(http.StatusBadRequest,
								`{"__type":"InvalidParameterValueException","Message":"final read failed"}`)
						}
					case "canceled":
						cancel()
					}
				}
				api.serve(w, req)
			})
			if stage == "cleanup-error" {
				api.del = eventInvokeReply{http.StatusBadRequest,
					`{"__type":"InvalidParameterValueException","Message":"cleanup failed"}`}
			}
			e := concurrencyExecutor(t, "runtime", api, nil)
			plan := saveEventInvokePlan(t, e)
			_, err := e.ApplyPlan(ctx, plan)
			require.Error(t, err)
			switch stage {
			case "readiness", "cleanup-error":
				require.ErrorContains(t, err, "failed allocation")
			case "final-read":
				require.ErrorContains(t, err, "final read failed")
			case "canceled":
				require.ErrorContains(t, err, "canceled")
			}
			if stage == "cleanup-error" {
				require.ErrorContains(t, err, "cleanup failed")
			}
			expected := []eventInvokeCall{concurrencyCall("PUT", "fn", "1"),
				concurrencyCall("GET", "fn", "1")}
			if stage == "final-read" {
				expected = append(expected, concurrencyCall("GET", "fn", "1"))
			}
			expected = append(expected, concurrencyCall("DELETE", "fn", "1"))
			assert.Equal(t, expected, api.takeCalls())
			snapshot, err := e.Store.Current()
			if err != nil {
				require.ErrorContains(t, err, "no current snapshot")
			} else {
				assert.Nil(t, snapshot.Find(eventInvokeAddress))
			}
		})
	}
}

func TestConcurrencyDefaultEvaluation(t *testing.T) {
	api := concurrencyAPI(t)
	e := concurrencyExecutor(t, "default", api, nil)
	e.Inputs = nil
	step := eventInvokePlanStep(t, saveEventInvokePlan(t, e).Steps)
	assert.Equal(t, map[string]any{"function-name": " untouched ", "qualifier": "1",
		"provisioned-concurrent-executions": int64(2147483648), "skip-destroy": false}, step.Inputs)
	assert.Empty(t, api.takeCalls())
}
