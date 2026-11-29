package cloudwatchlogs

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

	svc "github.com/cloudboss/unobin-library-aws/internal/service/cloudwatchlogs"
)

type queryCall struct {
	Operation string
	Body      map[string]any
}

type queryAPI struct {
	mu         sync.Mutex
	endpoint   string
	entries    map[string]map[string]any
	calls      []queryCall
	next       int
	fail, code string
	message    string
	account    string
	failTimes  int
	pages      []map[string]any
}

func newQueryAPI(t *testing.T) *queryAPI {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "fake")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_ACCOUNT_ID", "123456789012")
	api := &queryAPI{entries: map[string]map[string]any{}, account: "123456789012"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if r.Header.Get("X-Amz-Target") == "" {
			api.calls = append(api.calls, queryCall{"GetCallerIdentity", map[string]any{}})
			w.Header().Set("Content-Type", "text/xml")
			if api.fail == "GetCallerIdentity" {
				w.WriteHeader(403)
				fmt.Fprint(w, `<ErrorResponse><Error><Code>AccessDenied</Code>`+
					`<Message>identity failed</Message></Error></ErrorResponse>`)
				return
			}
			fmt.Fprintf(w, `<GetCallerIdentityResponse><GetCallerIdentityResult>`+
				`<Account>%s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, api.account)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "Logs_20140328.")
		if op == "PutQueryDefinition" {
			token, ok := body["clientToken"].(string)
			if !ok || token == "" {
				t.Error("missing SDK idempotency token")
			}
			delete(body, "clientToken")
		}
		api.calls = append(api.calls, queryCall{op, body})
		fail := func(code string) {
			status := 400
			if code == "ServiceUnavailableException" {
				status = 503
			}
			w.WriteHeader(status)
			message := api.message
			if message == "" {
				message = "operation failed"
			}
			fmt.Fprintf(w, `{"__type":%q,"message":%q}`, code, message)
		}
		if op == api.fail {
			code := api.code
			if code == "" {
				code = "AccessDeniedException"
			}
			if api.failTimes > 0 {
				api.failTimes--
				if api.failTimes == 0 {
					api.fail = ""
				}
			}
			fail(code)
			return
		}
		switch op {
		case "PutQueryDefinition":
			id, _ := body["queryDefinitionId"].(string)
			if id == "" {
				api.next++
				id = fmt.Sprintf("id-%d", api.next)
			}
			entry := maps.Clone(body)
			entry["queryDefinitionId"] = id
			api.entries[id] = entry
			fmt.Fprintf(w, `{"queryDefinitionId":%q}`, id)
		case "DescribeQueryDefinitions":
			if api.pages != nil {
				page := api.pages[0]
				api.pages = api.pages[1:]
				_ = json.NewEncoder(w).Encode(page)
				return
			}
			entries := []map[string]any{}
			for _, entry := range api.entries {
				prefix, _ := body["queryDefinitionNamePrefix"].(string)
				if strings.HasPrefix(entry["name"].(string), prefix) {
					entries = append(entries, entry)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"queryDefinitions": entries})
		case "DeleteQueryDefinition":
			delete(api.entries, body["queryDefinitionId"].(string))
			fmt.Fprint(w, `{"success":false}`)
		default:
			t.Errorf("unexpected operation %s", op)
			fail("UnknownOperation")
		}
	}))
	t.Cleanup(server.Close)
	api.endpoint = server.URL
	return api
}

func (a *queryAPI) takeCalls() []queryCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls := a.calls
	a.calls = nil
	return calls
}

func queryMutations(calls []queryCall) []queryCall {
	var out []queryCall
	for _, call := range calls {
		if call.Operation != "DescribeQueryDefinitions" && call.Operation != "GetCallerIdentity" {
			out = append(out, call)
		}
	}
	return out
}

func TestQueryDefinitionSerializedGroupsAndSTS(t *testing.T) {
	api := newQueryAPI(t)
	identityAPI := newQueryAPI(t)
	t.Setenv("AWS_ACCOUNT_ID", "")
	cfg := &awscfg.Configuration{Region: aws.String("us-gov-west-1"),
		EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(1),
		Endpoints: &awscfg.Endpoints{STS: aws.String(identityAPI.endpoint)}}
	for i, groups := range []*[]string{nil, &[]string{}, &[]string{""},
		&[]string{"b", "", "a", "b"}} {
		r := svc.QueryDefinitionResource{Name: "query", QueryString: "", LogGroupNames: groups}
		out, err := r.Create(t.Context(), cfg)
		require.NoError(t, err)
		id := fmt.Sprintf("id-%d", i+1)
		want := map[string]any{"name": "query", "queryString": ""}
		public := []string{}
		if i == 2 {
			want["logGroupNames"] = []any{}
		}
		if i == 3 {
			want["logGroupNames"] = []any{"b", "a", "b"}
			public = []string{"b", "a", "b"}
		}
		require.Equal(t, []queryCall{
			{"PutQueryDefinition", want},
			{"DescribeQueryDefinitions", map[string]any{"queryDefinitionNamePrefix": "query"}},
		}, api.takeCalls())
		require.Equal(t, []queryCall{{"GetCallerIdentity", map[string]any{}}}, identityAPI.takeCalls())
		require.Equal(t, &svc.QueryDefinitionResourceOutput{QueryDefinitionID: id, Name: "query",
			QueryString: "", LogGroupNames: public, Region: "us-gov-west-1",
			Arn: "arn:aws-us-gov:logs:us-gov-west-1:123456789012:query-definition:" + id}, out)
	}
	identityAPI.account = ""
	r := svc.QueryDefinitionResource{Name: "query"}
	_, err := r.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "returned no account")
	require.Equal(t, []queryCall{
		{"PutQueryDefinition", map[string]any{"name": "query", "queryString": ""}},
		{"DeleteQueryDefinition", map[string]any{"queryDefinitionId": "id-5"}},
	}, queryMutations(api.takeCalls()))
}

func TestQueryDefinitionConfiguredRetries(t *testing.T) {
	for _, quota := range []bool{false, true} {
		t.Run(fmt.Sprint(quota), func(t *testing.T) {
			api := newQueryAPI(t)
			api.fail, api.code, api.failTimes = "PutQueryDefinition", "ServiceUnavailableException", 1
			if quota {
				api.code, api.message = "LimitExceededException", "Resource limit exceeded: queries"
			}
			r := svc.QueryDefinitionResource{Name: "query", QueryString: ""}
			_, err := r.Create(t.Context(), &awscfg.Configuration{Region: aws.String("us-east-1"),
				EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(3)})
			put := queryCall{"PutQueryDefinition", map[string]any{"name": "query", "queryString": ""}}
			if quota {
				require.ErrorContains(t, err, "Resource limit exceeded")
				require.Equal(t, []queryCall{put}, api.takeCalls())
			} else {
				require.NoError(t, err)
				require.Equal(t, []queryCall{put, put, {"DescribeQueryDefinitions",
					map[string]any{"queryDefinitionNamePrefix": "query"}}}, api.takeCalls())
			}
		})
	}
}

func TestQueryDefinitionReadPaginationIdentityAndAbsence(t *testing.T) {
	api := newQueryAPI(t)
	cfg := &awscfg.Configuration{Region: aws.String("cn-north-1"),
		EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(1)}
	r := svc.QueryDefinitionResource{Name: "desired"}
	prior := runtime.Prior[svc.QueryDefinitionResource,
		*svc.QueryDefinitionResourceOutput, *awscfg.Configuration]{
		Inputs: svc.QueryDefinitionResource{Name: "prefix"}, Outputs: &svc.QueryDefinitionResourceOutput{
			QueryDefinitionID: "assigned", Region: "cn-north-1"}}
	matched := map[string]any{"queryDefinitionId": "assigned", "name": "different name",
		"queryString": "\nexact\n", "logGroupNames": []any{"b", "a", "b"}}
	api.pages = []map[string]any{
		{"queryDefinitions": []any{map[string]any{"queryDefinitionId": "other", "name": "prefix"}},
			"nextToken": "second"},
		{"queryDefinitions": []any{}, "nextToken": "third"},
		{"queryDefinitions": []any{matched, matched}, "nextToken": "unrequested"},
	}
	out, err := r.Read(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, &svc.QueryDefinitionResourceOutput{QueryDefinitionID: "assigned",
		Name: "different name", QueryString: "\nexact\n", LogGroupNames: []string{"b", "a", "b"},
		Region: "cn-north-1",
		Arn:    "arn:aws-cn:logs:cn-north-1:123456789012:query-definition:assigned"}, out)
	require.Equal(t, []queryCall{
		{"DescribeQueryDefinitions", map[string]any{"queryDefinitionNamePrefix": "prefix"}},
		{"DescribeQueryDefinitions", map[string]any{
			"queryDefinitionNamePrefix": "prefix", "nextToken": "second"}},
		{"DescribeQueryDefinitions", map[string]any{
			"queryDefinitionNamePrefix": "prefix", "nextToken": "third"}},
	}, api.takeCalls())
	prior.Inputs.Name = ""
	delete(matched, "logGroupNames")
	api.pages = []map[string]any{{"queryDefinitions": []any{matched}}}
	out, err = r.Read(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, []string{}, out.LogGroupNames)
	require.Equal(t, []queryCall{{"DescribeQueryDefinitions", map[string]any{}}}, api.takeCalls())
	api.pages = []map[string]any{{"nextToken": "last"}, {}}
	_, err = r.Read(t.Context(), cfg, prior)
	require.ErrorIs(t, err, runtime.ErrNotFound)
	require.Equal(t, []queryCall{{"DescribeQueryDefinitions", map[string]any{}},
		{"DescribeQueryDefinitions", map[string]any{"nextToken": "last"}}}, api.takeCalls())
	api.pages = nil
	for _, code := range []string{"ResourceNotFoundException", "AccessDeniedException"} {
		api.fail, api.code = "DescribeQueryDefinitions", code
		_, err := r.Read(t.Context(), cfg, prior)
		require.ErrorContains(t, err, code)
		require.NotErrorIs(t, err, runtime.ErrNotFound)
	}
}

func TestQueryDefinitionDeleteErrors(t *testing.T) {
	api := newQueryAPI(t)
	r := svc.QueryDefinitionResource{Name: "invalid:*", LogGroupNames: &[]string{"bad:*"}}
	prior := runtime.Prior[svc.QueryDefinitionResource,
		*svc.QueryDefinitionResourceOutput, *awscfg.Configuration]{
		Outputs: &svc.QueryDefinitionResourceOutput{QueryDefinitionID: "id-1"}}
	for _, code := range []string{"", "ResourceNotFoundException", "AccessDeniedException"} {
		api.fail, api.code = "", code
		if code != "" {
			api.fail = "DeleteQueryDefinition"
		}
		err := r.Delete(t.Context(), &awscfg.Configuration{Region: aws.String("us-east-1"),
			EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(1)}, prior)
		if code == "AccessDeniedException" {
			require.ErrorContains(t, err, code)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, []queryCall{{"DeleteQueryDefinition", map[string]any{
			"queryDefinitionId": "id-1"}}}, api.takeCalls())
	}
}
