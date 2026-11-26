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
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

const policyTestARN = "arn:aws:secretsmanager:us-east-1:123456789012:secret:test"
const policyTestDocument = `{"Statement":{"Action":"secretsmanager:GetSecretValue",` +
	`"Effect":"Allow",` +
	`"Principal":{"AWS":"123456789012"},"Resource":"*"},"Version":"2012-10-17"}`

type policySeed struct {
	ARN    any `ub:"arn"`
	Policy any `ub:"policy"`
}

func (s *policySeed) Run(context.Context, *awscfg.Configuration) (map[string]any, error) {
	return map[string]any{"value-arn": s.ARN, "value-policy": s.Policy}, nil
}

type policyCall struct {
	Operation string
	Body      map[string]any
}

type policyAPI struct {
	sync.Mutex
	url          string
	policies     map[string]string
	calls        []policyCall
	missing      bool
	missingKind  string
	failAfterPut bool
	failed       bool
}

func policyEndpoint(t *testing.T) *policyAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "policy-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "policy-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	api := &policyAPI{policies: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		require.Contains(t, r.Header.Get("Authorization"), "Credential=policy-access/")
		require.Contains(t, r.Header.Get("Authorization"), "/us-east-1/secretsmanager/aws4_request")
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "secretsmanager.")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.calls = append(api.calls, policyCall{operation, body})
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		id, _ := body["SecretId"].(string)
		switch operation {
		case "PutResourcePolicy":
			api.policies[id] = body["ResourcePolicy"].(string)
			api.missing = false
			if api.failAfterPut {
				api.failed = true
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"ARN": id}))
		case "GetResourcePolicy":
			if api.failed || api.missing {
				w.WriteHeader(http.StatusBadRequest)
				kind, message := "ResourceNotFoundException", "gone"
				if api.missingKind == "marked" {
					kind, message = "InvalidRequestException",
						"You can't perform this operation on the secret because it was marked for deletion"
				}
				if api.failed {
					kind, message = "InvalidRequestException", "read failed"
				}
				require.NoError(t, json.NewEncoder(w).Encode(map[string]string{
					"__type": kind, "Message": message}))
				return
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"ARN": id, "ResourcePolicy": api.policies[id]}))
		case "DeleteResourcePolicy":
			delete(api.policies, id)
			api.failed = false
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (api *policyAPI) takeCalls() []policyCall {
	api.Lock()
	defer api.Unlock()
	calls := api.calls
	api.calls = nil
	return calls
}

func (api *policyAPI) mutations() []policyCall {
	var calls []policyCall
	for _, call := range api.takeCalls() {
		if call.Operation != "GetResourcePolicy" {
			calls = append(calls, call)
		}
	}
	return calls
}

func policyExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(),
		"github.com/cloudboss/unobin-library-aws//service/secretsmanager")
	lib.Schema = readLibrarySchema(t)
	lib.Schema.Resources["secret-policy"].EvaluatedInputs =
		maps.Clone(lib.Schema.Resources["secret-policy"].Inputs)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.secret-policy": lib.Schema.Resources["secret-policy"].Constraints,
	}
	testLibrary := &runtime.Library{Actions: map[string]runtime.ActionRegistration{
		"seed": runtime.MakeAction[policySeed, map[string]any, *awscfg.Configuration](),
	}}
	libs := map[string]*runtime.Library{"sm": lib, "test": testLibrary}
	path := filepath.Join("testdata", "ub", "secret-policy-runtime", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	store, err := local.NewStore(t.TempDir(), "policy", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body,
		Libraries: libs, Store: store}
}

func policyInputs(api *policyAPI) map[string]any {
	return map[string]any{"endpoint": api.url, "arn": policyTestARN, "policy": policyTestDocument,
		"block": nil, "trigger": "initial"}
}

func savedPolicyPlan(t *testing.T, e *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := e.Plan(t.Context())
	require.NoError(t, err)
	encoded, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}

func policyStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.policy" {
			return step
		}
	}
	t.Fatal("policy step missing")
	return runtime.PlanStep{}
}

