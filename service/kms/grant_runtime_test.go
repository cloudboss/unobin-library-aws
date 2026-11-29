package kms

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/kms"
)

type grantCall struct {
	Target string
	Body   map[string]any
}

type grantAPI struct {
	endpoint string
	mu       sync.Mutex
	calls    []grantCall
	grants   map[string]map[string]any
}

func newGrantAPI(t *testing.T) *grantAPI {
	t.Helper()
	temp := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(temp, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(temp, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "fake")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake")
	api := &grantAPI{grants: make(map[string]map[string]any)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		api.mu.Lock()
		defer api.mu.Unlock()
		target := r.Header.Get("X-Amz-Target")
		api.calls = append(api.calls, grantCall{target, body})
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if target == "TrentService.ListGrants" {
			grants := make([]map[string]any, 0, len(api.grants))
			for _, entry := range api.grants {
				grants = append(grants, entry)
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"Grants": grants}))
			return
		}
		t.Errorf("unexpected operation %s", target)
		w.WriteHeader(400)
		fmt.Fprint(w, `{"__type":"AccessDeniedException"}`)
	}))
	t.Cleanup(server.Close)
	api.endpoint = server.URL
	return api
}

func (api *grantAPI) takeCalls() []grantCall {
	api.mu.Lock()
	defer api.mu.Unlock()
	calls := api.calls
	api.calls = nil
	return calls
}

func TestGrantUpdateOnlyRefreshes(t *testing.T) {
	api := newGrantAPI(t)
	api.grants["grant-1"] = map[string]any{"GrantId": "grant-1", "Name": "observed",
		"GranteePrincipal": "lambda.amazonaws.com", "Operations": []any{"Sign"}}
	r := svc.GrantResource{KeyID: "new-desired-selector", GranteePrincipal: "ec2.amazonaws.com",
		Operations: []string{"Encrypt"}}
	prior := &svc.GrantResourceOutput{
		KeyID: "arn:aws:kms:us-east-1:123456789012:key/original", GrantID: "grant-1",
		GrantToken: aws.String("secret"), Operations: []string{"Encrypt"},
	}
	out, err := r.Update(t.Context(), &awscfg.Configuration{Region: aws.String("us-east-1"),
		EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(1)},
		runtime.Prior[svc.GrantResource, *svc.GrantResourceOutput, *awscfg.Configuration]{
			Outputs: prior})
	require.NoError(t, err)
	require.Equal(t, &svc.GrantResourceOutput{KeyID: prior.KeyID, GrantID: prior.GrantID,
		GrantToken: aws.String("secret"), Name: aws.String("observed"),
		GranteePrincipal: "lambda.amazonaws.com", Operations: []string{"Sign"}}, out)
	require.Equal(t, []grantCall{{"TrentService.ListGrants", map[string]any{
		"KeyId": prior.KeyID, "Limit": float64(100)}}}, api.takeCalls())
}
