package ecr

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	sdkstate "github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

type pullCacheCall struct {
	Operation string
	Body      map[string]any
	Region    string
}
type pullCacheAPI struct {
	url      string
	calls    []pullCacheCall
	rule     map[string]any
	failRead bool
	omitRead string
}

func pullCacheEndpoint(t *testing.T) *pullCacheAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "pull-cache-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "pull-cache-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	api := &pullCacheAPI{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"),
			"AmazonEC2ContainerRegistry_V20150921.")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		region := strings.Split(r.Header.Get("Authorization"), "/")[2]
		api.calls = append(api.calls, pullCacheCall{operation, body, region})
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch operation {
		case "CreatePullThroughCacheRule":
			if api.rule != nil {
				w.WriteHeader(400)
				_, _ = io.WriteString(w,
					`{"__type":"PullThroughCacheRuleAlreadyExistsException","message":"exists"}`)
				return
			}
			api.rule = maps.Clone(body)
			api.rule["registryId"] = "123456789012"
			if _, ok := api.rule["upstreamRepositoryPrefix"]; !ok {
				api.rule["upstreamRepositoryPrefix"] = "ROOT"
			}
			require.NoError(t, json.NewEncoder(w).Encode(api.rule))
		case "DescribePullThroughCacheRules":
			prefix := "cache"
			if api.rule != nil {
				prefix = api.rule["ecrRepositoryPrefix"].(string)
			}
			require.Equal(t, map[string]any{"ecrRepositoryPrefixes": []any{prefix}}, body)
			if api.failRead {
				w.WriteHeader(400)
				_, _ = io.WriteString(w,
					`{"__type":"InvalidParameterException","message":"read failed"}`)
				return
			}
			var rules []any
			if api.rule != nil {
				rule := maps.Clone(api.rule)
				delete(rule, api.omitRead)
				rules = []any{rule}
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"pullThroughCacheRules": rules}))
		case "UpdatePullThroughCacheRule":
			for _, key := range []string{"credentialArn", "customRoleArn"} {
				if value, ok := body[key]; ok {
					api.rule[key] = value
				}
			}
			_, _ = io.WriteString(w, `{}`)
		case "DeletePullThroughCacheRule":
			api.rule = nil
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}
func (api *pullCacheAPI) mutations() []pullCacheCall {
	var result []pullCacheCall
	for _, call := range api.calls {
		if call.Operation != "DescribePullThroughCacheRules" {
			result = append(result, call)
		}
	}
	api.calls = nil
	return result
}
func pullCacheExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(), "github.com/cloudboss/unobin-library-aws//service/ecr")
	lib.Schema = readLibrarySchema(t)
	lib.Schema.Resources["pull-through-cache-rule"].EvaluatedInputs =
		maps.Clone(lib.Schema.Resources["pull-through-cache-rule"].Inputs)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.pull-through-cache-rule": lib.Schema.Resources["pull-through-cache-rule"].Constraints,
	}
	libs := map[string]*runtime.Library{
		"ecr": lib, "test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[replicationSeed, map[string]any, *awscfg.Configuration](),
		}}}
	path := filepath.Join("testdata", "ub", "pull-cache-runtime", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	store, err := local.NewStore(t.TempDir(), "pull-cache", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body,
		Libraries: libs, Store: store}
}
func pullCacheInputs(api *pullCacheAPI) map[string]any {
	return map[string]any{"endpoint": api.url, "region": "us-east-1", "prefix": "cache",
		"url": "public.ecr.aws", "upstream": nil, "credential": "arn:aws::::credential",
		"role": "arn:aws::::role", "trigger": "initial"}
}
func savedPullCachePlan(t *testing.T, e *runtime.Executor) *runtime.PlanFile {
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
func pullCacheStep(t *testing.T, p *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range p.Steps {
		if step.Address == "resource.cache" {
			return step
		}
	}
	t.Fatal("cache step missing")
	return runtime.PlanStep{}
}
func pullCacheMutation(op, region string, body map[string]any) pullCacheCall {
	return pullCacheCall{op, body, region}
}
func pullCacheCreate(region string) pullCacheCall {
	return pullCacheMutation("CreatePullThroughCacheRule", region, map[string]any{
		"ecrRepositoryPrefix": "cache", "upstreamRegistryUrl": "public.ecr.aws",
		"credentialArn": "arn:aws::::credential", "customRoleArn": "arn:aws::::role"})
}
func pullCacheDelete(region string) pullCacheCall {
	return pullCacheMutation("DeletePullThroughCacheRule", region, map[string]any{
		"ecrRepositoryPrefix": "cache", "registryId": "123456789012"})
}
func TestPullCacheNativeLifecycle(t *testing.T) {
	api := pullCacheEndpoint(t)
	e := pullCacheExecutor(t, "evaluated")
	e.Inputs = pullCacheInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []pullCacheCall{pullCacheCreate("us-east-1")}, api.mutations())
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	require.Equal(t, map[string]any{"ecr-repository-prefix": "cache",
		"upstream-registry-url": "public.ecr.aws", "upstream-repository-prefix": "ROOT",
		"credential-arn": "arn:aws::::credential", "custom-role-arn": "arn:aws::::role",
		"registry-id": "123456789012", "region": "us-east-1"}, snapshot.Find("resource.cache").Outputs)
	plan := savedPullCachePlan(t, e)
	require.Equal(t, runtime.DecisionNoOp, pullCacheStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Empty(t, api.mutations())
	api.rule["credentialArn"] = "arn:aws::::drift"
	plan = savedPullCachePlan(t, e)
	require.Equal(t, runtime.DecisionUpdate, pullCacheStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, []pullCacheCall{pullCacheMutation("UpdatePullThroughCacheRule", "us-east-1",
		map[string]any{"ecrRepositoryPrefix": "cache", "credentialArn": "arn:aws::::credential",
			"customRoleArn": "arn:aws::::role"})}, api.mutations())
	e.Inputs["credential"] = nil
	e.Inputs["role"] = ""
	_, err = e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []pullCacheCall{pullCacheMutation("UpdatePullThroughCacheRule", "us-east-1",
		map[string]any{"ecrRepositoryPrefix": "cache"})}, api.mutations())
	e.Inputs["region"] = "us-west-2"
	plan = savedPullCachePlan(t, e)
	require.Equal(t, runtime.DecisionReplace, pullCacheStep(t, plan).Decision)
	_, err = e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, []pullCacheCall{pullCacheDelete("us-east-1"),
		pullCacheMutation("CreatePullThroughCacheRule", "us-west-2", map[string]any{
			"ecrRepositoryPrefix": "cache", "upstreamRegistryUrl": "public.ecr.aws"})}, api.mutations())
	e.Destroy = true
	_, err = e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []pullCacheCall{pullCacheDelete("us-west-2")}, api.mutations())
}

