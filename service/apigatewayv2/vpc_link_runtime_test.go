package apigatewayv2

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	sdkstate "github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/apigatewayv2"
)

type vpcLinkSeed struct {
	Value map[string]any `ub:"value"`
}
type vpcLinkSeedOutput struct {
	Name    any `ub:"name"`
	Groups  any `ub:"security-group-ids"`
	Subnets any `ub:"subnet-ids"`
	Tags    any `ub:"tags"`
}

func (s *vpcLinkSeed) Run(context.Context, any) (*vpcLinkSeedOutput, error) {
	return &vpcLinkSeedOutput{s.Value["name"], s.Value["security-group-ids"],
		s.Value["subnet-ids"], s.Value["tags"]}, nil
}

type vpcLinkCall struct {
	Method, Path string
	Body         map[string]any
	Query        string
}
type vpcLinkAPI struct {
	mu                   sync.Mutex
	endpoint             string
	entries              map[string]map[string]any
	calls                []vpcLinkCall
	next, reads          int
	failRead             int
	failMethod, failPath string
	missingID            bool
	cancel               func()
}

func newVpcLinkAPI(t *testing.T) *vpcLinkAPI {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "fake")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake")
	t.Setenv("AWS_SESSION_TOKEN", "")
	api := &vpcLinkAPI{entries: map[string]map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		body := map[string]any{}
		if r.Body != nil && (r.Method == "POST" || r.Method == "PATCH") {
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		}
		api.calls = append(api.calls, vpcLinkCall{r.Method, r.URL.Path, body, r.URL.RawQuery})
		fail := func(status int, code, message string) {
			w.Header().Set("X-Amzn-Errortype", code)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
		}
		if r.Method == api.failMethod && strings.Contains(r.URL.Path, api.failPath) {
			fail(403, "AccessDeniedException", "mutation denied")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v2/tags/") {
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			entry := api.entries[id]
			if entry == nil {
				fail(404, "NotFoundException", "missing")
				return
			}
			tags, _ := entry["tags"].(map[string]any)
			if tags == nil {
				tags = map[string]any{}
				entry["tags"] = tags
			}
			switch r.Method {
			case "GET":
				_ = json.NewEncoder(w).Encode(map[string]any{"tags": tags})
			case "DELETE":
				for _, key := range r.URL.Query()["tagKeys"] {
					delete(tags, key)
				}
				fmt.Fprint(w, `{}`)
			case "POST":
				maps.Copy(tags, body["tags"].(map[string]any))
				fmt.Fprint(w, `{}`)
			default:
				t.Errorf("unexpected tag method %s", r.Method)
			}
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v2/vpclinks/")
		switch r.Method {
		case "POST":
			if api.missingID {
				fmt.Fprint(w, `{}`)
				return
			}
			api.next++
			id = fmt.Sprintf("id-%d", api.next)
			entry := maps.Clone(body)
			entry["vpcLinkId"], entry["vpcLinkStatus"] = id, "AVAILABLE"
			api.entries[id] = entry
			_ = json.NewEncoder(w).Encode(map[string]any{"vpcLinkId": id})
		case "GET":
			api.reads++
			if api.failRead == api.reads {
				if api.cancel != nil {
					api.cancel()
					<-r.Context().Done()
					return
				}
				fail(403, "AccessDeniedException", "read failed")
				return
			}
			entry := api.entries[id]
			if entry == nil {
				fail(404, "NotFoundException", "missing")
				return
			}
			_ = json.NewEncoder(w).Encode(entry)
		case "PATCH":
			api.entries[id]["name"] = body["name"]
			fmt.Fprint(w, `{}`)
		case "DELETE":
			delete(api.entries, id)
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	api.endpoint = server.URL
	return api
}

func (a *vpcLinkAPI) takeCalls() []vpcLinkCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls := a.calls
	a.calls = nil
	return calls
}
func vpcLinkMutations(calls []vpcLinkCall) []vpcLinkCall {
	var result []vpcLinkCall
	for _, call := range calls {
		if call.Method != "GET" {
			result = append(result, call)
		}
	}
	return result
}

func vpcLinkLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.Schema = readLibrarySchema(t)
	for _, schema := range lib.Schema.Resources {
		schema.EvaluatedInputs = maps.Clone(schema.Inputs)
	}
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.vpc-link": lib.Schema.Resources["vpc-link"].Constraints,
	}
	return map[string]*runtime.Library{"api": lib, "test": {
		Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[vpcLinkSeed, *vpcLinkSeedOutput, any](),
		},
	}}
}
func vpcLinkInputs() map[string]any {
	return map[string]any{"name": "link", "security-group-ids": []any{"b", "a", "b"},
		"subnet-ids": []any{"s2", "s1", "s2"},
		"tags":       map[string]any{"pass": "initial", "remove": "old", "aws:system": "ignore"}}
}
func vpcLinkExecutor(t *testing.T, fixture string, api *vpcLinkAPI,
	libs map[string]*runtime.Library, store sdkstate.Backend, inputs map[string]any,
) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata", "ub", "vpc-link", "runtime", fixture, "factory.ub")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	f, err := syntax.ParseSource(path, src)
	require.NoError(t, err)
	if store == nil {
		store, err = local.NewStore(t.TempDir(), "vpc-link", "test", encrypters.Noop{})
		require.NoError(t, err)
	}
	body := &f.Factory.Body
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(*body, libs), SyntaxSource: body,
		Libraries: libs, Store: store, Inputs: map[string]any{
			"endpoint": api.endpoint, "link": inputs}}
}
func vpcLinkSaved(t *testing.T, exec *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := exec.Plan(t.Context())
	require.NoError(t, err)
	data, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(data, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}
func vpcLinkStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.subject" {
			return step
		}
	}
	t.Fatal("no subject step")
	return runtime.PlanStep{}
}
func vpcLinkApply(t *testing.T, exec *runtime.Executor, decision runtime.Decision) {
	t.Helper()
	plan := vpcLinkSaved(t, exec)
	require.Equal(t, decision, vpcLinkStep(t, plan).Decision)
	_, err := exec.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
}

