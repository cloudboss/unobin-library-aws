package ses

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ses"
)

type sendCall struct {
	region string
	form   url.Values
}

type sendAPI struct {
	sync.Mutex
	url   string
	calls []sendCall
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