func policyPut(id, document string, flag any) policyCall {
	body := map[string]any{"SecretId": id, "ResourcePolicy": document}
	if flag != nil {
		body["BlockPublicPolicy"] = flag
	}
	return policyCall{"PutResourcePolicy", body}
}

func TestSecretPolicyNativeLifecycle(t *testing.T) {
	api := policyEndpoint(t)
	e := policyExecutor(t, "evaluated")
	e.Inputs = policyInputs(api)
	create := savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionCreate, policyStep(t, create).Decision)
	_, err := e.ApplyPlan(t.Context(), create)
	require.NoError(t, err)
	require.Equal(t, []policyCall{policyPut(policyTestARN, policyTestDocument, nil)},
		api.mutations())
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	require.Equal(t, map[string]any{"arn": policyTestARN, "policy": policyTestDocument},
		snapshot.Find("resource.policy").Outputs)
	unchanged := savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionNoOp, policyStep(t, unchanged).Decision)
	_, err = e.ApplyPlan(t.Context(), unchanged)
	require.NoError(t, err)
	require.Empty(t, api.mutations())
	equivalent := strings.ReplaceAll(policyTestDocument, `"AWS":"123456789012"`,
		`"AWS":["arn:aws:iam::123456789012:root"]`)
	api.policies[policyTestARN] = equivalent
	require.Equal(t, runtime.DecisionNoOp, policyStep(t, savedPolicyPlan(t, e)).Decision)
	e.Inputs["policy"] = equivalent
	require.Equal(t, runtime.DecisionNoOp, policyStep(t, savedPolicyPlan(t, e)).Decision)
	e.Inputs["policy"] = policyTestDocument
	for _, drift := range []string{"", `{"Statement":{"Action":"other"}}`} {
		api.policies[policyTestARN] = drift
		plan := savedPolicyPlan(t, e)
		require.Equal(t, runtime.DecisionUpdate, policyStep(t, plan).Decision)
		_, err = e.ApplyPlan(t.Context(), plan)
		require.NoError(t, err)
		require.Equal(t, []policyCall{policyPut(policyTestARN, policyTestDocument, false)},
			api.mutations())
	}
	for _, flag := range []any{true, nil, false} {
		e.Inputs["block"] = flag
		plan := savedPolicyPlan(t, e)
		if flag == false {
			require.Equal(t, runtime.DecisionNoOp, policyStep(t, plan).Decision)
		} else {
			require.Equal(t, runtime.DecisionUpdate, policyStep(t, plan).Decision)
		}
		_, err = e.ApplyPlan(t.Context(), plan)
		require.NoError(t, err)
		if flag == false {
			require.Empty(t, api.mutations())
		} else {
			require.Equal(t, []policyCall{policyPut(policyTestARN, policyTestDocument, flag == true)},
				api.mutations())
		}
	}
	e.Inputs["arn"] = policyTestARN + "-new"
	plan := savedPolicyPlan(t, e)
	require.Equal(t, runtime.DecisionReplace, policyStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, []policyCall{{"DeleteResourcePolicy", map[string]any{"SecretId": policyTestARN}},
		policyPut(policyTestARN+"-new", policyTestDocument, nil)}, api.mutations())
	e.Destroy = true
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []policyCall{{"DeleteResourcePolicy",
		map[string]any{"SecretId": policyTestARN + "-new"}}}, api.mutations())
}

type policyInvalid struct {
	name, field, diagnostic string
	value                   any
}

func invalidPolicyInputs() []policyInvalid {
	return []policyInvalid{
		{"null ARN", "arn", "secret-arn is required", nil},
		{"null policy", "policy", "policy is required", nil},
		{"malformed JSON", "policy", "policy must contain", `{`},
		{"multiple JSON", "policy", "policy must contain", `{} {}`},
		{"prefix", "arn", "secret-arn must be", `ARN:aws:x:::r`},
		{"partition", "arn", "secret-arn must be", `arn:other:x:::r`},
		{"region", "arn", "secret-arn must be", `arn:aws:x:US-east-1::r`},
		{"account", "arn", "secret-arn must be", `arn:aws:x::123:r`},
		{"resource", "arn", "secret-arn must be", `arn:aws:x:::`},
	}
}

