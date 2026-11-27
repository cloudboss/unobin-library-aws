package ses

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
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

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ses"
)

type emailSeed struct {
	Echo any `ub:"echo"`
}

func (r *emailSeed) Run(context.Context, *awscfg.Configuration) (map[string]any, error) {
	return map[string]any{"value": r.Echo}, nil
}

type emailCall struct {
	operation string
	email     string
	region    string
}

type emailAPI struct {
	sync.Mutex
	url          string
	calls        []emailCall
	identities   map[string]bool
	failRead     bool
	failDelete   bool
	failVerify   bool
	failIdentity bool
	absentRead   bool
	cancelRead   context.CancelFunc
}

func emailEndpoint(t *testing.T) *emailAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "ses-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ses-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	api := &emailAPI{identities: map[string]bool{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/", r.URL.RequestURI())
		require.NoError(t, r.ParseForm())
		require.Contains(t, r.Header.Get("Authorization"), "Credential=ses-access/")
		region := strings.Split(r.Header.Get("Authorization"), "/")[2]
		op := r.Form.Get("Action")
		email := ""
		want := url.Values{"Action": {op}, "Version": {"2010-12-01"}}
		switch op {
		case "GetCallerIdentity":
			want.Set("Version", "2011-06-15")
			require.Contains(t, r.Header.Get("Authorization"), "/sts/aws4_request")
		case "VerifyEmailIdentity":
			email = r.Form.Get("EmailAddress")
			want.Set("EmailAddress", email)
		case "GetIdentityVerificationAttributes":
			email = r.Form.Get("Identities.member.1")
			want.Set("Identities.member.1", email)
		case "DeleteIdentity":
			email = r.Form.Get("Identity")
			want.Set("Identity", email)
		default:
			t.Errorf("unexpected operation %q", op)
		}
		require.Equal(t, want, r.Form)
		if op != "GetCallerIdentity" {
			require.Contains(t, r.Header.Get("Authorization"), "/ses/aws4_request")
		}
		api.calls = append(api.calls, emailCall{op, email, region})
		w.Header().Set("Content-Type", "text/xml")
		if (op == "GetIdentityVerificationAttributes" && api.failRead) ||
			(op == "DeleteIdentity" && api.failDelete) ||
			(op == "VerifyEmailIdentity" && api.failVerify) ||
			(op == "GetCallerIdentity" && api.failIdentity) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `<ErrorResponse><Error><Code>AccessDenied</Code>`+
				`<Message>%s failed</Message></Error></ErrorResponse>`, op)
			return
		}
		key := region + ":" + email
		switch op {
		case "GetCallerIdentity":
			_, _ = io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult>`+
				`<Account>123456789012</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
		case "VerifyEmailIdentity":
			api.identities[key] = true
			_, _ = io.WriteString(w,
				`<VerifyEmailIdentityResponse><VerifyEmailIdentityResult/></VerifyEmailIdentityResponse>`)
		case "DeleteIdentity":
			delete(api.identities, key)
			_, _ = io.WriteString(w,
				`<DeleteIdentityResponse><DeleteIdentityResult/></DeleteIdentityResponse>`)
		case "GetIdentityVerificationAttributes":
			if api.cancelRead != nil {
				api.cancelRead()
				<-r.Context().Done()
				return
			}
			entry := ""
			if api.identities[key] && !api.absentRead {
				entry = "<entry><key>" + email + "</key><value>" +
					"<VerificationStatus>Pending</VerificationStatus></value></entry>"
			}
			_, _ = fmt.Fprintf(w, `<GetIdentityVerificationAttributesResponse>`+
				`<GetIdentityVerificationAttributesResult><VerificationAttributes>%s`+
				`</VerificationAttributes></GetIdentityVerificationAttributesResult>`+
				`</GetIdentityVerificationAttributesResponse>`, entry)
		}
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (api *emailAPI) takeCalls() []emailCall {
	api.Lock()
	defer api.Unlock()
	calls := api.calls
	api.calls = nil
	return calls
}

