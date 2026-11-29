package apigatewayv2

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/apigatewayv2"
)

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
	reads                int
	failRead             int
	failMethod, failPath string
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
		case "GET":
			api.reads++
			if api.failRead == api.reads {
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
