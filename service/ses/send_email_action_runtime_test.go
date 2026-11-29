package ses

import (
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

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ses"
)

const sendAddress = "action.send-email"
const bodyRule = "constraints[2] (at-least-one-of [text-body, html-body])"

type sendCall struct {
	region string
	form   url.Values
}

type sendAPI struct {
	sync.Mutex
	url   string
	calls []sendCall
	fail  bool
}

func sendEndpoint(t *testing.T) *sendAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "ses-send-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ses-send-secret")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	api := &sendAPI{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		require.Equal(t, http.MethodPost, r.Method)
		require.NoError(t, r.ParseForm())
		require.Equal(t, "SendEmail", r.Form.Get("Action"))
		require.Contains(t, r.Header.Get("Authorization"), "Credential=ses-send-key/")
		require.Contains(t, r.Header.Get("Authorization"), "/ses/aws4_request")
		api.calls = append(api.calls, sendCall{
			strings.Split(r.Header.Get("Authorization"), "/")[2], r.Form})
		w.Header().Set("Content-Type", "text/xml")
		if api.fail {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<ErrorResponse><Error><Code>MessageRejected</Code>"+
				"<Message>remote rejection</Message></Error></ErrorResponse>")
			return
		}
		_, _ = fmt.Fprintf(w, "<SendEmailResponse><SendEmailResult>"+
			"<MessageId>message-%d</MessageId></SendEmailResult></SendEmailResponse>", len(api.calls))
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (api *sendAPI) snapshot() []sendCall {
	api.Lock()
	defer api.Unlock()
	return append([]sendCall(nil), api.calls...)
}

func sendInputs(api *sendAPI) map[string]any {
	return map[string]any{"endpoint": api.url, "source": "malformed sender", "subject": "",
		"text": "", "html": nil, "addresses": nil, "region": nil, "trigger": "fixed"}
}

func sendExecutor(t *testing.T, fixture string, api *sendAPI) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(), "github.com/cloudboss/unobin-library-aws//service/ses")
	lib.Schema = readLibrarySchema(t)
	lib.Schema.Actions["send-email"].EvaluatedInputs =
		maps.Clone(lib.Schema.Actions["send-email"].Inputs)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"action.send-email": lib.Schema.Actions["send-email"].Constraints,
	}
	libs := map[string]*runtime.Library{"ses": lib, "test": {
		Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[emailSeed, map[string]any, *awscfg.Configuration](),
		},
	}}
	path := filepath.Join("testdata", "ub", "send-email", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	store, err := local.NewStore(t.TempDir(), "ses-send-email", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body,
		Libraries: libs, Store: store, Inputs: sendInputs(api)}
}

func sendStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == sendAddress {
			return step
		}
	}
	t.Fatal("send-email step missing")
	return runtime.PlanStep{}
}

func TestSendEmailNativeTriggers(t *testing.T) {
	for _, fixture := range []string{"default", "evaluated"} {
		t.Run(fixture, func(t *testing.T) {
			api := sendEndpoint(t)
			executor := sendExecutor(t, fixture, api)
			apply := func(decision runtime.Decision, id string) {
				t.Helper()
				before := api.snapshot()
				plan := savedEmailPlan(t, executor)
				require.Equal(t, decision, sendStep(t, plan).Decision)
				require.Equal(t, before, api.snapshot())
				inputs := executor.Inputs
				executor.Inputs = nil
				out, err := executor.ApplyPlan(t.Context(), plan)
				executor.Inputs = inputs
				require.NoError(t, err)
				require.Equal(t, map[string]any{"message-id": id}, out.Outputs)
			}
			apply(runtime.DecisionRerun, "message-1")
			apply(runtime.DecisionSkip, "message-1")
			executor.Inputs["subject"] = "changed"
			if fixture == "default" {
				apply(runtime.DecisionRerun, "message-2")
			} else {
				apply(runtime.DecisionSkip, "message-1")
				executor.Inputs["trigger"] = "changed"
				apply(runtime.DecisionRerun, "message-2")
				executor.Inputs["trigger"] = "always"
				apply(runtime.DecisionRerun, "message-3")
				apply(runtime.DecisionRerun, "message-4")
			}
			var subjects []string
			for _, call := range api.snapshot() {
				subjects = append(subjects, call.form.Get("Message.Subject.Data"))
			}
			want := []string{"", "changed"}
			if fixture == "evaluated" {
				want = append(want, "changed", "changed")
			}
			require.Equal(t, want, subjects)
			snapshot, err := executor.Store.Current()
			require.NoError(t, err)
			snapshot.Find(sendAddress).Inputs["source"] = nil
			snapshot.Find(sendAddress).Inputs["text-body"] = nil
			revision, err := executor.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, executor.Store.SetCurrent(revision))
			before := api.snapshot()
			executor.Destroy = true
			_, err = executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
			require.NoError(t, err)
			require.Equal(t, before, api.snapshot())
			snapshot, err = executor.Store.Current()
			require.NoError(t, err)
			require.Nil(t, snapshot.Find(sendAddress))
		})
	}
}

