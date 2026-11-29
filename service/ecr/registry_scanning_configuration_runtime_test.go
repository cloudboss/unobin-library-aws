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

type scanningCall struct {
	Operation string
	Body      map[string]any
	Region    string
}

type scanningAPI struct {
	sync.Mutex
	url           string
	calls         []scanningCall
	configuration map[string]any
	account       string
	failPut       bool
}

func scanningEndpoint(t *testing.T) *scanningAPI {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "scanning-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "scanning-secret")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	api := &scanningAPI{account: "123456789012",
		configuration: scanningHTTPConfiguration("BASIC", false)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.Lock()
		defer api.Unlock()
		require.Contains(t, r.Header.Get("Authorization"), "Credential=scanning-access/")
		region := strings.Split(r.Header.Get("Authorization"), "/")[2]
		require.Equal(t, http.MethodPost, r.Method)
		operation := strings.TrimPrefix(r.Header.Get("X-Amz-Target"),
			"AmazonEC2ContainerRegistry_V20150921.")
		if operation == "" {
			require.Contains(t, r.Header.Get("Authorization"), "/sts/aws4_request")
			require.NoError(t, r.ParseForm())
			require.Equal(t, "GetCallerIdentity", r.Form.Get("Action"))
			api.calls = append(api.calls, scanningCall{"GetCallerIdentity", nil, region})
			w.Header().Set("Content-Type", "text/xml")
			_, _ = io.WriteString(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>`+
				api.account+`</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
			return
		}
		require.Contains(t, r.Header.Get("Authorization"), "/ecr/aws4_request")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		api.calls = append(api.calls, scanningCall{operation, body, region})
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		switch operation {
		case "PutRegistryScanningConfiguration":
			if api.failPut {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"__type":"InvalidParameterException","message":"put failed"}`)
				return
			}
			api.configuration = body
			_, _ = io.WriteString(w, `{}`)
		case "GetRegistryScanningConfiguration":
			require.Equal(t, map[string]any{}, body)
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
				"registryId": api.account, "scanningConfiguration": api.configuration,
			}))
		default:
			t.Errorf("unexpected operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	api.url = server.URL
	return api
}

func (api *scanningAPI) takeCalls() []scanningCall {
	api.Lock()
	defer api.Unlock()
	calls := api.calls
	api.calls = nil
	return calls
}

func (api *scanningAPI) mutations() []scanningCall {
	var result []scanningCall
	for _, call := range api.takeCalls() {
		if call.Operation == "PutRegistryScanningConfiguration" {
			result = append(result, call)
		}
	}
	return result
}

func scanningHTTPConfiguration(scanType string, rules bool) map[string]any {
	value := map[string]any{"scanType": scanType, "rules": []any{}}
	if rules {
		value["rules"] = []any{map[string]any{"scanFrequency": "CONTINUOUS_SCAN",
			"repositoryFilters": []any{map[string]any{"filter": "app/*", "filterType": "WILDCARD"}}}}
	}
	return value
}

func scanningPut(scanType string, rules bool, region string) scanningCall {
	return scanningCall{"PutRegistryScanningConfiguration",
		scanningHTTPConfiguration(scanType, rules), region}
}

func scanningClear(region string) scanningCall { return scanningPut("BASIC", false, region) }

func TestScanningHTTPIdentityAndDelete(t *testing.T) {
	api := scanningEndpoint(t)
	cfg := &awscfg.Configuration{Region: aws.String("us-east-1"), EndpointURL: aws.String(api.url),
		MaxAttempts: aws.Int64(1)}
	resource := svc.RegistryScanningConfigurationResource{ScanType: "BASIC"}
	prior := runtime.Prior[svc.RegistryScanningConfigurationResource,
		*svc.RegistryScanningConfigurationResourceOutput, *awscfg.Configuration]{
		Outputs: &svc.RegistryScanningConfigurationResourceOutput{
			RegistryID: "123456789012", Region: "us-east-1",
		},
		Configuration: cfg}
	ambient := &awscfg.Configuration{Region: aws.String("us-west-2"),
		EndpointURL: aws.String("http://invalid.test")}
	for range 2 {
		require.NoError(t, resource.Delete(t.Context(), ambient, prior))
		require.Equal(t, []scanningCall{
			{"GetCallerIdentity", nil, "us-east-1"}, scanningClear("us-east-1"),
		},
			api.takeCalls())
	}
	api.failPut = true
	require.ErrorContains(t, resource.Delete(t.Context(), ambient, prior), "put failed")
	require.Equal(t, []scanningCall{
		{"GetCallerIdentity", nil, "us-east-1"}, scanningClear("us-east-1"),
	},
		api.takeCalls())
	api.failPut = false
	api.account = "999999999999"
	_, err := resource.Read(t.Context(), ambient, prior)
	require.ErrorContains(t, err, "caller account differs")
	_, err = resource.Update(t.Context(), ambient, prior)
	require.ErrorContains(t, err, "caller account differs")
	require.ErrorContains(t, resource.Delete(t.Context(), ambient, prior), "caller account differs")
	require.Empty(t, api.mutations())
	for _, out := range []*svc.RegistryScanningConfigurationResourceOutput{nil, {},
		{RegistryID: "123456789012"}, {Region: "us-east-1"}} {
		prior.Outputs = out
		require.ErrorContains(t, resource.Delete(t.Context(), ambient, prior), "identity requires")
		require.Empty(t, api.takeCalls())
	}
}