func TestVpcLinkNativeCRUDReplacementAndDrift(t *testing.T) {
	api := newVpcLinkAPI(t)
	libs := vpcLinkLibraries(t)
	inputs := vpcLinkInputs()
	exec := vpcLinkExecutor(t, "resolved", api, libs, nil, inputs)
	vpcLinkApply(t, exec, runtime.DecisionCreate)
	require.Equal(t, []vpcLinkCall{{"POST", "/v2/vpclinks", map[string]any{
		"name": "link", "securityGroupIds": []any{"a", "b"}, "subnetIds": []any{"s1", "s2"},
		"tags": map[string]any{"pass": "initial", "remove": "old"}}, ""}},
		vpcLinkMutations(api.takeCalls()))
	snapshot, err := exec.Store.Current()
	require.NoError(t, err)
	require.Equal(t, map[string]any{"vpc-link-id": "id-1",
		"arn": "arn:aws:apigateway:us-east-1::/vpclinks/id-1", "name": "link",
		"security-group-ids": []any{"a", "b"}, "subnet-ids": []any{"s1", "s2"},
		"tags": map[string]any{"pass": "initial", "remove": "old"}},
		snapshot.Find("resource.subject").Outputs)
	inputs["security-group-ids"], inputs["subnet-ids"] = []any{"a", "b"}, []any{"s2", "s1"}
	vpcLinkApply(t, exec, runtime.DecisionNoOp)
	require.Empty(t, vpcLinkMutations(api.takeCalls()))
	api.entries["id-1"]["name"] = "outside"
	api.entries["id-1"]["tags"] = map[string]any{"pass": "outside", "drop": "x", "aws:x": "keep"}
	vpcLinkApply(t, exec, runtime.DecisionUpdate)
	arnPath := "/v2/tags/arn:aws:apigateway:us-east-1::/vpclinks/id-1"
	require.Equal(t, []vpcLinkCall{
		{"DELETE", arnPath, map[string]any{}, "tagKeys=drop"},
		{"POST", arnPath, map[string]any{"tags": map[string]any{
			"pass": "initial", "remove": "old"}}, ""},
		{"PATCH", "/v2/vpclinks/id-1", map[string]any{"name": "link"}, ""},
	}, vpcLinkMutations(api.takeCalls()))
	inputs["tags"] = map[string]any{"empty": "", "pass": "updated"}
	vpcLinkApply(t, exec, runtime.DecisionUpdate)
	require.Equal(t, []vpcLinkCall{
		{"DELETE", arnPath, map[string]any{}, "tagKeys=remove"},
		{"POST", arnPath, map[string]any{"tags": map[string]any{
			"empty": "", "pass": "updated"}}, ""},
	}, vpcLinkMutations(api.takeCalls()))
	inputs["tags"] = nil
	vpcLinkApply(t, exec, runtime.DecisionUpdate)
	require.Equal(t, []vpcLinkCall{{"DELETE", arnPath, map[string]any{},
		"tagKeys=empty&tagKeys=pass"}}, vpcLinkMutations(api.takeCalls()))
	require.Equal(t, map[string]any{"aws:x": "keep"}, api.entries["id-1"]["tags"])
	api.entries["id-1"]["subnetIds"] = []any{"s2", "s1", "s1"}
	vpcLinkApply(t, exec, runtime.DecisionNoOp)
	api.takeCalls()
	api.entries["id-1"]["subnetIds"] = []any{"external"}
	vpcLinkApply(t, exec, runtime.DecisionReplace)
	require.Equal(t, []vpcLinkCall{
		{"DELETE", "/v2/vpclinks/id-1", map[string]any{}, ""},
		{"POST", "/v2/vpclinks", map[string]any{"name": "link",
			"securityGroupIds": []any{"a", "b"}, "subnetIds": []any{"s1", "s2"}}, ""},
	}, vpcLinkMutations(api.takeCalls()))
	inputs["security-group-ids"] = []any{"new"}
	vpcLinkApply(t, exec, runtime.DecisionReplace)
	require.NotContains(t, api.entries, "id-2")
	require.Equal(t, []any{"new"}, api.entries["id-3"]["securityGroupIds"])
	api.entries["id-3"]["securityGroupIds"] = []any{"external"}
	vpcLinkApply(t, exec, runtime.DecisionReplace)
	require.NotContains(t, api.entries, "id-3")
	require.Equal(t, []any{"new"}, api.entries["id-4"]["securityGroupIds"])
	delete(api.entries, "id-4")
	vpcLinkApply(t, exec, runtime.DecisionCreate)
	snapshot, err = exec.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.subject").Inputs["name"] = nil
	revision, err := exec.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, exec.Store.SetCurrent(revision))
	exec.Destroy = true
	vpcLinkApply(t, exec, runtime.DecisionDestroy)
	require.Empty(t, api.entries)
	snapshot, err = exec.Store.Current()
	require.NoError(t, err)
	require.Empty(t, snapshot.Entries)
}