func (api *emailAPI) mutations() []emailCall {
	var result []emailCall
	for _, call := range api.takeCalls() {
		if call.operation == "VerifyEmailIdentity" || call.operation == "DeleteIdentity" {
			result = append(result, call)
		}
	}
	return result
}

func emailExecutor(t *testing.T, fixture string, api *emailAPI) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(), "github.com/cloudboss/unobin-library-aws//service/ses")
	lib.Schema = readLibrarySchema(t)
	lib.Schema.Resources["email-identity"].EvaluatedInputs =
		maps.Clone(lib.Schema.Resources["email-identity"].Inputs)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.email-identity": lib.Schema.Resources["email-identity"].Constraints,
	}
	libs := map[string]*runtime.Library{"ses": lib, "test": {
		Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[emailSeed, map[string]any, *awscfg.Configuration](),
		},
	}}
	path := filepath.Join("testdata", "ub", "runtime", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	store, err := local.NewStore(t.TempDir(), "ses", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body,
		Libraries: libs, Store: store, Inputs: map[string]any{"endpoint": api.url,
			"region": "us-east-1", "email": "a@example.test.", "trigger": "initial"}}
}

func savedEmailPlan(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	data, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(data, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}

func emailStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.identity" {
			return step
		}
	}
	t.Fatal("identity step missing")
	return runtime.PlanStep{}
}

func requireEmailRule(t *testing.T, err error) {
	t.Helper()
	require.ErrorContains(t, err, `resource.identity: field "email": required but is null`)
}

func TestEmailNativeLifecycle(t *testing.T) {
	api := emailEndpoint(t)
	executor := emailExecutor(t, "evaluated", api)
	created := savedEmailPlan(t, executor)
	require.Equal(t, runtime.DecisionCreate, emailStep(t, created).Decision)
	applied, err := executor.ApplyPlan(t.Context(), created)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"email": "a@example.test",
		"arn": "arn:aws:ses:us-east-1:123456789012:identity/a@example.test"}, applied.Outputs)
	require.Equal(t, []emailCall{{"GetCallerIdentity", "", "us-east-1"},
		{"VerifyEmailIdentity", "a@example.test", "us-east-1"},
		{"GetIdentityVerificationAttributes", "a@example.test", "us-east-1"}}, api.takeCalls())
	executor.Inputs["email"] = "a@example.test"
	unchanged := savedEmailPlan(t, executor)
	require.Equal(t, runtime.DecisionNoOp, emailStep(t, unchanged).Decision)
	_, err = executor.ApplyPlan(t.Context(), unchanged)
	require.NoError(t, err)
	require.Empty(t, api.mutations())
	executor.Inputs["email"] = "b@example.test."
	executor.Inputs["region"] = "us-gov-west-1"
	replaced := savedEmailPlan(t, executor)
	require.Equal(t, runtime.DecisionReplace, emailStep(t, replaced).Decision)
	require.Equal(t, []emailCall{
		{"GetIdentityVerificationAttributes", "a@example.test", "us-east-1"},
	}, api.takeCalls())
	applied, err = executor.ApplyPlan(t.Context(), replaced)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"email": "b@example.test",
		"arn": "arn:aws-us-gov:ses:us-gov-west-1:123456789012:identity/b@example.test"},
		applied.Outputs)
	require.Equal(t, []emailCall{
		{"GetIdentityVerificationAttributes", "a@example.test", "us-east-1"},
		{"DeleteIdentity", "a@example.test", "us-east-1"},
		{"GetCallerIdentity", "", "us-gov-west-1"},
		{"VerifyEmailIdentity", "b@example.test", "us-gov-west-1"},
		{"GetIdentityVerificationAttributes", "b@example.test", "us-gov-west-1"}}, api.takeCalls())
	delete(api.identities, "us-gov-west-1:b@example.test")
	recreate := savedEmailPlan(t, executor)
	require.Equal(t, runtime.DecisionCreate, emailStep(t, recreate).Decision)
	_, err = executor.ApplyPlan(t.Context(), recreate)
	require.NoError(t, err)
	require.Equal(t, []emailCall{{"VerifyEmailIdentity", "b@example.test", "us-gov-west-1"}},
		api.mutations())
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
	require.NoError(t, err)
	require.Equal(t, []emailCall{{"DeleteIdentity", "b@example.test", "us-gov-west-1"}},
		api.mutations())
}

