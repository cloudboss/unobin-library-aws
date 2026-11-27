package ses

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

func TestSendEmailManagedPrerequisiteCleanup(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%t", fail), func(t *testing.T) {
			environment := sendEndpoint(t)
			identities := map[string]bool{}
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,
				r *http.Request,
			) {
				require.NoError(t, r.ParseForm())
				op := r.Form.Get("Action")
				calls = append(calls, op)
				w.Header().Set("Content-Type", "text/xml")
				switch op {
				case "GetCallerIdentity":
					_, _ = io.WriteString(w, "<GetCallerIdentityResponse><GetCallerIdentityResult>"+
						"<Account>123456789012</Account></GetCallerIdentityResult>"+
						"</GetCallerIdentityResponse>")
				case "VerifyEmailIdentity":
					identities[r.Form.Get("EmailAddress")] = true
					_, _ = io.WriteString(w, "<VerifyEmailIdentityResponse>"+
						"<VerifyEmailIdentityResult/></VerifyEmailIdentityResponse>")
				case "GetIdentityVerificationAttributes":
					identity := r.Form.Get("Identities.member.1")
					value := ""
					if identities[identity] {
						value = "<entry><key>" + identity + "</key><value>" +
							"<VerificationStatus>Pending</VerificationStatus></value></entry>"
					}
					_, _ = fmt.Fprintf(w, "<GetIdentityVerificationAttributesResponse>"+
						"<GetIdentityVerificationAttributesResult><VerificationAttributes>%s"+
						"</VerificationAttributes></GetIdentityVerificationAttributesResult>"+
						"</GetIdentityVerificationAttributesResponse>", value)
				case "SendEmail":
					require.Equal(t, map[string]bool{
						"unobin-ses-sender@sender.invalid":       true,
						"unobin-ses-recipient@recipient.invalid": true,
					}, identities)
					require.Equal(t, "unobin-ses-sender@sender.invalid", r.Form.Get("Source"))
					require.Equal(t, "unobin-ses-recipient@recipient.invalid",
						r.Form.Get("Destination.ToAddresses.member.1"))
					if fail {
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, "<ErrorResponse><Error><Code>MessageRejected</Code>"+
							"<Message>managed send failed</Message></Error></ErrorResponse>")
					} else {
						_, _ = io.WriteString(w, "<SendEmailResponse><SendEmailResult>"+
							"<MessageId>accepted</MessageId></SendEmailResult></SendEmailResponse>")
					}
				case "DeleteIdentity":
					delete(identities, r.Form.Get("Identity"))
					_, _ = io.WriteString(w, "<DeleteIdentityResponse>"+
						"<DeleteIdentityResult/></DeleteIdentityResponse>")
				default:
					t.Errorf("unexpected operation %q", op)
				}
			}))
			defer server.Close()
			executor := sendExecutor(t, "evaluated", environment)
			executor.Parallelism = 1
			lib := executor.Libraries["ses"]
			lib.Schema.Resources["email-identity"].EvaluatedInputs =
				maps.Clone(lib.Schema.Resources["email-identity"].Inputs)
			lib.Constraints["resource.email-identity"] =
				lib.Schema.Resources["email-identity"].Constraints
			path := "../../tests/integration/scenarios/ses-send-email/factory.ub"
			source, err := os.ReadFile(path)
			require.NoError(t, err)
			file, _, err := compile.ParseFactorySyntaxSource(path, source)
			require.NoError(t, err)
			body := file.Factory.Body
			executor.DAG = runtime.BuildSyntaxDAG(body, executor.Libraries)
			executor.SyntaxSource = &body
			executor.Inputs = map[string]any{"batch": "applied", "aws-config": map[string]any{
				"endpoint-url": server.URL, "region": "us-east-1", "max-attempts": int64(1),
			}}
			out, err := executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
			if fail {
				require.ErrorContains(t, err, "managed send failed")
			} else {
				require.NoError(t, err)
				require.Equal(t, map[string]any{"message-id": "accepted"}, out.Outputs)
			}
			require.Equal(t, map[string]bool{
				"unobin-ses-sender@sender.invalid":       true,
				"unobin-ses-recipient@recipient.invalid": true,
			}, identities)
			snapshot, err := executor.Store.Current()
			require.NoError(t, err)
			require.NotNil(t, snapshot.Find("resource.sender"))
			require.NotNil(t, snapshot.Find("resource.recipient"))
			if fail {
				require.Nil(t, snapshot.Find(sendAddress))
			}
			require.Equal(t, []string{"SendEmail"}, slices.DeleteFunc(
				slices.Clone(calls), func(op string) bool { return op != "SendEmail" }))
			calls = nil
			executor.Destroy = true
			_, err = executor.ApplyPlan(t.Context(), savedEmailPlan(t, executor))
			require.NoError(t, err)
			require.Empty(t, identities)
			var mutations []string
			for _, op := range calls {
				if op == "DeleteIdentity" || strings.HasPrefix(op, "Send") {
					mutations = append(mutations, op)
				}
			}
			require.Equal(t, []string{"DeleteIdentity", "DeleteIdentity"}, mutations)
			snapshot, err = executor.Store.Current()
			require.NoError(t, err)
			require.Nil(t, snapshot.Find("resource.sender"))
			require.Nil(t, snapshot.Find("resource.recipient"))
			require.Nil(t, snapshot.Find(sendAddress))
		})
	}
}
