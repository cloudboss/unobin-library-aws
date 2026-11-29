package eventbridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/eventbridge"
)

const policyDocument = `{"Statement":[{"Action":["events:PutEvents","events:DescribeEventBus"],` +
	`"Effect":"Allow","Resource":"*"}]}`

type busPolicyRequest struct {
	Operation string
	Body      map[string]any
}

type busPolicyAPI struct {
	mu       sync.Mutex
	calls    []busPolicyRequest
	policies map[string]string
	regions  []string
}

func busPolicyEndpoint(t *testing.T) (string, *busPolicyAPI) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	api := &busPolicyAPI{policies: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AWSEvents.")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.calls = append(api.calls, busPolicyRequest{operation, body})
		credential := strings.Split(r.Header.Get("Authorization"), "/")
		if len(credential) > 2 {
			api.regions = append(api.regions, credential[2])
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		bus, _ := body["EventBusName"].(string)
		switch operation {
		case "PutPermission":
			api.policies[bus] = body["Policy"].(string)
			_, _ = w.Write([]byte(`{}`))
		case "DescribeEventBus":
			bus = body["Name"].(string)
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"Name": bus, "Policy": api.policies[bus],
				"Arn": "arn:aws:events:us-east-1:123456789012:event-bus/" + bus}))
		case "RemovePermission":
			delete(api.policies, bus)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, api
}

func (api *busPolicyAPI) takeCalls() []busPolicyRequest {
	api.mu.Lock()
	defer api.mu.Unlock()
	calls := api.calls
	api.calls = nil
	return calls
}

func policyPut(bus, policy string) busPolicyRequest {
	return busPolicyRequest{"PutPermission", map[string]any{"EventBusName": bus, "Policy": policy}}
}

func policyRemove(bus string) busPolicyRequest {
	return busPolicyRequest{"RemovePermission", map[string]any{
		"EventBusName": bus, "RemoveAllPermissions": true}}
}

func TestEventBusPolicyPersistedIdentity(t *testing.T) {
	endpoint, api := busPolicyEndpoint(t)
	api.mu.Lock()
	api.policies["prior-bus"] = policyDocument
	api.mu.Unlock()
	region := "us-east-1"
	cfg := &awscfg.Configuration{Region: &region, EndpointURL: &endpoint}
	r := &svc.EventBusPolicyResource{EventBusName: "desired-bus", Policy: `{}`}
	prior := runtime.Prior[svc.EventBusPolicyResource, *svc.EventBusPolicyResourceOutput,
		*awscfg.Configuration]{Outputs: &svc.EventBusPolicyResourceOutput{Name: "prior-bus"}}
	out, err := r.Read(t.Context(), cfg, prior)
	require.NoError(t, err)
	assert.Equal(t, &svc.EventBusPolicyResourceOutput{Name: "prior-bus", Policy: policyDocument}, out)
	out, err = r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	assert.Equal(t, &svc.EventBusPolicyResourceOutput{Name: "prior-bus", Policy: `{}`}, out)
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	assert.Equal(t, []busPolicyRequest{
		{"DescribeEventBus", map[string]any{"Name": "prior-bus"}},
		policyPut("prior-bus", `{}`),
		{"DescribeEventBus", map[string]any{"Name": "prior-bus"}},
		{"DescribeEventBus", map[string]any{"Name": "prior-bus"}},
		policyRemove("prior-bus"),
	}, api.takeCalls())
}

func TestEventBusPolicyExistingConfiguration(t *testing.T) {
	for _, saved := range []string{"explicit region", "SDK region", "absent"} {
		t.Run(saved, func(t *testing.T) {
			oldEndpoint, oldAPI := busPolicyEndpoint(t)
			newEndpoint, newAPI := busPolicyEndpoint(t)
			t.Setenv("AWS_REGION", "us-east-2")
			region, newRegion := "us-east-1", "us-west-2"
			prior := runtime.Prior[svc.EventBusPolicyResource, *svc.EventBusPolicyResourceOutput,
				*awscfg.Configuration]{Outputs: &svc.EventBusPolicyResourceOutput{Name: "persisted"}}
			cfg := &awscfg.Configuration{Region: &newRegion, EndpointURL: &newEndpoint}
			wantAPI, unusedAPI, signingRegion := oldAPI, newAPI, region
			if saved == "absent" {
				wantAPI, unusedAPI, signingRegion = newAPI, oldAPI, newRegion
			} else {
				prior.Configuration = &awscfg.Configuration{Region: &region, EndpointURL: &oldEndpoint}
				if saved == "SDK region" {
					prior.Configuration.Region = nil
					signingRegion = "us-east-2"
				}
			}
			wantAPI.policies["persisted"] = policyDocument
			r := &svc.EventBusPolicyResource{EventBusName: "desired", Policy: `{}`}
			_, err := r.Read(t.Context(), cfg, prior)
			require.NoError(t, err)
			_, err = r.Update(t.Context(), cfg, prior)
			require.NoError(t, err)
			require.NoError(t, r.Delete(t.Context(), cfg, prior))
			assert.Equal(t, []busPolicyRequest{
				{"DescribeEventBus", map[string]any{"Name": "persisted"}},
				policyPut("persisted", `{}`),
				{"DescribeEventBus", map[string]any{"Name": "persisted"}},
				{"DescribeEventBus", map[string]any{"Name": "persisted"}},
				policyRemove("persisted"),
			}, wantAPI.takeCalls())
			assert.Empty(t, unusedAPI.takeCalls())
			assert.Equal(t, []string{signingRegion, signingRegion, signingRegion,
				signingRegion, signingRegion}, wantAPI.regions)
		})
	}
}