func requirePolicyDiagnostic(t *testing.T, err error, tc policyInvalid) {
	t.Helper()
	require.ErrorContains(t, err, "resource.policy")
	if tc.value == nil {
		field := tc.field
		if field == "arn" {
			field = "secret-arn"
		}
		require.ErrorContains(t, err, "field \""+field+"\": required but is null")
		return
	}
	require.ErrorContains(t, err, "constraints[")
	require.ErrorContains(t, err, tc.diagnostic)
}

func TestSecretPolicyNativeEvaluatedSavedNoOpAndHistoricalDestroy(t *testing.T) {
	api := policyEndpoint(t)
	e := policyExecutor(t, "evaluated")
	e.Inputs = policyInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	api.takeCalls()
	for _, tc := range invalidPolicyInputs() {
		t.Run(tc.name, func(t *testing.T) {
			e.Inputs = policyInputs(api)
			saved := savedPolicyPlan(t, e)
			require.Equal(t, runtime.DecisionNoOp, policyStep(t, saved).Decision)
			e.Inputs[tc.field] = tc.value
			_, err := e.Plan(t.Context())
			requirePolicyDiagnostic(t, err, tc)
			require.Empty(t, api.mutations())
			_, err = e.ApplyPlan(t.Context(), saved)
			requirePolicyDiagnostic(t, err, tc)
			require.Empty(t, api.mutations())
		})
	}
	e.Inputs = policyInputs(api)
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.policy").Inputs["secret-arn"] = "INVALID"
	snapshot.Find("resource.policy").Inputs["policy"] = "INVALID"
	revision, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(revision))
	e.Destroy = true
	_, err = e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []policyCall{{"DeleteResourcePolicy", map[string]any{"SecretId": policyTestARN}}},
		api.mutations())
}

func TestSecretPolicyNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		t.Run(stage, func(t *testing.T) {
			api := policyEndpoint(t)
			e := policyExecutor(t, "deferred")
			e.Inputs = policyInputs(api)
			if stage != "create" {
				_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
				require.NoError(t, err)
			}
			for i, tc := range append(invalidPolicyInputs(), policyInvalid{name: "valid"}) {
				t.Run(tc.name, func(t *testing.T) {
					e.Inputs = policyInputs(api)
					e.Inputs["trigger"] = fmt.Sprintf("change-%d", i)
					if stage == "replace" {
						e.Inputs["arn"] = policyTestARN + "-new"
					}
					if stage == "update" {
						e.Inputs["block"] = true
					}
					if tc.field != "" {
						e.Inputs[tc.field] = tc.value
					}
					saved := savedPolicyPlan(t, e)
					require.Equal(t, map[string][]string{"secret-arn": {"action.seed.value-arn"},
						"policy": {"action.seed.value-policy"}}, policyStep(t, saved).UnresolvedInputs)
					api.takeCalls()
					e.Inputs = nil
					_, err := e.ApplyPlan(t.Context(), saved)
					if tc.field != "" {
						requirePolicyDiagnostic(t, err, tc)
						require.Empty(t, api.mutations())
						return
					}
					require.NoError(t, err)
					var want []policyCall
					switch stage {
					case "create":
						want = []policyCall{policyPut(policyTestARN, policyTestDocument, nil)}
					case "update":
						want = []policyCall{policyPut(policyTestARN, policyTestDocument, true)}
					case "replace":
						want = []policyCall{{"DeleteResourcePolicy", map[string]any{
							"SecretId": policyTestARN}}, policyPut(policyTestARN+"-new", policyTestDocument, nil)}
					}
					require.Equal(t, want, api.mutations())
				})
			}
		})
	}
}