func TestVpcLinkNativeConstraints(t *testing.T) {
	api := newVpcLinkAPI(t)
	libs := vpcLinkLibraries(t)
	for _, tc := range []struct {
		name, field string
		value       any
		rule        int
		message     string
	}{
		{"empty", "name", "", 0, "1 to 128 bytes"},
		{"long", "name", strings.Repeat("x", 129), 0, "1 to 128 bytes"},
		{"multibyte", "name", strings.Repeat("é", 65), 0, "1 to 128 bytes"},
		{"null name", "name", nil, 1, "name is required"},
		{"null groups", "security-group-ids", nil, 2, "security-group-ids is required"},
		{"null subnets", "subnet-ids", nil, 3, "subnet-ids is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			libs := libs
			if tc.value == nil {
				libs = vpcLinkLibraries(t)
				libs["api"].Schema.Resources["vpc-link"].EvaluatedInputs = nil
			}
			exec := vpcLinkExecutor(t, "resolved", api, libs, nil, vpcLinkInputs())
			vpcLinkApply(t, exec, runtime.DecisionCreate)
			api.takeCalls()
			saved := vpcLinkSaved(t, exec)
			require.Equal(t, runtime.DecisionNoOp, vpcLinkStep(t, saved).Decision)
			invalid := vpcLinkInputs()
			invalid[tc.field] = tc.value
			bad := vpcLinkExecutor(t, "resolved", api, libs, exec.Store, invalid)
			check := func(err error) {
				t.Helper()
				require.ErrorContains(t, err, "resource.subject:")
				require.ErrorContains(t, err, "schema: constraints[")
				require.ErrorContains(t, err, fmt.Sprintf("constraints[%d] (predicate)", tc.rule))
				require.ErrorContains(t, err, tc.message)
				require.Empty(t, vpcLinkMutations(api.takeCalls()))
			}
			_, err := bad.Plan(t.Context())
			check(err)
			_, err = bad.ApplyPlan(t.Context(), saved)
			check(err)
			deferred := vpcLinkExecutor(t, "deferred", api, libs, exec.Store, invalid)
			if tc.field == "security-group-ids" {
				invalid["subnet-ids"] = []any{"replacement"}
			} else {
				invalid["security-group-ids"] = []any{"replacement"}
			}
			pending := vpcLinkSaved(t, deferred)
			require.NotEmpty(t, vpcLinkStep(t, pending).UnresolvedInputs)
			_, err = deferred.ApplyPlan(t.Context(), pending)
			check(err)
			snapshot, err := exec.Store.Current()
			require.NoError(t, err)
			snapshot.Find("resource.subject").Inputs[tc.field] = tc.value
			rev, err := exec.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, exec.Store.SetCurrent(rev))
			_, err = bad.Plan(t.Context())
			check(err)
		})
	}
}