type pullCacheInvalid struct {
	name, field string
	value       any
	diagnostic  string
	native      bool
}

func pullCacheInvalidInputs() []pullCacheInvalid {
	cases := []pullCacheInvalid{
		{"null-prefix", "prefix", nil, "required but is null", false},
		{"null-url", "url", nil, "required but is null", false},
		{"bad-arn", "credential", "bad", "credential-arn must be a valid ARN", false},
	}
	for _, field := range []string{"prefix", "upstream"} {
		for _, value := range []string{"", "x", strings.Repeat("a", 31), "UPPER", "Root", "éé", "a//b",
			"a..b", "/ab", "a-/b", "a_b/" + strings.Repeat("x", 30)} {
			cases = append(cases, pullCacheInvalid{fmt.Sprintf("%s/%s", field, value), field, value,
				"repository-prefix must", true})
		}
	}
	return cases
}
func requirePullCacheDiagnostic(t *testing.T, err error, tc pullCacheInvalid) {
	t.Helper()
	require.ErrorContains(t, err, "resource.cache")
	require.ErrorContains(t, err, tc.diagnostic)
	if tc.native {
		require.ErrorContains(t, err, "constraints[")
	}
}
func TestPullCacheNativeInvalidAndSavedNoOp(t *testing.T) {
	api := pullCacheEndpoint(t)
	e := pullCacheExecutor(t, "evaluated")
	e.Inputs = pullCacheInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.NoError(t, err)
	api.mutations()
	for _, tc := range pullCacheInvalidInputs() {
		if tc.name == "bad-arn" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			e.Inputs = pullCacheInputs(api)
			saved := savedPullCachePlan(t, e)
			require.Equal(t, runtime.DecisionNoOp, pullCacheStep(t, saved).Decision)
			api.mutations()
			e.Inputs[tc.field] = tc.value
			_, err := e.Plan(t.Context())
			requirePullCacheDiagnostic(t, err, tc)
			require.Empty(t, api.mutations())
			_, err = e.ApplyPlan(t.Context(), saved)
			requirePullCacheDiagnostic(t, err, tc)
			require.Empty(t, api.mutations())
		})
	}
	e.Inputs = pullCacheInputs(api)
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.cache").Inputs["ecr-repository-prefix"] = "INVALID"
	revision, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(revision))
	e.Destroy = true
	_, err = e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.NoError(t, err)
	require.Equal(t, []pullCacheCall{pullCacheDelete("us-east-1")}, api.mutations())
}
func TestPullCacheNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		t.Run(stage, func(t *testing.T) {
			api := pullCacheEndpoint(t)
			e := pullCacheExecutor(t, "deferred")
			e.Inputs = pullCacheInputs(api)
			if stage != "create" {
				_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
				require.NoError(t, err)
			}
			api.mutations()
			cases := append(pullCacheInvalidInputs(), pullCacheInvalid{name: "valid"})
			for index, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					e.Inputs = pullCacheInputs(api)
					e.Inputs["trigger"] = fmt.Sprintf("change-%d", index)
					if stage == "replace" {
						e.Inputs["region"] = "us-west-2"
					}
					if stage == "update" {
						e.Inputs["role"] = "arn:aws::::new"
					}
					if tc.field != "" {
						e.Inputs[tc.field] = tc.value
					}
					saved := savedPullCachePlan(t, e)
					require.Equal(t, map[string][]string{"ecr-repository-prefix": {"action.seed.value.prefix"},
						"upstream-registry-url":      {"action.seed.value.url"},
						"upstream-repository-prefix": {"action.seed.value.upstream"},
						"credential-arn":             {"action.seed.value.credential"},
						"custom-role-arn":            {"action.seed.value.role"},
					}, pullCacheStep(t, saved).UnresolvedInputs)
					api.mutations()
					e.Inputs = nil
					_, err := e.ApplyPlan(t.Context(), saved)
					if tc.field != "" {
						requirePullCacheDiagnostic(t, err, tc)
						require.Empty(t, api.mutations())
						return
					}
					require.NoError(t, err)
					var want []pullCacheCall
					switch stage {
					case "create":
						want = []pullCacheCall{pullCacheCreate("us-east-1")}
					case "update":
						want = []pullCacheCall{pullCacheMutation("UpdatePullThroughCacheRule", "us-east-1",
							map[string]any{"ecrRepositoryPrefix": "cache", "credentialArn": "arn:aws::::credential",
								"customRoleArn": "arn:aws::::new"})}
					case "replace":
						want = []pullCacheCall{pullCacheDelete("us-east-1"), pullCacheCreate("us-west-2")}
					}
					require.Equal(t, want, api.mutations())
				})
			}
		})
	}
}
func TestPullCacheNativeReplacementAndAbsence(t *testing.T) {
	for _, field := range []string{"url", "upstream", "prefix", "observed-url", "observed-upstream",
		"absence"} {
		t.Run(field, func(t *testing.T) {
			api := pullCacheEndpoint(t)
			e := pullCacheExecutor(t, "evaluated")
			e.Inputs = pullCacheInputs(api)
			_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
			require.NoError(t, err)
			api.mutations()
			decision := runtime.DecisionReplace
			switch field {
			case "url":
				e.Inputs["url"] = "new.example"
			case "upstream":
				e.Inputs["upstream"] = "ROOT"
			case "prefix":
				e.Inputs["prefix"] = "new-cache"
			case "observed-url":
				api.rule["upstreamRegistryUrl"] = "drift.example"
			case "observed-upstream":
				api.rule["upstreamRepositoryPrefix"] = "drift"
			case "absence":
				api.rule = nil
				decision = runtime.DecisionCreate
			}
			plan := savedPullCachePlan(t, e)
			require.Equal(t, decision, pullCacheStep(t, plan).Decision)
			_, err = e.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			calls := api.mutations()
			require.NotEmpty(t, calls)
			if decision == runtime.DecisionReplace {
				require.Equal(t, pullCacheDelete("us-east-1"), calls[0])
			}
		})
	}
}