func TestSecretPolicyNativeARNVocabulary(t *testing.T) {
	api := policyEndpoint(t)
	e := policyExecutor(t, "evaluated")
	for _, arn := range []string{"", "arn:aws::::resource", "arn:aws:s3:::bucket",
		"arn:aws-gov:custom:eusc-de-east-1:aws-managed:any:resource\ncontinued",
		"arn:aws-cn::cn-north-1:aws:resource", "arn:aws:x::third-party:r",
		"arn:aws:x::aws-marketplace:r", "arn:aws:x::partner-managed:r",
		"arn:aws:x::cw1234567890:r"} {
		e.Inputs = policyInputs(api)
		e.Inputs["arn"] = arn
		e.Inputs["policy"] = ""
		require.Equal(t, runtime.DecisionCreate, policyStep(t, savedPolicyPlan(t, e)).Decision)
	}
	require.Empty(t, api.takeCalls())
}

func TestSecretPolicyNativeFailedCreateCleanup(t *testing.T) {
	api := policyEndpoint(t)
	e := policyExecutor(t, "evaluated")
	e.Inputs = policyInputs(api)
	api.failAfterPut = true
	_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
	require.ErrorContains(t, err, "read failed")
	require.Equal(t, []policyCall{policyPut(policyTestARN, policyTestDocument, nil),
		{"DeleteResourcePolicy", map[string]any{"SecretId": policyTestARN}}}, api.mutations())
	snapshot, err := e.Store.Current()
	if err == nil {
		require.Nil(t, snapshot.Find("resource.policy"))
	} else {
		require.ErrorContains(t, err, "no current snapshot")
	}
	require.Empty(t, api.policies)
}

func TestSecretPolicyConversionPreflight(t *testing.T) {
	for _, fixture := range []string{"evaluated", "deferred"} {
		for _, stage := range []string{"create", "update", "replace"} {
			for _, policy := range []string{`1e1000`, `{"Statement":[{"x":1e1000}]}`} {
				t.Run(fixture+"/"+stage+"/"+policy, func(t *testing.T) {
					api := policyEndpoint(t)
					e := policyExecutor(t, fixture)
					e.Inputs = policyInputs(api)
					if stage != "create" {
						_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
						require.NoError(t, err)
					}
					e.Inputs["policy"] = policy
					e.Inputs["trigger"] = "overflow"
					if stage == "replace" {
						e.Inputs["arn"] = policyTestARN + "-new"
					}
					api.takeCalls()
					saved := savedPolicyPlan(t, e)
					if fixture == "deferred" {
						require.Equal(t, map[string][]string{
							"secret-arn": {"action.seed.value-arn"},
							"policy":     {"action.seed.value-policy"},
						}, policyStep(t, saved).UnresolvedInputs)
					} else {
						require.Empty(t, policyStep(t, saved).UnresolvedInputs)
						want := map[string]runtime.Decision{"create": runtime.DecisionCreate,
							"update": runtime.DecisionUpdate, "replace": runtime.DecisionReplace}
						require.Equal(t, want[stage], policyStep(t, saved).Decision)
					}
					e.Inputs = nil
					_, err := e.ApplyPlan(t.Context(), saved)
					require.ErrorContains(t, err, "normalize secret policy")
					require.Empty(t, api.mutations())
					want := map[string]string{}
					if stage != "create" {
						want[policyTestARN] = policyTestDocument
					}
					require.Equal(t, want, api.policies)
				})
			}
		}
	}
}

func TestSecretPolicyNativeMissingRecreates(t *testing.T) {
	for _, kind := range []string{"not-found", "marked"} {
		t.Run(kind, func(t *testing.T) {
			api := policyEndpoint(t)
			e := policyExecutor(t, "evaluated")
			e.Inputs = policyInputs(api)
			_, err := e.ApplyPlan(t.Context(), savedPolicyPlan(t, e))
			require.NoError(t, err)
			api.takeCalls()
			api.missing, api.missingKind = true, kind
			plan := savedPolicyPlan(t, e)
			require.Equal(t, runtime.DecisionCreate, policyStep(t, plan).Decision)
			_, err = e.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			require.Equal(t, []policyCall{policyPut(policyTestARN, policyTestDocument, nil)},
				api.mutations())
		})
	}
}