func TestVpcLinkNativeStructuralNulls(t *testing.T) {
	api := newVpcLinkAPI(t)
	libs := vpcLinkLibraries(t)
	for _, field := range []string{"name", "security-group-ids", "subnet-ids"} {
		t.Run(field, func(t *testing.T) {
			exec := vpcLinkExecutor(t, "resolved", api, libs, nil, vpcLinkInputs())
			vpcLinkApply(t, exec, runtime.DecisionCreate)
			api.takeCalls()
			saved := vpcLinkSaved(t, exec)
			inputs := vpcLinkInputs()
			inputs[field] = nil
			bad := vpcLinkExecutor(t, "resolved", api, libs, exec.Store, inputs)
			_, err := bad.Plan(t.Context())
			require.ErrorContains(t, err, fmt.Sprintf(`field %q: required but is null`, field))
			_, err = bad.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, fmt.Sprintf(`field %q: required but is null`, field))
			require.Empty(t, vpcLinkMutations(api.takeCalls()))
		})
	}
}

func TestVpcLinkUpdateFallbackAndErrors(t *testing.T) {
	for _, mode := range []string{"fallback", "tag read", "remove", "put", "rename", "final read"} {
		t.Run(mode, func(t *testing.T) {
			api := newVpcLinkAPI(t)
			api.entries["saved"] = map[string]any{
				"name": "external", "vpcLinkId": "saved", "vpcLinkStatus": "AVAILABLE",
				"securityGroupIds": []any{"sg"}, "subnetIds": []any{"subnet"},
				"tags": map[string]any{"remove": "old", "aws:system": "keep"},
			}
			arn := "arn:aws:apigateway:us-east-1::/vpclinks/saved"
			path := "/v2/tags/" + arn
			switch mode {
			case "tag read":
				api.failMethod, api.failPath = "GET", "/v2/tags/"
			case "remove":
				api.failMethod, api.failPath = "DELETE", "/v2/tags/"
			case "put":
				api.failMethod, api.failPath = "POST", "/v2/tags/"
			case "rename":
				api.failMethod, api.failPath = "PATCH", "/v2/vpclinks/"
			case "final read":
				api.failRead = 1
			}
			tags := map[string]string{"empty": ""}
			r := svc.VpcLinkResource{Name: "desired", Tags: &tags}
			prior := runtime.Prior[svc.VpcLinkResource, *svc.VpcLinkResourceOutput,
				*awscfg.Configuration]{Outputs: &svc.VpcLinkResourceOutput{
				VpcLinkId: "saved", Name: "external", Arn: arn,
				Tags: map[string]string{"remove": "old"},
			}}
			out, err := r.Update(t.Context(), &awscfg.Configuration{Region: aws.String("us-east-1"),
				EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(1)}, prior)
			if mode == "fallback" {
				require.NoError(t, err)
				require.Equal(t, "saved", out.VpcLinkId)
				require.Equal(t, "desired", out.Name)
				require.Equal(t, map[string]string{"empty": ""}, out.Tags)
			} else {
				require.Error(t, err)
			}
			want := []vpcLinkCall{
				{"GET", path, map[string]any{}, ""},
				{"DELETE", path, map[string]any{}, "tagKeys=remove"},
				{"POST", path, map[string]any{"tags": map[string]any{"empty": ""}}, ""},
				{"PATCH", "/v2/vpclinks/saved", map[string]any{"name": "desired"}, ""},
				{"GET", "/v2/vpclinks/saved", map[string]any{}, ""},
			}
			switch mode {
			case "tag read":
				want = want[:1]
			case "remove":
				want = want[:2]
			case "put":
				want = want[:3]
			case "rename":
				want = want[:4]
			}
			require.Equal(t, want, api.takeCalls())
		})
	}
}