func TestSendEmailNativeInvalidPaths(t *testing.T) {
	tests := []struct {
		name, field, diagnostic string
		value                   any
	}{
		{"source-null", "source", `field "source": required but is null`, nil},
		{"subject-null", "subject", `field "subject": required but is null`, nil},
		{"bodies-null", "text", bodyRule, nil},
		{"null-element", "addresses", `field "bcc-addresses[0]": required but is null`, []any{nil}},
		{"wrong-element", "addresses", `field "bcc-addresses[0]": expected string`, []any{int64(42)}},
	}
	for _, tt := range tests {
		for _, fixture := range []string{"evaluated", "deferred"} {
			t.Run(tt.name+"/"+fixture, func(t *testing.T) {
				api := sendEndpoint(t)
				executor := sendExecutor(t, fixture, api)
				// A saved Rerun must check changed desired inputs before sending.
				rerun := savedEmailPlan(t, executor)
				executor.Inputs[tt.field] = tt.value
				if fixture == "evaluated" {
					_, err := executor.Plan(t.Context())
					require.ErrorContains(t, err, sendAddress)
					require.ErrorContains(t, err, tt.diagnostic)
				} else {
					rerun = savedEmailPlan(t, executor)
					require.NotEmpty(t, sendStep(t, rerun).UnresolvedInputs)
				}
				_, err := executor.ApplyPlan(t.Context(), rerun)
				require.ErrorContains(t, err, sendAddress)
				require.ErrorContains(t, err, tt.diagnostic)
				require.Empty(t, api.snapshot())

				executor.Inputs = sendInputs(api)
				_, err = executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
				require.NoError(t, err)
				skip := savedEmailPlan(t, executor)
				require.Equal(t, runtime.DecisionSkip, sendStep(t, skip).Decision)
				before := api.snapshot()
				executor.Inputs[tt.field] = tt.value
				if fixture == "deferred" {
					skip = savedEmailPlan(t, executor)
					require.Equal(t, runtime.DecisionRerun, sendStep(t, skip).Decision)
				} else {
					_, err = executor.Plan(t.Context())
					require.ErrorContains(t, err, tt.diagnostic)
				}
				_, err = executor.ApplyPlan(t.Context(), skip)
				require.ErrorContains(t, err, tt.diagnostic)
				require.Equal(t, before, api.snapshot())
			})
		}
	}
}

func TestSendEmailExtractedRequiredRules(t *testing.T) {
	for _, fixture := range []string{"evaluated", "deferred"} {
		for _, field := range []string{"source", "subject"} {
			t.Run(fixture+"/"+field, func(t *testing.T) {
				api := sendEndpoint(t)
				executor := sendExecutor(t, fixture, api)
				// Prove the bound rule independently of structural null checks.
				executor.Libraries["ses"].Schema.Actions["send-email"].EvaluatedInputs = nil
				_, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
				require.NoError(t, err)
				saved := savedEmailPlan(t, executor)
				executor.Inputs[field] = nil
				if fixture == "deferred" {
					saved = savedEmailPlan(t, executor)
					require.Equal(t, runtime.DecisionRerun, sendStep(t, saved).Decision)
				} else {
					_, err = executor.Plan(t.Context())
					require.ErrorContains(t, err, field+" is required")
				}
				before := api.snapshot()
				_, err = executor.ApplyPlan(t.Context(), saved)
				require.ErrorContains(t, err, sendAddress+": schema: constraints[")
				require.ErrorContains(t, err, field+" is required")
				require.Equal(t, before, api.snapshot())
			})
		}
	}
}

