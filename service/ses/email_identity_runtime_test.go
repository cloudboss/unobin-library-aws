package ses

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ses"
)

type emailCall struct {
	operation string
	email     string
	region    string
}

type emailAPI struct {
	sync.Mutex
	url        string
	calls      []emailCall
	identities map[string]bool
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
		require.Contains(t, r.Header.Get("Authorization"), "/ses/aws4_request")
		api.calls = append(api.calls, emailCall{op, email, region})
		w.Header().Set("Content-Type", "text/xml")
		key := region + ":" + email
		switch op {
		case "DeleteIdentity":
			delete(api.identities, key)
			_, _ = io.WriteString(w,
				`<DeleteIdentityResponse><DeleteIdentityResult/></DeleteIdentityResponse>`)
		case "GetIdentityVerificationAttributes":
			entry := ""
			if api.identities[key] {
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