func TestVpcLinkNativeValidDeferredAndEmptyNetworks(t *testing.T) {
	api := newVpcLinkAPI(t)
	libs := vpcLinkLibraries(t)
	inputs := map[string]any{"name": strings.Repeat("é", 64),
		"security-group-ids": []any{}, "subnet-ids": []any{}, "tags": nil}
	exec := vpcLinkExecutor(t, "deferred", api, libs, nil, inputs)
	vpcLinkApply(t, exec, runtime.DecisionCreate)
	require.Equal(t, []vpcLinkCall{{"POST", "/v2/vpclinks", map[string]any{
		"name": strings.Repeat("é", 64), "securityGroupIds": []any{}, "subnetIds": []any{}}, ""}},
		vpcLinkMutations(api.takeCalls()))
	vpcLinkApply(t, exec, runtime.DecisionNoOp)
	require.Empty(t, vpcLinkMutations(api.takeCalls()))
}

func TestVpcLinkNativeCreateFailureOwnership(t *testing.T) {
	libs := vpcLinkLibraries(t)
	for _, mode := range []string{"wait", "read", "cancel", "no id", "create"} {
		for _, cleanupFails := range []bool{false, true} {
			t.Run(fmt.Sprint(mode, cleanupFails), func(t *testing.T) {
				api := newVpcLinkAPI(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				api.failRead = 1
				switch mode {
				case "read":
					api.failRead = 2
				case "cancel":
					api.cancel = cancel
				case "no id":
					api.missingID = true
				case "create":
					api.failMethod, api.failPath = "POST", "/v2/vpclinks"
				}
				if cleanupFails && mode != "create" {
					api.failMethod, api.failPath = "DELETE", "/v2/vpclinks"
				}
				exec := vpcLinkExecutor(t, "resolved", api, libs, nil, vpcLinkInputs())
				plan := vpcLinkSaved(t, exec)
				_, err := exec.ApplyPlan(ctx, plan)
				require.Error(t, err)
				if mode == "cancel" {
					require.ErrorIs(t, err, context.Canceled)
				}
				if cleanupFails && mode != "no id" && mode != "create" {
					require.ErrorContains(t, err, "clean up VPC link")
					require.Contains(t, api.entries, "id-1")
				} else {
					require.Empty(t, api.entries)
				}
				calls := vpcLinkMutations(api.takeCalls())
				want := []vpcLinkCall{{"POST", "/v2/vpclinks", map[string]any{
					"name": "link", "securityGroupIds": []any{"a", "b"},
					"subnetIds": []any{"s1", "s2"},
					"tags":      map[string]any{"pass": "initial", "remove": "old"}}, ""}}
				if mode != "no id" && mode != "create" {
					want = append(want, vpcLinkCall{"DELETE", "/v2/vpclinks/id-1", map[string]any{}, ""})
				}
				require.Equal(t, want, calls)
				snapshot, err := exec.Store.Current()
				require.ErrorIs(t, err, sdkstate.ErrNoCurrent)
				require.Nil(t, snapshot)
			})
		}
	}
}