func TestEmailNativeNullSavedNoOpAndHistoricalDestroy(t *testing.T) {
	api := emailEndpoint(t)
	executor := emailExecutor(t, "evaluated", api)
	_, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
	require.NoError(t, err)
	saved := savedEmailPlan(t, executor)
	require.Equal(t, runtime.DecisionNoOp, emailStep(t, saved).Decision)
	api.takeCalls()
	executor.Inputs["email"] = nil
	_, err = executor.Plan(t.Context())
	requireEmailRule(t, err)
	require.Empty(t, api.takeCalls())
	_, err = executor.ApplyPlan(t.Context(), saved)
	requireEmailRule(t, err)
	require.Empty(t, api.takeCalls())
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.identity").Inputs["email"] = nil
	revision, err := executor.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, executor.Store.SetCurrent(revision))
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
	require.NoError(t, err)
	require.Equal(t, []emailCall{{"DeleteIdentity", "a@example.test", "us-east-1"}},
		api.mutations())
}

func TestEmailNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "email", "region"} {
		t.Run(stage, func(t *testing.T) {
			api := emailEndpoint(t)
			executor := emailExecutor(t, "deferred", api)
			if stage != "create" {
				_, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
				require.NoError(t, err)
			}
			for _, value := range []any{nil, "", "b@example.test."} {
				executor.Inputs["trigger"] = fmt.Sprintf("%v", value)
				executor.Inputs["email"] = value
				if stage == "region" {
					executor.Inputs["region"] = "cn-north-1"
				}
				if stage == "unchanged" && value != nil {
					executor.Inputs["email"] = "a@example.test"
				}
				saved := savedEmailPlan(t, executor)
				require.Equal(t, map[string][]string{"email": {"action.seed.value"}},
					emailStep(t, saved).UnresolvedInputs)
				api.takeCalls()
				inputs := executor.Inputs
				executor.Inputs = nil
				applied, err := executor.ApplyPlan(t.Context(), saved)
				executor.Inputs = inputs
				if value == nil {
					requireEmailRule(t, err)
					require.Empty(t, api.mutations())
					continue
				}
				require.NoError(t, err)
				region := executor.Inputs["region"].(string)
				email := strings.TrimSuffix(executor.Inputs["email"].(string), ".")
				var want []emailCall
				prior := emailStep(t, saved).PriorOutputs
				changed := true
				if prior != nil {
					oldEmail := prior["email"].(string)
					oldRegion := strings.Split(prior["arn"].(string), ":")[3]
					changed = oldEmail != email || oldRegion != region
					if changed {
						want = append(want, emailCall{"DeleteIdentity", oldEmail, oldRegion})
					}
				}
				if changed {
					want = append(want, emailCall{"VerifyEmailIdentity", email, region})
				}
				require.Equal(t, want, api.mutations())
				partition := "aws"
				if region == "cn-north-1" {
					partition = "aws-cn"
				}
				require.Equal(t, map[string]any{"email": email, "arn": fmt.Sprintf(
					"arn:%s:ses:%s:123456789012:identity/%s", partition, region, email)},
					applied.Outputs)
			}
		})
	}
}

func TestEmailNativeFailedCreatePersistence(t *testing.T) {
	for _, mode := range []string{"read", "read-cleanup", "verify", "identity", "absent", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			api := emailEndpoint(t)
			api.failRead = strings.HasPrefix(mode, "read")
			api.failDelete = mode == "read-cleanup"
			api.failVerify = mode == "verify"
			api.failIdentity = mode == "identity"
			api.absentRead = mode == "absent"
			executor := emailExecutor(t, "evaluated", api)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "cancel" {
				api.cancelRead = cancel
			}
			_, err := executor.ApplyPlan(ctx, savedEmailPlan(t, executor))
			require.Error(t, err)
			if mode == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			}
			if mode == "read-cleanup" {
				require.ErrorContains(t, err, "GetIdentityVerificationAttributes failed")
				require.ErrorContains(t, err, "DeleteIdentity failed")
			}
			var want []emailCall
			if mode != "identity" {
				want = append(want, emailCall{"VerifyEmailIdentity", "a@example.test", "us-east-1"})
			}
			if strings.HasPrefix(mode, "read") || mode == "absent" || mode == "cancel" {
				want = append(want, emailCall{"DeleteIdentity", "a@example.test", "us-east-1"})
			}
			require.Equal(t, want, api.mutations())
			snapshot, err := executor.Store.Current()
			if err == nil {
				require.Nil(t, snapshot.Find("resource.identity"))
			} else {
				require.ErrorContains(t, err, "no current snapshot")
			}
		})
	}
}