func TestPullCacheNativeOtherwiseNoOp(t *testing.T) {
	api := pullCacheEndpoint(t)
	e := pullCacheExecutor(t, "evaluated")
	e.Inputs = pullCacheInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.NoError(t, err)
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.cache").Inputs["ecr-repository-prefix"] = "INVALID"
	revision, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(revision))
	api.mutations()
	e.Inputs["prefix"] = "INVALID"
	_, err = e.Plan(t.Context())
	require.ErrorContains(t, err, "resource.cache:")
	require.ErrorContains(t, err, "constraints[")
	require.ErrorContains(t, err, "repository prefix syntax")
	require.Empty(t, api.mutations())
}
func TestPullCacheNativeAcceptedCreateCleanup(t *testing.T) {
	api := pullCacheEndpoint(t)
	api.failRead = true
	e := pullCacheExecutor(t, "evaluated")
	e.Inputs = pullCacheInputs(api)
	_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
	require.ErrorContains(t, err, "reading ECR Pull Through Cache Rule (cache)")
	require.Equal(t, []pullCacheCall{pullCacheCreate("us-east-1"),
		pullCacheDelete("us-east-1")}, api.mutations())
	require.Nil(t, api.rule)
	snapshot, err := e.Store.Current()
	require.ErrorIs(t, err, sdkstate.ErrNoCurrent)
	require.Nil(t, snapshot)
}

func TestPullCacheNativeIncompleteIdentityCleanup(t *testing.T) {
	for _, field := range []string{"ecrRepositoryPrefix", "registryId"} {
		t.Run(field, func(t *testing.T) {
			api := pullCacheEndpoint(t)
			api.omitRead = field
			e := pullCacheExecutor(t, "evaluated")
			e.Inputs = pullCacheInputs(api)
			_, err := e.ApplyPlan(t.Context(), savedPullCachePlan(t, e))
			require.ErrorContains(t, err, "saved identity requires prefix, registry-id and region")
			require.Equal(t, []pullCacheCall{pullCacheCreate("us-east-1"),
				pullCacheMutation("DescribePullThroughCacheRules", "us-east-1",
					map[string]any{"ecrRepositoryPrefixes": []any{"cache"}}),
				pullCacheDelete("us-east-1")}, api.calls)
			require.Nil(t, api.rule)
			snapshot, err := e.Store.Current()
			require.ErrorIs(t, err, sdkstate.ErrNoCurrent)
			require.Nil(t, snapshot)
		})
	}
}
