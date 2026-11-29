package ecr

import (
	"encoding/json"
	"io"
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

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ecr"
)

type replicationCall struct {
	Operation string
	Body      map[string]any
	Region    string
}

type replicationAPI struct {
	sync.Mutex
	url           string
	calls         []replicationCall
	configuration map[string]any
	account       string
	failPut       bool
	identityError bool
}

func replicationEndpoint(t *testing.T) *replicationAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "replication-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "replication-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	api := &replicationAPI{account: "123456789012"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		require.Contains(t, r.Header.Get("Authorization"), "Credential=replication-access/")
		region := strings.Split(r.Header.Get("Authorization"), "/")[2]
		require.Equal(t, http.MethodPost, r.Method)
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"),
			"AmazonEC2ContainerRegistry_V20150921.")
		if operation == "" {
			require.Contains(t, r.Header.Get("Authorization"), "/sts/aws4_request")
			require.NoError(t, r.ParseForm())
			require.Equal(t, "GetCallerIdentity", r.Form.Get("Action"))
			api.calls = append(api.calls, replicationCall{"GetCallerIdentity", nil, region})
			w.Header().Set("Content-Type", "text/xml")
			if api.identityError {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `<ErrorResponse><Error><Code>AccessDenied</Code>`+
					`<Message>identity denied</Message></Error></ErrorResponse>`)
				return
			}
			_, _ = io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>`+
				api.account+`</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
			return
		}
		require.Contains(t, r.Header.Get("Authorization"), "/ecr/aws4_request")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.calls = append(api.calls, replicationCall{operation, body, region})
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch operation {
		case "PutReplicationConfiguration":
			if api.failPut {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"__type":"InvalidParameterException","message":"put failed"}`)
				return
			}
			api.configuration = body["replicationConfiguration"].(map[string]any)
			_, _ = io.WriteString(w, `{}`)
		case "DescribeRegistry":
			require.Equal(t, map[string]any{}, body)
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"registryId": api.account, "replicationConfiguration": api.configuration,
			}))
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (api *replicationAPI) takeCalls() []replicationCall {
	api.Lock()
	defer api.Unlock()
	calls := api.calls
	api.calls = nil
	return calls
}

func replicationClear(region string) replicationCall {
	return replicationCall{"PutReplicationConfiguration", map[string]any{
		"replicationConfiguration": map[string]any{"rules": []any{}},
	}, region}
}

func TestReplicationHTTPIdentityAndDelete(t *testing.T) {
	api := replicationEndpoint(t)
	cfg := &awscfg.Configuration{Region: aws.String("us-east-1"), EndpointURL: aws.String(api.url),
		MaxAttempts: aws.Int64(1)}
	resource := svc.ReplicationConfigurationResource{}
	output := &svc.ReplicationConfigurationResourceOutput{
		RegistryID: "123456789012", Region: "us-east-1",
	}
	prior := runtime.Prior[svc.ReplicationConfigurationResource,
		*svc.ReplicationConfigurationResourceOutput, *awscfg.Configuration]{
		Outputs: output, Configuration: cfg,
	}
	ambient := &awscfg.Configuration{Region: aws.String("us-west-2"),
		EndpointURL: aws.String("http://invalid.test")}
	require.NoError(t, resource.Delete(t.Context(), ambient, prior))
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-east-1"},
		replicationClear("us-east-1")}, api.takeCalls())
	api.failPut = true
	require.ErrorContains(t, resource.Delete(t.Context(), ambient, prior), "put failed")
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-east-1"},
		replicationClear("us-east-1")}, api.takeCalls())
	api.failPut = false
	api.account = "999999999999"
	for _, operation := range []string{"read", "update", "delete"} {
		var err error
		switch operation {
		case "read":
			_, err = resource.Read(t.Context(), ambient, prior)
		case "update":
			_, err = resource.Update(t.Context(), ambient, prior)
		case "delete":
			err = resource.Delete(t.Context(), ambient, prior)
		}
		require.ErrorContains(t, err, "caller account differs")
		require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-east-1"}}, api.takeCalls())
	}
	api.account = ""
	_, err := resource.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "returned no account")
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-east-1"}}, api.takeCalls())
	api.account = "123456789012"
	_, err = resource.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "ReplicationConfiguration")
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-east-1"},
		{"DescribeRegistry", map[string]any{}, "us-east-1"}}, api.takeCalls())
	prior.Configuration.Region = nil
	require.NoError(t, resource.Delete(t.Context(), ambient, prior))
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-east-1"},
		replicationClear("us-east-1")}, api.takeCalls())
}

func TestReplicationSTSEndpointAndLookupFailure(t *testing.T) {
	ecrAPI, stsAPI := replicationEndpoint(t), replicationEndpoint(t)
	resource := svc.ReplicationConfigurationResource{}
	cfg := &awscfg.Configuration{Region: aws.String("us-gov-west-1"),
		EndpointURL: aws.String(ecrAPI.url), Endpoints: &awscfg.Endpoints{STS: aws.String(stsAPI.url)},
		MaxAttempts: aws.Int64(1)}
	_, err := resource.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "ReplicationConfiguration")
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-gov-west-1"}},
		stsAPI.takeCalls())
	require.Equal(t, []replicationCall{{"DescribeRegistry", map[string]any{}, "us-gov-west-1"}},
		ecrAPI.takeCalls())
	stsAPI.identityError = true
	_, err = resource.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "identity denied")
	require.Empty(t, ecrAPI.takeCalls())
	require.Equal(t, []replicationCall{{"GetCallerIdentity", nil, "us-gov-west-1"}},
		stsAPI.takeCalls())
}