func TestEmailExtractedRequiredRule(t *testing.T) {
	for _, fixture := range []string{"evaluated", "deferred"} {
		t.Run(fixture, func(t *testing.T) {
			api := emailEndpoint(t)
			executor := emailExecutor(t, fixture, api)
			// Execute the extracted predicate independently of structural null checking.
			executor.Libraries["ses"].Schema.Resources["email-identity"].EvaluatedInputs = nil
			_, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
			require.NoError(t, err)
			saved := savedEmailPlan(t, executor)
			executor.Inputs["email"] = nil
			executor.Inputs["trigger"] = "invalid"
			api.takeCalls()
			if fixture == "evaluated" {
				_, err = executor.Plan(t.Context())
			} else {
				executor.Inputs["region"] = "us-gov-west-1"
				saved = savedEmailPlan(t, executor)
			}
			if fixture == "evaluated" {
				require.ErrorContains(t, err, "resource.identity: schema: constraints[0] (predicate)")
				require.ErrorContains(t, err, "email is required")
			}
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, "resource.identity: schema: constraints[0] (predicate)")
			require.ErrorContains(t, err, "email is required")
			require.Empty(t, api.mutations())
		})
	}
}

func TestEmailNativeRegionAndEndpointReplacement(t *testing.T) {
	oldAPI := emailEndpoint(t)
	executor := emailExecutor(t, "evaluated", oldAPI)
	_, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
	require.NoError(t, err)
	oldAPI.takeCalls()
	newAPI := emailEndpoint(t)
	executor.Inputs["endpoint"] = newAPI.url
	executor.Inputs["region"] = "cn-north-1"
	plan := savedEmailPlan(t, executor)
	require.Equal(t, runtime.DecisionReplace, emailStep(t, plan).Decision)
	_, err = executor.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.Equal(t, []emailCall{
		{"GetIdentityVerificationAttributes", "a@example.test", "us-east-1"},
		{"GetIdentityVerificationAttributes", "a@example.test", "us-east-1"},
		{"DeleteIdentity", "a@example.test", "us-east-1"},
	}, oldAPI.takeCalls())
	require.Equal(t, []emailCall{{"GetCallerIdentity", "", "cn-north-1"},
		{"VerifyEmailIdentity", "a@example.test", "cn-north-1"},
		{"GetIdentityVerificationAttributes", "a@example.test", "cn-north-1"}}, newAPI.takeCalls())
}

func TestEmailSavedARNOverridesConfigurationRegion(t *testing.T) {
	api := emailEndpoint(t)
	api.identities["us-gov-west-1:a@example.test."] = true
	r := &svc.EmailIdentityResource{Email: "desired@example.test"}
	prior := runtime.Prior[
		svc.EmailIdentityResource, *svc.EmailIdentityResourceOutput, *awscfg.Configuration,
	]{Outputs: &svc.EmailIdentityResourceOutput{Email: "a@example.test.",
		Arn: "arn:aws-us-gov:ses:us-gov-west-1:123456789012:identity/a@example.test."},
		Configuration: &awscfg.Configuration{EndpointURL: &api.url}}
	_, err := r.Read(t.Context(), &awscfg.Configuration{}, prior)
	require.NoError(t, err)
	require.NoError(t, r.Delete(t.Context(), nil, prior))
	require.Equal(t, []emailCall{
		{"GetIdentityVerificationAttributes", "a@example.test.", "us-gov-west-1"},
		{"DeleteIdentity", "a@example.test.", "us-gov-west-1"},
	}, api.takeCalls())
}
