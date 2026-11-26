package secretsmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

const rotationTestARN = "arn:aws:secretsmanager:us-east-1:123456789012:secret:test"

type rotationSeed struct {
	ID     any `ub:"id"`
	Rules  any `ub:"rules"`
	Lambda any `ub:"lambda"`
}

func (s *rotationSeed) Run(context.Context, *awscfg.Configuration) (map[string]any, error) {
	return map[string]any{"value-id": s.ID, "value-rules": s.Rules, "value-lambda": s.Lambda}, nil
}

type rotationCall struct {
	Operation string
	Body      map[string]any
}
type rotationRemote struct {
	enabled bool
	lambda  any
	rules   any
}
type rotationAPI struct {
	sync.Mutex
	url                string
	secrets            map[string]rotationRemote
	calls              []rotationCall
	failAfterRotate    bool
	failed             bool
	synthesizeSchedule bool
}

func rotationEndpoint(t *testing.T) *rotationAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "rotation-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "rotation-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	api := &rotationAPI{secrets: map[string]rotationRemote{rotationTestARN: {}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		require.Contains(t, r.Header.Get("Authorization"), "Credential=rotation-access/")
		require.Contains(t, r.Header.Get("Authorization"), "/us-east-1/secretsmanager/aws4_request")
		op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "secretsmanager.")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.calls = append(api.calls, rotationCall{op, body})
		id, _ := body["SecretId"].(string)
		if id == "alias" {
			id = rotationTestARN
		}
		remote := api.secrets[id]
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch op {
		case "DescribeSecret":
			if api.failed {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"__type":"InvalidRequestException","Message":"read failed"}`)
				return
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"ARN": id,
				"RotationEnabled": remote.enabled, "RotationLambdaARN": remote.lambda,
				"RotationRules": remote.rules}))
		case "RotateSecret":
			rules := maps.Clone(body["RotationRules"].(map[string]any))
			if api.synthesizeSchedule && rules["ScheduleExpression"] == nil {
				unit := "days"
				if rules["AutomaticallyAfterDays"] == float64(1) {
					unit = "day"
				}
				rules["ScheduleExpression"] = fmt.Sprintf("rate(%v %s)",
					rules["AutomaticallyAfterDays"], unit)
			}
			if rules["ScheduleExpression"] != nil {
				rules["AutomaticallyAfterDays"] = float64(1)
			}
			if rules["Duration"] == nil {
				rules["Duration"] = "24h"
			}
			remote.enabled, remote.rules = true, rules
			if lambda := body["RotationLambdaARN"]; lambda != nil {
				remote.lambda = lambda
			}
			api.secrets[id] = remote
			api.failed = api.failAfterRotate && !api.failed
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"ARN": id}))
		case "CancelRotateSecret":
			remote.enabled = false
			api.secrets[id] = remote
			api.failed = false
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected operation %s", op)
		}
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (api *rotationAPI) mutations(t *testing.T) []rotationCall {
	t.Helper()
	api.Lock()
	defer api.Unlock()
	var result []rotationCall
	for _, call := range api.calls {
		if call.Operation == "DescribeSecret" {
			continue
		}
		body := maps.Clone(call.Body)
		if call.Operation == "RotateSecret" {
			require.Regexp(t, `^[0-9a-f-]{36}$`, body["ClientRequestToken"])
			delete(body, "ClientRequestToken")
		}
		result = append(result, rotationCall{call.Operation, body})
	}
	api.calls = nil
	return result
}

func rotationExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(),
		"github.com/cloudboss/unobin-library-aws//service/secretsmanager")
	lib.Schema = readLibrarySchema(t)
	schema := lib.Schema.Resources["secret-rotation"]
	schema.EvaluatedInputs = maps.Clone(schema.Inputs)
	lib.Constraints = map[string][]lang.ConstraintSpec{"resource.secret-rotation": schema.Constraints}
	lib.Defaults = map[string][]lang.DefaultSpec{"resource.secret-rotation": schema.Defaults}
	testLibrary := &runtime.Library{Actions: map[string]runtime.ActionRegistration{
		"rotation-seed": runtime.MakeAction[rotationSeed, map[string]any, *awscfg.Configuration](),
	}}
	libs := map[string]*runtime.Library{"sm": lib, "test": testLibrary}
	path := filepath.Join("testdata", "ub", "secret-rotation-runtime", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	store, err := local.NewStore(t.TempDir(), "rotation", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body,
		Libraries: libs, Store: store}
}

func rotationInputs(api *rotationAPI) map[string]any {
	return map[string]any{"endpoint": api.url, "id": "alias", "rules": map[string]any{
		"automatically-after-days": int64(1)}, "lambda": nil, "immediate": true, "trigger": "initial"}
}

func rotationStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.rotation" {
			return step
		}
	}
	t.Fatal("rotation step missing")
	return runtime.PlanStep{}
}

func rotationRequest(id string, immediate bool, rules map[string]any) rotationCall {
	return rotationCall{"RotateSecret", map[string]any{"SecretId": id,
		"RotateImmediately": immediate, "RotationRules": rules}}
}

func TestSecretRotationNativeLifecycle(t *testing.T) {
	api := rotationEndpoint(t)
	e := rotationExecutor(t, "evaluated")
	e.Inputs = rotationInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []rotationCall{rotationRequest("alias", true,
		map[string]any{"AutomaticallyAfterDays": float64(1)})}, api.mutations(t))
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	require.Equal(t, map[string]any{"arn": rotationTestARN, "secret-id": rotationTestARN,
		"rotation-enabled": true, "rotation-lambda-arn": "", "rotation-rules": map[string]any{
			"automatically-after-days": int64(1), "duration": "24h", "schedule-expression": nil}},
		snapshot.Find("resource.rotation").Outputs)
	plan := savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionNoOp, rotationStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Empty(t, api.mutations(t))
	e.Inputs["immediate"] = false
	plan = savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionUpdate, rotationStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Empty(t, api.mutations(t))
	rules := map[string]any{"schedule-expression": "cron(0 2 * * ? *)", "duration": "2h"}
	e.Inputs["rules"] = rules
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	want := rotationRequest(rotationTestARN, false,
		map[string]any{"ScheduleExpression": "cron(0 2 * * ? *)", "Duration": "2h"})
	require.Equal(t, []rotationCall{want}, api.mutations(t))
	require.Equal(t, runtime.DecisionNoOp, rotationStep(t, savedPolicyPlan(t, e)).Decision)
	remote := api.secrets[rotationTestARN]
	remote.enabled = false
	api.secrets[rotationTestARN] = remote
	plan = savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionUpdate, rotationStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, []rotationCall{want}, api.mutations(t))
	e.Inputs["id"] = rotationTestARN + "-new"
	plan = savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionReplace, rotationStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	want.Body["SecretId"] = rotationTestARN + "-new"
	require.Equal(t, []rotationCall{{"CancelRotateSecret", map[string]any{
		"SecretId": rotationTestARN}},
		want}, api.mutations(t))
	e.Destroy = true
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []rotationCall{{"CancelRotateSecret", map[string]any{
		"SecretId": rotationTestARN + "-new"}}}, api.mutations(t))
	require.False(t, api.secrets[rotationTestARN+"-new"].enabled)
}

func TestSecretRotationNativeDefaultAndVocabulary(t *testing.T) {
	for _, rules := range []map[string]any{
		{"automatically-after-days": int64(1)},
		{"automatically-after-days": int64(1000)},
		{"schedule-expression": "@@@X@@@", "duration": "@@@h@@@"},
	} {
		t.Run(fmt.Sprint(rules), func(t *testing.T) {
			api := rotationEndpoint(t)
			e := rotationExecutor(t, "default")
			e.Inputs = rotationInputs(api)
			e.Inputs["rules"] = rules
			plan := savedPolicyPlan(t, e)
			require.Equal(t, true, rotationStep(t, plan).Inputs["rotate-immediately"])
			_, err := e.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			converted := map[string]any{}
			for name, value := range rules {
				key := map[string]string{"automatically-after-days": "AutomaticallyAfterDays",
					"schedule-expression": "ScheduleExpression", "duration": "Duration"}[name]
				if number, ok := value.(int64); ok {
					value = float64(number)
				}
				converted[key] = value
			}
			require.Equal(t, []rotationCall{rotationRequest("alias", true, converted)}, api.mutations(t))
		})
	}
}

func TestSecretRotationNativeAcceptedScheduleBaseline(t *testing.T) {
	api := rotationEndpoint(t)
	api.synthesizeSchedule = true
	e := rotationExecutor(t, "evaluated")
	e.Inputs = rotationInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []rotationCall{rotationRequest("alias", true,
		map[string]any{"AutomaticallyAfterDays": float64(1)})}, api.mutations(t))
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	require.Equal(t, map[string]any{"automatically-after-days": nil, "duration": "24h",
		"schedule-expression": "rate(1 day)"},
		snapshot.Find("resource.rotation").Outputs["rotation-rules"])
	plan := savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionNoOp, rotationStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Empty(t, api.mutations(t))
	e.Inputs["immediate"] = false
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Empty(t, api.mutations(t))
	e.Inputs["rules"] = map[string]any{"automatically-after-days": int64(2)}
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []rotationCall{rotationRequest(rotationTestARN, false,
		map[string]any{"AutomaticallyAfterDays": float64(2)})}, api.mutations(t))
	e.Inputs["rules"] = map[string]any{"schedule-expression": "rate(2 days)"}
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	want := rotationRequest(rotationTestARN, false,
		map[string]any{"ScheduleExpression": "rate(2 days)"})
	require.Equal(t, []rotationCall{want}, api.mutations(t))
	remote := api.secrets[rotationTestARN]
	remote.rules = map[string]any{"ScheduleExpression": "rate(9 days)", "Duration": "24h"}
	api.secrets[rotationTestARN] = remote
	plan = savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionUpdate, rotationStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, []rotationCall{want}, api.mutations(t))
	require.Equal(t, runtime.DecisionNoOp, rotationStep(t, savedPolicyPlan(t, e)).Decision)
}

type rotationInvalid struct {
	name, field, diagnostic string
	value                   any
}

func invalidRotationInputs() []rotationInvalid {
	return []rotationInvalid{
		{"null identity", "id", `field "secret-id": required but is null`, nil},
		{"null rules", "rules", `field "rotation-rules": required but is null`, nil},
		{"neither", "rules", "exactly one", map[string]any{}},
		{"both", "rules", "exactly one", map[string]any{"automatically-after-days": int64(1),
			"schedule-expression": "rate(1 day)"}},
		{"zero", "rules", "must be 1-1000", map[string]any{"automatically-after-days": int64(0)}},
		{"over", "rules", "must be 1-1000", map[string]any{"automatically-after-days": int64(1001)}},
		{"duration", "rules", "duration must match", map[string]any{"automatically-after-days": int64(1),
			"duration": "@@@"}},
		{"schedule", "rules", "schedule-expression has no matching text",
			map[string]any{"schedule-expression": "@@@"}},
	}
}

func requireRotationDiagnostic(t *testing.T, err error, invalid rotationInvalid) {
	t.Helper()
	require.ErrorContains(t, err, "resource.rotation")
	require.ErrorContains(t, err, invalid.diagnostic)
	if invalid.value != nil {
		require.ErrorContains(t, err, "constraints[")
	}
}

func TestSecretRotationNativeEvaluatedSavedAndHistorical(t *testing.T) {
	api := rotationEndpoint(t)
	e := rotationExecutor(t, "evaluated")
	e.Inputs = rotationInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	api.mutations(t)
	for _, invalid := range invalidRotationInputs() {
		t.Run(invalid.name, func(t *testing.T) {
			e.Inputs = rotationInputs(api)
			plan := savedPolicyPlan(t, e)
			require.Equal(t, runtime.DecisionNoOp, rotationStep(t, plan).Decision)
			e.Inputs[invalid.field] = invalid.value
			_, err := e.Plan(t.Context())
			requireRotationDiagnostic(t, err, invalid)
			require.Empty(t, api.mutations(t))
			_, err = e.ApplyPlan(t.Context(), plan)
			requireRotationDiagnostic(t, err, invalid)
			require.Empty(t, api.mutations(t))
		})
	}
	e.Inputs = rotationInputs(api)
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.rotation").Inputs["secret-id"] = nil
	snapshot.Find("resource.rotation").Inputs["rotation-rules"] = map[string]any{}
	revision, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(revision))
	e.Destroy = true
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []rotationCall{{"CancelRotateSecret", map[string]any{
		"SecretId": rotationTestARN}}},
		api.mutations(t))
}

func TestSecretRotationNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		t.Run(stage, func(t *testing.T) {
			api := rotationEndpoint(t)
			e := rotationExecutor(t, "deferred")
			e.Inputs = rotationInputs(api)
			if stage != "create" {
				_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
				require.NoError(t, err)
			}
			for i, invalid := range append(invalidRotationInputs(), rotationInvalid{name: "valid"}) {
				t.Run(invalid.name, func(t *testing.T) {
					e.Inputs = rotationInputs(api)
					e.Inputs["trigger"] = fmt.Sprint(i)
					if stage == "replace" {
						e.Inputs["id"] = rotationTestARN + "-new"
					}
					if stage == "update" {
						e.Inputs["immediate"] = false
					}
					if invalid.field != "" {
						e.Inputs[invalid.field] = invalid.value
					}
					plan := savedPolicyPlan(t, e)
					require.Equal(t, map[string][]string{"secret-id": {"action.seed.value-id"},
						"rotation-rules":      {"action.seed.value-rules"},
						"rotation-lambda-arn": {"action.seed.value-lambda"}},
						rotationStep(t, plan).UnresolvedInputs)
					api.mutations(t)
					e.Inputs = nil
					_, err := e.ApplyPlan(t.Context(), plan)
					if invalid.field != "" {
						requireRotationDiagnostic(t, err, invalid)
						require.Empty(t, api.mutations(t))
						return
					}
					require.NoError(t, err)
					var want []rotationCall
					switch stage {
					case "create":
						want = []rotationCall{rotationRequest("alias", true,
							map[string]any{"AutomaticallyAfterDays": float64(1)})}
					case "replace":
						want = []rotationCall{{"CancelRotateSecret",
							map[string]any{"SecretId": rotationTestARN}},
							rotationRequest(rotationTestARN+"-new", true,
								map[string]any{"AutomaticallyAfterDays": float64(1)})}
					}
					require.Equal(t, want, api.mutations(t))
				})
			}
		})
	}
}

func TestSecretRotationNativeARNPreflight(t *testing.T) {
	for _, fixture := range []string{"evaluated", "deferred"} {
		for _, stage := range []string{"create", "update", "replace"} {
			t.Run(fixture+"/"+stage, func(t *testing.T) {
				api := rotationEndpoint(t)
				e := rotationExecutor(t, fixture)
				e.Inputs = rotationInputs(api)
				if stage != "create" {
					_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
					require.NoError(t, err)
				}
				e.Inputs["lambda"] = "arn:other:lambda:::function:invalid"
				e.Inputs["trigger"] = "invalid"
				if stage == "replace" {
					e.Inputs["id"] = rotationTestARN + "-new"
				}
				plan := savedPolicyPlan(t, e)
				api.mutations(t)
				e.Inputs = nil
				_, err := e.ApplyPlan(t.Context(), plan)
				require.ErrorContains(t, err, "rotation-lambda-arn must be a valid ARN")
				require.Empty(t, api.mutations(t))
			})
		}
	}
}

func TestSecretRotationNativeAcceptedCreateRecovery(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			api := rotationEndpoint(t)
			if enabled {
				api.secrets[rotationTestARN] = rotationRemote{enabled: true,
					lambda: "arn:aws:lambda:::function:previous", rules: map[string]any{
						"ScheduleExpression": "rate(9 days)", "AutomaticallyAfterDays": float64(9),
						"Duration": "2h"}}
			}
			e := rotationExecutor(t, "evaluated")
			e.Inputs = rotationInputs(api)
			api.failAfterRotate = true
			_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
			require.ErrorContains(t, err, "read failed")
			want := []rotationCall{rotationRequest("alias", true,
				map[string]any{"AutomaticallyAfterDays": float64(1)})}
			if enabled {
				restore := rotationRequest(rotationTestARN, false, map[string]any{
					"ScheduleExpression": "rate(9 days)", "Duration": "2h"})
				restore.Body["RotationLambdaARN"] = "arn:aws:lambda:::function:previous"
				want = append(want, restore)
			} else {
				want = append(want, rotationCall{"CancelRotateSecret",
					map[string]any{"SecretId": rotationTestARN}})
			}
			require.Equal(t, want, api.mutations(t))
			require.Equal(t, enabled, api.secrets[rotationTestARN].enabled)
			snapshot, err := e.Store.Current()
			if err == nil {
				require.Nil(t, snapshot.Find("resource.rotation"))
			} else {
				require.ErrorContains(t, err, "no current snapshot")
			}
		})
	}
}

func TestSecretRotationCompiledCLIPlans(t *testing.T) {
	module, core := libraryModuleRoot(t), unobinModuleRoot(t)
	directory := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: "testdata/ub/secret-rotation-runtime/evaluated", OutDir: directory, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(dir string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(dir), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	api := rotationEndpoint(t)
	config, err := os.ReadFile("testdata/ub/secret-rotation-runtime/evaluated/config.ub")
	require.NoError(t, err)
	config = []byte(strings.ReplaceAll(string(config), "ENDPOINT", api.url))
	configPath := filepath.Join(directory, "config.ub")
	planPath := filepath.Join(directory, "saved.plan")
	require.NoError(t, os.WriteFile(configPath, config, 0o600))
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = directory
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, string(output))
		return output
	}
	open := func() *runtime.PlanFile {
		t.Helper()
		encoded, err := os.ReadFile(planPath)
		require.NoError(t, err)
		plan, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return plan
	}
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionCreate, rotationStep(t, open()).Decision)
	run("apply", planPath)
	require.Equal(t, []rotationCall{rotationRequest(rotationTestARN, true,
		map[string]any{"AutomaticallyAfterDays": float64(1)})}, api.mutations(t))
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionNoOp, rotationStep(t, open()).Decision)
	run("apply", planPath)
	require.Empty(t, api.mutations(t))
	for _, tc := range []struct{ from, to, diagnostic string }{
		{"automatically-after-days: 1", "automatically-after-days: 0", "must be 1-1000"},
		{"automatically-after-days: 1", "automatically-after-days: 1001", "must be 1-1000"},
		{"automatically-after-days: 1", "duration: '@@@'", "exactly one"},
		{"automatically-after-days: 1", "schedule-expression: '@@@'", "no matching text"},
		{"'" + rotationTestARN + "'", "null", "required but is null"},
	} {
		invalid := strings.ReplaceAll(string(config), tc.from, tc.to)
		require.NotEqual(t, string(config), invalid)
		require.NoError(t, os.WriteFile(configPath, []byte(invalid), 0o600))
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
			"--allow-version-mismatch")
		cmd.Dir = directory
		output, err := cmd.CombinedOutput()
		require.Error(t, err, string(output))
		require.Contains(t, string(output), tc.diagnostic)
		require.Empty(t, api.mutations(t))
	}
}