func TestSendEmailConfigurationAndHTTP(t *testing.T) {
	for _, region := range []*string{nil, aws.String(""), aws.String("us-west-2"),
		aws.String("cn-north-1")} {
		api := sendEndpoint(t)
		cfg := &awscfg.Configuration{EndpointURL: &api.url, Region: aws.String("us-east-1"),
			MaxAttempts: aws.Int64(1)}
		r := &svc.SendEmailAction{Source: "malformed sender", Subject: " 雪\r\n&+= ",
			TextBody: aws.String(""), HtmlBody: aws.String("<p>雪 &\r\n</p>"),
			ToAddresses: &[]string{"b", "", "b", "a"}, CcAddresses: &[]string{},
			BccAddresses: &[]string{"c", "c"}, ReplyToAddresses: &[]string{"r", "r"},
			ReturnPath: aws.String(""), Region: region}
		out, err := r.Run(t.Context(), cfg)
		if aws.ToString(region) == "cn-north-1" {
			require.ErrorContains(t, err, "partition")
			require.Nil(t, out)
			require.Empty(t, api.snapshot())
			continue
		}
		require.NoError(t, err)
		selected := "us-east-1"
		if aws.ToString(region) != "" {
			selected = *region
		}
		want := url.Values{"Action": {"SendEmail"}, "Version": {"2010-12-01"},
			"Source": {"malformed sender"}, "Message.Subject.Data": {" 雪\r\n&+= "},
			"Message.Body.Text.Data": {""}, "Message.Body.Html.Data": {"<p>雪 &\r\n</p>"},
			"Destination.ToAddresses.member.1": {"b"}, "Destination.ToAddresses.member.2": {""},
			"Destination.ToAddresses.member.3": {"b"}, "Destination.ToAddresses.member.4": {"a"},
			"Destination.CcAddresses":           {""},
			"Destination.BccAddresses.member.1": {"c"}, "Destination.BccAddresses.member.2": {"c"},
			"ReplyToAddresses.member.1": {"r"}, "ReplyToAddresses.member.2": {"r"},
			"ReturnPath": {""}}
		require.Equal(t, []sendCall{{selected, want}}, api.snapshot())
		require.Equal(t, &svc.SendEmailActionOutput{MessageId: "message-1"}, out)
	}
}

func TestSendEmailRemoteFailureHasNoState(t *testing.T) {
	api := sendEndpoint(t)
	api.fail = true
	executor := sendExecutor(t, "evaluated", api)
	_, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
	require.ErrorContains(t, err, "remote rejection")
	require.ErrorContains(t, err, "malformed sender")
	require.Equal(t, []sendCall{{"us-east-1", url.Values{
		"Action": {"SendEmail"}, "Version": {"2010-12-01"}, "Source": {"malformed sender"},
		"Message.Subject.Data": {""}, "Message.Body.Text.Data": {""},
	}}}, api.snapshot())
	snapshot, err := executor.Store.Current()
	if err == nil {
		require.Nil(t, snapshot.Find(sendAddress))
	} else {
		require.ErrorContains(t, err, "no current snapshot")
	}
}

func TestSendEmailDeferredValidValues(t *testing.T) {
	for _, addresses := range []any{nil, []any{}, []any{"z", "", "z", "a"}} {
		api := sendEndpoint(t)
		executor := sendExecutor(t, "deferred", api)
		executor.Inputs["addresses"] = addresses
		plan := savedEmailPlan(t, executor)
		require.Empty(t, api.snapshot())
		require.NotEmpty(t, sendStep(t, plan).UnresolvedInputs)
		executor.Inputs = nil
		out, err := executor.ApplyPlan(t.Context(), plan)
		require.NoError(t, err)
		require.Equal(t, map[string]any{"message-id": "message-1"}, out.Outputs)
		call := api.snapshot()[0]
		if values, ok := addresses.([]any); ok && len(values) != 0 {
			for _, name := range []string{"Destination.ToAddresses", "Destination.CcAddresses",
				"Destination.BccAddresses", "ReplyToAddresses"} {
				for i, value := range values {
					require.Equal(t, value, call.form.Get(fmt.Sprintf("%s.member.%d", name, i+1)))
				}
			}
		}
	}
}
