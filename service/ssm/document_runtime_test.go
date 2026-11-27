package ssm

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	sdkstate "github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ssm"
)

type documentSeed struct {
	Value map[string]any `ub:"value"`
}
type documentSeedOutput struct {
	Name              any `ub:"name"`
	Content           any `ub:"content"`
	DocumentType      any `ub:"document-type"`
	DocumentFormat    any `ub:"document-format"`
	AttachmentsSource any `ub:"attachments-source"`
	TargetType        any `ub:"target-type"`
	VersionName       any `ub:"version-name"`
	Permissions       any `ub:"permissions"`
	Tags              any `ub:"tags"`
}

func (s *documentSeed) Run(context.Context, any) (*documentSeedOutput, error) {
	return &documentSeedOutput{Name: s.Value["name"], Content: s.Value["content"],
		DocumentType: s.Value["document-type"], DocumentFormat: s.Value["document-format"],
		AttachmentsSource: s.Value["attachments-source"], TargetType: s.Value["target-type"],
		VersionName: s.Value["version-name"], Permissions: s.Value["permissions"],
		Tags: s.Value["tags"]}, nil
}

type documentCall struct {
	Operation string
	Body      map[string]any
}
type documentAPI struct {
	mu         sync.Mutex
	endpoint   string
	entries    map[string]map[string]any
	content    map[string]string
	shares     map[string][]string
	calls      []documentCall
	fail       string
	code       string
	failAt     int
	failCounts map[string]int
	emptyRead  bool
	status     string
	account    string
	onCall     func(string)
	failDelete bool
}

func newDocumentAPI(t *testing.T) *documentAPI {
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
	api := &documentAPI{entries: map[string]map[string]any{}, content: map[string]string{},
		shares: map[string][]string{}, account: "123456789012", failCounts: map[string]int{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if r.Header.Get("X-Amz-Target") == "" {
			api.calls = append(api.calls, documentCall{"GetCallerIdentity", map[string]any{}})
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
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AmazonSSM.")
		api.calls = append(api.calls, documentCall{op, body})
		api.failCounts[op]++
		if api.onCall != nil {
			api.onCall(op)
		}
		fail := func(code, message string) {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"__type": code, "message": message})
		}
		if (op == api.fail && (api.failAt == 0 || api.failCounts[op] == api.failAt)) ||
			(op == "DeleteDocument" && api.failDelete) {
			code := api.code
			if code == "" {
				code = "AccessDeniedException"
			}
			fail(code, "operation failed")
			return
		}
		name, _ := body["Name"].(string)
		if name == "" {
			name, _ = body["ResourceId"].(string)
		}
		entry := api.entries[name]
		if op != "CreateDocument" && entry == nil {
			fail("InvalidDocument", "document does not exist")
			return
		}
		switch op {
		case "CreateDocument":
			entry = map[string]any{"Name": name, "DocumentType": body["DocumentType"],
				"DocumentFormat": body["DocumentFormat"], "DefaultVersion": "1", "LatestVersion": "1",
				"DocumentVersion": "1", "SchemaVersion": "2.2", "Status": "Active", "Owner": "remote-owner",
				"CreatedDate": 1700000000, "Description": "description", "Hash": "hash", "HashType": "Sha256",
				"Parameters": []any{map[string]any{"Name": "param", "Type": "String", "DefaultValue": "v",
					"Description": "p description"}}, "PlatformTypes": []any{"Linux", "Windows"}}
			if tags, ok := body["Tags"]; ok {
				entry["Tags"] = tags
			}
			for _, field := range []string{"TargetType", "VersionName"} {
				if value, ok := body[field]; ok {
					entry[field] = value
				}
			}
			api.entries[name] = entry
			api.content[name] = body["Content"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"DocumentDescription": entry})
		case "DescribeDocument":
			if api.emptyRead {
				fmt.Fprint(w, `{}`)
				return
			}
			response := maps.Clone(entry)
			if api.status != "" {
				response["Status"] = api.status
				response["StatusInformation"] = "bad"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Document": response})
		case "GetDocument":
			_ = json.NewEncoder(w).Encode(map[string]any{"Name": name, "Content": api.content[name],
				"DocumentVersion": entry["LatestVersion"]})
		case "DescribeDocumentPermission":
			_ = json.NewEncoder(w).Encode(map[string]any{"AccountIds": api.shares[name]})
		case "ModifyDocumentPermission":
			for _, id := range documentStringList(body["AccountIdsToAdd"]) {
				if !slices.Contains(api.shares[name], id) {
					api.shares[name] = append(api.shares[name], id)
				}
			}
			for _, id := range documentStringList(body["AccountIdsToRemove"]) {
				api.shares[name] = slices.DeleteFunc(api.shares[name], func(v string) bool { return v == id })
			}
			fmt.Fprint(w, `{}`)
		case "UpdateDocument":
			api.content[name] = body["Content"].(string)
			entry["LatestVersion"], entry["DocumentVersion"] = "3", "3"
			entry["DocumentFormat"] = body["DocumentFormat"]
			for _, field := range []string{"TargetType", "VersionName"} {
				if value, ok := body[field]; ok {
					entry[field] = value
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"DocumentDescription": entry})
		case "UpdateDocumentDefaultVersion":
			entry["DefaultVersion"] = body["DocumentVersion"]
			_ = json.NewEncoder(w).Encode(map[string]any{"Description": map[string]any{
				"Name": name, "DefaultVersion": body["DocumentVersion"]}})
		case "RemoveTagsFromResource", "AddTagsToResource":
			name = body["ResourceId"].(string)
			entry = api.entries[name]
			tags := documentTagMap(entry["Tags"])
			for _, key := range documentStringList(body["TagKeys"]) {
				delete(tags, key)
			}
			maps.Copy(tags, documentTagMap(body["Tags"]))
			var result []any
			keys := slices.Sorted(maps.Keys(tags))
			for _, key := range keys {
				result = append(result, map[string]any{"Key": key, "Value": tags[key]})
			}
			entry["Tags"] = result
			fmt.Fprint(w, `{}`)
		case "DeleteDocument":
			delete(api.entries, name)
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected SSM operation %s", op)
			fail("UnknownOperation", "unexpected")
		}
	}))
	t.Cleanup(server.Close)
	api.endpoint = server.URL
	return api
}

func documentStringList(value any) []string {
	var out []string
	if list, ok := value.([]any); ok {
		for _, v := range list {
			out = append(out, v.(string))
		}
	}
	return out
}
func documentTagMap(value any) map[string]string {
	out := map[string]string{}
	if tags, ok := value.([]any); ok {
		for _, tag := range tags {
			m := tag.(map[string]any)
			out[m["Key"].(string)] = m["Value"].(string)
		}
	}
	return out
}
func (a *documentAPI) takeCalls() []documentCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls := a.calls
	a.calls = nil
	return calls
}
func documentMutations(calls []documentCall) []documentCall {
	var out []documentCall
	for _, c := range calls {
		if !slices.Contains([]string{"DescribeDocument", "GetDocument", "DescribeDocumentPermission",
			"GetCallerIdentity"}, c.Operation) {
			out = append(out, c)
		}
	}
	return out
}
func documentOperations(calls []documentCall) []string {
	var out []string
	for _, c := range calls {
		out = append(out, c.Operation)
	}
	return out
}
func documentConfiguration(api *documentAPI) *awscfg.Configuration {
	return &awscfg.Configuration{Region: aws.String("us-east-1"),
		EndpointURL: aws.String(api.endpoint), MaxAttempts: aws.Int64(1)}
}

func documentLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.Schema = readLibrarySchema(t)
	for _, schema := range lib.Schema.Resources {
		schema.EvaluatedInputs = maps.Clone(schema.Inputs)
	}
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.document": lib.Schema.Resources["document"].Constraints}
	lib.Defaults = map[string][]lang.DefaultSpec{
		"resource.document": lib.Schema.Resources["document"].Defaults}
	return map[string]*runtime.Library{"ssm": lib, "test": {
		Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[documentSeed, *documentSeedOutput, any](),
		},
	}}
}
func documentInputs() map[string]any {
	return map[string]any{"name": "document", "content": "raw bytes\n", "document-type": "Command",
		"document-format": "JSON", "attachments-source": nil, "target-type": nil,
		"version-name": nil, "permissions": nil, "tags": nil}
}
func documentExecutor(t *testing.T, fixture string, api *documentAPI,
	libs map[string]*runtime.Library, store sdkstate.Backend, inputs map[string]any,
) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata", "ub", "document", "runtime", fixture, "factory.ub")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	f, err := syntax.ParseSource(path, src)
	require.NoError(t, err)
	if store == nil {
		store, err = local.NewStore(t.TempDir(), "document", "test", encrypters.Noop{})
		require.NoError(t, err)
	}
	body := &f.Factory.Body
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(*body, libs), SyntaxSource: body,
		Libraries: libs, Store: store, Inputs: map[string]any{
			"endpoint": api.endpoint, "region": "us-east-1", "document": inputs}}
}
func documentSaved(t *testing.T, e *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := e.Plan(t.Context())
	require.NoError(t, err)
	data, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(data, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}
func documentStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.subject" {
			return step
		}
	}
	t.Fatal("no subject step")
	return runtime.PlanStep{}
}
func documentApply(t *testing.T, e *runtime.Executor, d runtime.Decision) {
	t.Helper()
	plan := documentSaved(t, e)
	require.Equal(t, d, documentStep(t, plan).Decision)
	_, err := e.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
}

func TestDocumentLifecycleRequests(t *testing.T) {
	api := newDocumentAPI(t)
	cfg := documentConfiguration(api)
	attachments := []svc.DocumentAttachment{
		{Key: "S3FileUrl", Name: aws.String("file.py"), Values: []string{"s3://bucket/file"}},
		{Key: "SourceUrl", Values: []string{"s3://bucket/source"}},
	}
	r := svc.DocumentResource{Name: "document", Content: "not JSON\n", DocumentType: "Command",
		AttachmentsSource: &attachments, TargetType: aws.String("/AWS::EC2::Instance"),
		VersionName: aws.String("first"), Tags: &map[string]string{"old": "v"},
		Permissions: &map[string]string{"type": "Share", "account_ids": "a,b"}}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	require.Equal(t, &svc.DocumentResourceOutput{
		Arn: "arn:aws:ssm:us-east-1:123456789012:document/document", Name: "document",
		CreatedDate: "2023-11-14T22:13:20Z", DefaultVersion: "1", Description: "description",
		DocumentFormat: "JSON", DocumentType: "Command", DocumentVersion: "1",
		Hash: "hash", HashType: "Sha256",
		LatestVersion: "1", Owner: "remote-owner", SchemaVersion: "2.2", Status: "Active",
		TargetType: "/AWS::EC2::Instance", VersionName: "first", Content: "not JSON\n",
		Parameters: []svc.DocumentParameter{{Name: "param", Type: "String", DefaultValue: "v",
			Description: "p description"}}, PlatformTypes: []string{"Linux", "Windows"},
		Permissions: map[string]string{"type": "Share", "account_ids": "a,b"},
		Tags:        map[string]string{"old": "v"},
	}, out)
	calls := api.takeCalls()
	require.Equal(t, []string{"CreateDocument", "ModifyDocumentPermission", "DescribeDocument",
		"DescribeDocument", "GetDocument", "DescribeDocumentPermission"}, documentOperations(calls))
	require.Equal(t, map[string]any{
		"Name": "document", "Content": "not JSON\n", "DocumentType": "Command",
		"DocumentFormat": "JSON", "TargetType": "/AWS::EC2::Instance", "VersionName": "first",
		"Attachments": []any{map[string]any{"Key": "S3FileUrl", "Name": "file.py",
			"Values": []any{"s3://bucket/file"}}, map[string]any{"Key": "SourceUrl",
			"Values": []any{"s3://bucket/source"}}},
		"Tags": []any{map[string]any{"Key": "old", "Value": "v"}}}, calls[0].Body)
	require.Equal(t, map[string]any{"Name": "document", "DocumentFormat": "JSON",
		"DocumentVersion": "$LATEST"}, calls[4].Body)
	prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
		Inputs: r, Outputs: out}
	r.Tags = &map[string]string{"new": "v2"}
	r.Permissions = &map[string]string{"type": "Share", "account_ids": "b,c"}
	updated, err := r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, []documentCall{
		{"RemoveTagsFromResource", map[string]any{"ResourceId": "document", "ResourceType": "Document",
			"TagKeys": []any{"old"}}},
		{"AddTagsToResource", map[string]any{"ResourceId": "document", "ResourceType": "Document",
			"Tags": []any{map[string]any{"Key": "new", "Value": "v2"}}}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToAdd": []any{"c"}}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToRemove": []any{"a"}}},
	}, documentMutations(api.takeCalls()))
	require.Equal(t, map[string]string{"new": "v2"}, updated.Tags)
	require.Equal(t, map[string]string{"type": "Share", "account_ids": "b,c"}, updated.Permissions)
	prior.Inputs, prior.Outputs = r, updated
	r.Content = "new raw content"
	r.AttachmentsSource, r.TargetType, r.VersionName = nil, nil, nil
	updated, err = r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, []documentCall{
		{"UpdateDocument", map[string]any{"Name": "document", "Content": "new raw content",
			"DocumentFormat": "JSON", "DocumentVersion": "1"}},
		{"UpdateDocumentDefaultVersion", map[string]any{"Name": "document", "DocumentVersion": "3"}},
	}, documentMutations(api.takeCalls()))
	require.Equal(t, "/AWS::EC2::Instance", updated.TargetType)
	require.Equal(t, "first", updated.VersionName)
	prior.Inputs, prior.Outputs = r, updated
	r.Name = "replacement"
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	require.Equal(t, []documentCall{
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToRemove": []any{"b", "c"}}},
		{"DeleteDocument", map[string]any{"Name": "document"}},
	}, documentMutations(api.takeCalls()))
	require.Empty(t, api.entries)
}

func TestDocumentSharingChunksAndMembership(t *testing.T) {
	api := newDocumentAPI(t)
	cfg := documentConfiguration(api)
	ids := []string{}
	for i := range 22 {
		ids = append(ids, fmt.Sprintf("id-%02d", i))
	}
	r := svc.DocumentResource{Name: "document", Content: "", DocumentType: "Command",
		Permissions: &map[string]string{
			"type": "Share", "account_ids": strings.Join(ids, ",") + ",id-00,, x,"}}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	mutations := documentMutations(api.takeCalls())
	require.Equal(t, []documentCall{
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToAdd": stringsToAny(ids[:20])}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToAdd": []any{"id-20", "id-21", "id-00", "", " x", ""}}},
	}, mutations[1:])
	prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
		Inputs: r, Outputs: out}
	reversed := append([]string{}, api.shares["document"]...)
	slices.Reverse(reversed)
	r.Permissions = &map[string]string{"type": "Share", "account_ids": strings.Join(reversed, ",")}
	out, err = r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Empty(t, documentMutations(api.takeCalls()))
	prior.Inputs, prior.Outputs = r, out
	r.Permissions = &map[string]string{"type": "Share", "account_ids": ""}
	out, err = r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, []documentCall{
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToRemove": stringsToAny(ids[:20])}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToRemove": []any{"id-20", "id-21", "", " x"}}},
	}, documentMutations(api.takeCalls()))
	require.Empty(t, out.Permissions)
	prior.Inputs, prior.Outputs = r, out
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	require.Equal(t, []documentCall{{"DeleteDocument", map[string]any{"Name": "document"}}},
		documentMutations(api.takeCalls()))
}

func TestDocumentSharingSplitBatchesOnCreateUpdateDeleteAndCleanup(t *testing.T) {
	for _, cleanup := range []bool{false, true} {
		t.Run(fmt.Sprint(cleanup), func(t *testing.T) {
			api := newDocumentAPI(t)
			cfg := documentConfiguration(api)
			ids := make([]string, 42)
			for i := range ids {
				if i%3 == 0 {
					ids[i] = "repeated"
				}
			}
			r := svc.DocumentResource{Name: "document", Content: "", DocumentType: "Command",
				Permissions: &map[string]string{"type": "Share", "account_ids": strings.Join(ids, ",")}}
			if cleanup {
				api.fail = "GetDocument"
			}
			out, err := r.Create(t.Context(), cfg)
			if cleanup {
				require.ErrorContains(t, err, "get document")
			} else {
				require.NoError(t, err)
				out.Permissions = *r.Permissions
				prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput,
					*awscfg.Configuration]{Inputs: r, Outputs: out}
				r.Permissions = nil
				out, err = r.Update(t.Context(), cfg, prior)
				require.NoError(t, err)
				prior.Inputs, prior.Outputs = r, out
				r.Permissions = &map[string]string{"type": "Share", "account_ids": strings.Join(ids, ",")}
				out, err = r.Update(t.Context(), cfg, prior)
				require.NoError(t, err)
				out.Permissions = *r.Permissions
				prior.Inputs, prior.Outputs = r, out
				require.NoError(t, r.Delete(t.Context(), cfg, prior))
			}
			want := []documentCall{{"CreateDocument", map[string]any{"Name": "document",
				"Content": "", "DocumentType": "Command", "DocumentFormat": "JSON"}}}
			keys := []string{"AccountIdsToAdd", "AccountIdsToRemove"}
			if !cleanup {
				keys = append(keys, "AccountIdsToAdd", "AccountIdsToRemove")
			}
			for _, key := range keys {
				for _, chunk := range [][]string{ids[:20], ids[20:40], ids[40:]} {
					want = append(want, documentCall{"ModifyDocumentPermission", map[string]any{
						"Name": "document", "PermissionType": "Share", key: stringsToAny(chunk)}})
				}
			}
			want = append(want, documentCall{"DeleteDocument", map[string]any{"Name": "document"}})
			require.Equal(t, want, documentMutations(api.takeCalls()))
		})
	}
}
func stringsToAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

func TestDocumentUpdateSchemaDuplicateAndObservation(t *testing.T) {
	for _, tc := range []struct {
		name, schema, change, code string
		observed                   bool
		write                      bool
	}{
		{"old metadata", "1.2", "type", "", false, false},
		{"old content", "1.2", "content", "InvalidDocumentContent", false, true},
		{"type mutable", "2.2", "type", "", false, true},
		{"duplicate", "2.2", "content", "DuplicateDocumentContent", false, true},
		{"observed drift", "2.2", "drift", "", true, true},
		{"computed only", "2.2", "computed", "", true, false},
		{"permission removal", "2.2", "permissions", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newDocumentAPI(t)
			cfg := documentConfiguration(api)
			r := svc.DocumentResource{Name: "document", Content: "original", DocumentType: "Command",
				Permissions: &map[string]string{"type": "Share", "account_ids": "a"}}
			out, err := r.Create(t.Context(), cfg)
			require.NoError(t, err)
			api.takeCalls()
			out.SchemaVersion = tc.schema
			out.LatestVersion = "7"
			prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
				Inputs: r, Outputs: out}
			if tc.observed {
				copy := *out
				prior.Observed = &copy
			}
			switch tc.change {
			case "type":
				r.DocumentType = "Automation"
			case "content":
				r.Content = "new content"
			case "drift":
				prior.Observed.Content = "remote drift"
			case "computed":
				prior.Observed.Hash = "drift"
				prior.Observed.LatestVersion = "99"
			case "permissions":
				r.Permissions = nil
			}
			if tc.code != "" {
				api.fail = "UpdateDocument"
				api.code = tc.code
			}
			result, err := r.Update(t.Context(), cfg, prior)
			calls := documentMutations(api.takeCalls())
			if tc.code == "InvalidDocumentContent" {
				require.ErrorContains(t, err, tc.code)
				require.Equal(t, []string{"UpdateDocument"}, documentOperations(calls))
				return
			}
			require.NoError(t, err)
			if tc.write {
				require.Equal(t, []string{"UpdateDocument", "UpdateDocumentDefaultVersion"},
					documentOperations(calls))
				require.NotContains(t, calls[0].Body, "DocumentType")
				version := "3"
				if tc.code == "DuplicateDocumentContent" {
					version = "7"
				}
				require.Equal(t, map[string]any{"Name": "document", "DocumentVersion": version}, calls[1].Body)
				require.Equal(t, "Command", result.DocumentType)
			} else if tc.change == "permissions" {
				require.Equal(t, []documentCall{{"ModifyDocumentPermission", map[string]any{
					"Name": "document", "PermissionType": "Share", "AccountIdsToRemove": []any{"a"}}}}, calls)
			} else {
				require.Empty(t, calls)
			}
		})
	}
}

func TestDocumentReadDeleteErrorsAndARN(t *testing.T) {
	api := newDocumentAPI(t)
	cfg := documentConfiguration(api)
	r := svc.DocumentResource{Name: "document", Content: "", DocumentType: "Command"}
	prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{}
	_, err := r.Read(t.Context(), cfg, prior)
	require.ErrorIs(t, err, runtime.ErrNotFound)
	api.takeCalls()
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	require.Equal(t, []string{"DeleteDocument"}, documentOperations(api.takeCalls()))
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	api.takeCalls()
	prior.Inputs, prior.Outputs = r, out
	api.emptyRead = true
	_, err = r.Read(t.Context(), cfg, prior)
	require.ErrorIs(t, err, runtime.ErrNotFound)
	api.emptyRead = false
	api.fail = "DescribeDocument"
	api.code = "InvalidDocument"
	_, err = r.Read(t.Context(), cfg, prior)
	require.ErrorContains(t, err, "operation failed")
	api.fail = "ModifyDocumentPermission"
	api.code = "AccessDeniedException"
	prior.Outputs.Permissions = map[string]string{"type": "Share", "account_ids": "a"}
	api.takeCalls()
	require.ErrorContains(t, r.Delete(t.Context(), cfg, prior), "modify document permissions")
	require.Equal(t, []string{"ModifyDocumentPermission"}, documentOperations(api.takeCalls()))
	api.fail = ""
	prior.Outputs.Permissions = nil
	for _, region := range []string{"cn-north-1", "us-gov-west-1"} {
		cfg.Region = aws.String(region)
		api.entries["document"]["DocumentType"] = "Automation"
		out, err = r.Read(t.Context(), cfg, prior)
		require.NoError(t, err)
		partition := "aws-cn"
		if strings.HasPrefix(region, "us-gov") {
			partition = "aws-us-gov"
		}
		require.Equal(t, "arn:"+partition+":ssm:"+region+
			":123456789012:automation-definition/document", out.Arn)
	}
}

func TestDocumentNativeCRUDDriftReplacementAndHistoricalDestroy(t *testing.T) {
	api := newDocumentAPI(t)
	libs := documentLibraries(t)
	e := documentExecutor(t, "resolved", api, libs, nil, documentInputs())
	documentApply(t, e, runtime.DecisionCreate)
	calls := documentMutations(api.takeCalls())
	require.Equal(t, []documentCall{{"CreateDocument", map[string]any{"Name": "document",
		"Content": "raw bytes\n", "DocumentType": "Command", "DocumentFormat": "JSON"}}}, calls)
	documentApply(t, e, runtime.DecisionNoOp)
	require.Empty(t, documentMutations(api.takeCalls()))
	api.content["document"] = "external"
	api.shares["document"] = []string{"external"}
	api.entries["document"]["Tags"] = []any{map[string]any{"Key": "external", "Value": "value"}}
	documentApply(t, e, runtime.DecisionUpdate)
	require.Equal(t, []string{"RemoveTagsFromResource", "ModifyDocumentPermission",
		"UpdateDocument", "UpdateDocumentDefaultVersion"},
		documentOperations(documentMutations(api.takeCalls())))
	require.Equal(t, "raw bytes\n", api.content["document"])
	require.Empty(t, api.shares["document"])
	api.entries["document"]["Hash"] = "external hash"
	documentApply(t, e, runtime.DecisionUpdate)
	require.Empty(t, documentMutations(api.takeCalls()))
	renamed := documentInputs()
	renamed["name"] = "renamed"
	e.Inputs["document"] = renamed
	documentApply(t, e, runtime.DecisionReplace)
	require.Equal(t, []documentCall{
		{"DeleteDocument", map[string]any{"Name": "document"}},
		{"CreateDocument", map[string]any{"Name": "renamed", "Content": "raw bytes\n",
			"DocumentType": "Command", "DocumentFormat": "JSON"}},
	}, documentMutations(api.takeCalls()))
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	entry := snapshot.Find("resource.subject")
	entry.Inputs["name"], entry.Inputs["content"], entry.Inputs["document-type"] = nil, nil, nil
	rev, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(rev))
	e.Destroy = true
	documentApply(t, e, runtime.DecisionDestroy)
	require.Equal(t, []documentCall{{"DeleteDocument", map[string]any{"Name": "renamed"}}},
		documentMutations(api.takeCalls()))
	snapshot, err = e.Store.Current()
	require.NoError(t, err)
	require.Empty(t, snapshot.Entries)
}

func TestDocumentNativeDeleteObservedSharing(t *testing.T) {
	for _, replace := range []bool{false, true} {
		for _, observed := range [][]string{{"external", "configured"}, nil} {
			t.Run(fmt.Sprintf("replace=%t observed=%v", replace, observed), func(t *testing.T) {
				api := newDocumentAPI(t)
				inputs := documentInputs()
				inputs["permissions"] = map[string]any{"type": "Share", "account_ids": "configured"}
				e := documentExecutor(t, "resolved", api, documentLibraries(t), nil, inputs)
				documentApply(t, e, runtime.DecisionCreate)
				api.takeCalls()
				api.shares["document"] = slices.Clone(observed)
				decision := runtime.DecisionDestroy
				if replace {
					inputs = documentInputs()
					inputs["name"] = "renamed"
					e.Inputs["document"] = inputs
					decision = runtime.DecisionReplace
				} else {
					snapshot, err := e.Store.Current()
					require.NoError(t, err)
					entry := snapshot.Find("resource.subject")
					entry.Inputs["name"], entry.Inputs["content"] = nil, nil
					entry.Inputs["permissions"] = map[string]any{"type": "invalid", "account_ids": "stale"}
					revision, err := e.Store.Write(snapshot)
					require.NoError(t, err)
					require.NoError(t, e.Store.SetCurrent(revision))
					e.Destroy = true
				}
				saved := documentSaved(t, e)
				require.Equal(t, decision, documentStep(t, saved).Decision)
				api.takeCalls()
				if len(observed) > 0 {
					observed = append(slices.Clone(observed), "after-plan")
					api.shares["document"] = slices.Clone(observed)
				}
				_, err := e.ApplyPlan(t.Context(), saved)
				require.NoError(t, err)
				var want []documentCall
				if len(observed) > 0 {
					want = append(want, documentCall{"ModifyDocumentPermission", map[string]any{
						"Name": "document", "PermissionType": "Share",
						"AccountIdsToRemove": stringsToAny(observed)}})
				}
				want = append(want, documentCall{"DeleteDocument", map[string]any{"Name": "document"}})
				if replace {
					want = append(want, documentCall{"CreateDocument", map[string]any{
						"Name": "renamed", "Content": "raw bytes\n", "DocumentType": "Command",
						"DocumentFormat": "JSON"}})
				}
				require.Equal(t, want, documentMutations(api.takeCalls()))
			})
		}
	}
}

func TestDocumentDeleteSharingFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		outputs  *svc.DocumentResourceOutput
		observed *svc.DocumentResourceOutput
		want     []any
	}{
		{name: "saved", outputs: &svc.DocumentResourceOutput{Name: "document",
			Permissions: map[string]string{"account_ids": "saved,saved,,"}},
			want: []any{"saved", "saved", "", ""}},
		{name: "empty saved", outputs: &svc.DocumentResourceOutput{Name: "document"}},
		{name: "empty observation", outputs: &svc.DocumentResourceOutput{Name: "document",
			Permissions: map[string]string{"account_ids": "stale"}},
			observed: &svc.DocumentResourceOutput{Permissions: map[string]string{}}},
		{name: "historical", want: []any{"historical", "historical", "", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newDocumentAPI(t)
			r := svc.DocumentResource{Name: "document", DocumentType: "Command"}
			_, err := r.Create(t.Context(), documentConfiguration(api))
			require.NoError(t, err)
			api.takeCalls()
			prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput,
				*awscfg.Configuration]{Inputs: svc.DocumentResource{Name: "document",
				Permissions: &map[string]string{"type": "invalid",
					"account_ids": "historical,historical,,"}},
				Outputs: tc.outputs, Observed: tc.observed}
			require.NoError(t, r.Delete(t.Context(), documentConfiguration(api), prior))
			var want []documentCall
			if tc.want != nil {
				want = append(want, documentCall{"ModifyDocumentPermission", map[string]any{
					"Name": "document", "PermissionType": "Share", "AccountIdsToRemove": tc.want}})
			}
			want = append(want, documentCall{"DeleteDocument", map[string]any{"Name": "document"}})
			require.Equal(t, want, documentMutations(api.takeCalls()))
		})
	}
}

func TestDocumentNativeConstraints(t *testing.T) {
	api := newDocumentAPI(t)
	libs := documentLibraries(t)
	for _, tc := range []struct {
		name, field string
		value       any
		message     string
	}{
		{"null name", "name", nil, "name is required"},
		{"null content", "content", nil, "content is required"},
		{"null type", "document-type", nil, "document-type is required"},
		{"short name", "name", "ab", "name must be 3 to 128 bytes"},
		{"long name", "name", strings.Repeat("a", 129), "name must be 3 to 128 bytes"},
		{"name characters", "name", "a/b", "name must be 3 to 128 bytes"},
		{"type enum", "document-type", "Invalid", "invalid document-type"},
		{"format enum", "document-format", "xml", "invalid document-format"},
		{"target empty", "target-type", "", "invalid target-type"},
		{"target pattern", "target-type", "no-slash", "invalid target-type"},
		{"target long", "target-type", "/" + strings.Repeat("a", 200), "invalid target-type"},
		{"version short", "version-name", "ab", "invalid version-name"},
		{"version long", "version-name", strings.Repeat("a", 129), "invalid version-name"},
		{"version pattern", "version-name", "has space", "invalid version-name"},
		{"too many attachments", "attachments-source", documentAttachments(21), "at most 20 attachments"},
		{"attachment key", "attachments-source", []any{map[string]any{"key": "Invalid",
			"values": []any{"value"}}}, "invalid attachment key"},
		{"attachment values empty", "attachments-source", []any{map[string]any{"key": "SourceUrl",
			"values": []any{}}}, "attachment values cannot be empty"},
		{"attachment values null", "attachments-source", []any{map[string]any{"key": "SourceUrl",
			"values": nil}}, "attachment values are required"},
		{"attachment name short", "attachments-source", []any{map[string]any{"key": "SourceUrl",
			"name": "ab", "values": []any{"value"}}}, "invalid attachment name"},
		{"attachment name pattern", "attachments-source", []any{map[string]any{"key": "SourceUrl",
			"name": "a/b", "values": []any{"value"}}}, "invalid attachment name"},
		{"attachment value empty", "attachments-source", []any{map[string]any{"key": "SourceUrl",
			"values": []any{""}}}, "attachment value must be 1 to 1024 bytes"},
		{"attachment value long bytes", "attachments-source", []any{map[string]any{"key": "SourceUrl",
			"values": []any{strings.Repeat("é", 513)}}}, "attachment value must be 1 to 1024 bytes"},
		{"permission missing type", "permissions", map[string]any{"account_ids": ""},
			"permissions requires type=Share and account_ids"},
		{"permission missing accounts", "permissions", map[string]any{"type": "Share"},
			"permissions requires type=Share and account_ids"},
		{"permission type", "permissions", map[string]any{"type": "Other", "account_ids": "a"},
			"permissions requires type=Share and account_ids"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Disable structural checks for explicit null cases to exercise the native predicates.
			currentLibs := libs
			if tc.value == nil || tc.name == "attachment values null" {
				currentLibs = documentLibraries(t)
				currentLibs["ssm"].Schema.Resources["document"].EvaluatedInputs = nil
			}
			api.entries = map[string]map[string]any{}
			e := documentExecutor(t, "resolved", api, currentLibs, nil, documentInputs())
			documentApply(t, e, runtime.DecisionCreate)
			api.takeCalls()
			saved := documentSaved(t, e)
			require.Equal(t, runtime.DecisionNoOp, documentStep(t, saved).Decision)
			api.takeCalls()
			invalid := documentInputs()
			invalid[tc.field] = tc.value
			bad := documentExecutor(t, "resolved", api, currentLibs, e.Store, invalid)
			check := func(err error) {
				t.Helper()
				require.ErrorContains(t, err, "resource.subject: schema: constraints[")
				require.ErrorContains(t, err, tc.message)
				require.Empty(t, documentMutations(api.takeCalls()))
			}
			_, err := bad.Plan(t.Context())
			check(err)
			_, err = bad.ApplyPlan(t.Context(), saved)
			check(err)
			deferred := documentExecutor(t, "deferred", api, currentLibs, e.Store, invalid)
			pending := documentSaved(t, deferred)
			require.NotEmpty(t, documentStep(t, pending).UnresolvedInputs)
			api.takeCalls()
			_, err = deferred.ApplyPlan(t.Context(), pending)
			check(err)
			snapshot, err := e.Store.Current()
			require.NoError(t, err)
			snapshot.Find("resource.subject").Inputs[tc.field] = tc.value
			rev, err := e.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, e.Store.SetCurrent(rev))
			_, err = bad.Plan(t.Context())
			check(err)
		})
	}
}
func documentAttachments(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"key": "SourceUrl", "values": []any{"v"}}
	}
	return out
}

func TestDocumentNativeDeferredReplacement(t *testing.T) {
	api := newDocumentAPI(t)
	libs := documentLibraries(t)
	e := documentExecutor(t, "deferred", api, libs, nil, documentInputs())
	documentApply(t, e, runtime.DecisionCreate)
	api.takeCalls()
	saved := documentSaved(t, e)
	api.takeCalls()
	_, err := e.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	require.Empty(t, documentMutations(api.takeCalls()))
	bad := documentInputs()
	bad["name"] = "renamed"
	bad["document-format"] = "Invalid"
	e.Inputs["document"] = bad
	saved = documentSaved(t, e)
	require.Contains(t, documentStep(t, saved).PendingReplacementReasons, "name")
	api.takeCalls()
	_, err = e.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "invalid document-format")
	require.ErrorContains(t, err, "schema: constraints[")
	require.Empty(t, documentMutations(api.takeCalls()))
	good := documentInputs()
	good["name"] = "renamed"
	e.Inputs["document"] = good
	documentApply(t, e, runtime.DecisionReplace)
	require.Equal(t, []documentCall{
		{"DeleteDocument", map[string]any{"Name": "document"}},
		{"CreateDocument", map[string]any{"Name": "renamed", "Content": "raw bytes\n",
			"DocumentType": "Command", "DocumentFormat": "JSON"}},
	}, documentMutations(api.takeCalls()))
}

func TestDocumentNativeCreateFailureCleanup(t *testing.T) {
	libs := documentLibraries(t)
	for _, mode := range []string{
		"rejected", "sharing", "wait", "read", "permission read", "identity", "cancel",
	} {
		for _, cleanupFails := range []bool{false, true} {
			t.Run(fmt.Sprint(mode, cleanupFails), func(t *testing.T) {
				api := newDocumentAPI(t)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				api.failDelete = cleanupFails
				switch mode {
				case "rejected":
					api.fail = "CreateDocument"
				case "sharing":
					api.fail = "ModifyDocumentPermission"
					api.failAt = 2
				case "wait":
					api.fail = "DescribeDocument"
					api.failAt = 1
				case "read":
					api.fail = "GetDocument"
				case "permission read":
					api.fail = "DescribeDocumentPermission"
				case "identity":
					t.Setenv("AWS_ACCOUNT_ID", "")
					api.fail = "GetCallerIdentity"
				case "cancel":
					api.onCall = func(op string) {
						if op == "GetDocument" {
							cancel()
						}
					}
				}
				inputs := documentInputs()
				ids := []string{}
				for i := range 22 {
					ids = append(ids, fmt.Sprintf("%012d", i+1))
				}
				inputs["permissions"] = map[string]any{"type": "Share", "account_ids": strings.Join(ids, ",")}
				e := documentExecutor(t, "resolved", api, libs, nil, inputs)
				saved := documentSaved(t, e)
				_, err := e.ApplyPlan(ctx, saved)
				require.Error(t, err)
				if mode == "cancel" {
					require.ErrorIs(t, err, context.Canceled)
				}
				if mode == "identity" {
					require.ErrorContains(t, err, "identity failed")
				}
				if cleanupFails && mode != "rejected" {
					require.ErrorContains(t, err, "delete document")
				}
				mutations := documentMutations(api.takeCalls())
				if mode == "rejected" {
					require.Equal(t, []string{"CreateDocument"}, documentOperations(mutations))
				} else {
					require.GreaterOrEqual(t, len(mutations), 3, "create error: %v", err)
					tail := mutations[len(mutations)-3:]
					require.Equal(t, []documentCall{
						{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
							"AccountIdsToRemove": stringsToAny(ids[:20])}},
						{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
							"AccountIdsToRemove": stringsToAny(ids[20:])}},
						{"DeleteDocument", map[string]any{"Name": "document"}},
					}, tail)
				}
				snapshot, storeErr := e.Store.Current()
				require.ErrorIs(t, storeErr, sdkstate.ErrNoCurrent)
				require.Nil(t, snapshot)
				if cleanupFails && mode != "rejected" {
					require.Contains(t, api.entries, "document")
				} else {
					require.Empty(t, api.entries)
				}
			})
		}
	}
}

func TestDocumentNativeValidBoundaries(t *testing.T) {
	api := newDocumentAPI(t)
	libs := documentLibraries(t)
	input := documentInputs()
	input["name"] = strings.Repeat("a", 128)
	input["content"] = ""
	input["document-format"] = "TEXT"
	input["document-type"] = "AutoApprovalPolicy"
	input["version-name"] = strings.Repeat("v", 128)
	input["target-type"] = "/" + strings.Repeat("a", 199)
	attachments := documentAttachments(20)
	attachments[0] = map[string]any{"key": "AttachmentReference", "name": strings.Repeat("n", 128),
		"values": []any{strings.Repeat("é", 512)}}
	input["attachments-source"] = attachments
	input["permissions"] = map[string]any{"type": "Share", "account_ids": "", "extra": "allowed"}
	e := documentExecutor(t, "resolved", api, libs, nil, input)
	documentApply(t, e, runtime.DecisionCreate)
	require.Equal(t, []string{"CreateDocument"},
		documentOperations(documentMutations(api.takeCalls())))
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	require.Equal(t, "", snapshot.Find("resource.subject").Outputs["content"])
	documentApply(t, e, runtime.DecisionNoOp)
	require.Empty(t, documentMutations(api.takeCalls()))
}

func TestDocumentVersionOperationErrors(t *testing.T) {
	for _, op := range []string{"UpdateDocument", "UpdateDocumentDefaultVersion", "DescribeDocument",
		"GetDocument", "DescribeDocumentPermission"} {
		t.Run(op, func(t *testing.T) {
			api := newDocumentAPI(t)
			cfg := documentConfiguration(api)
			r := svc.DocumentResource{Name: "document", Content: "original", DocumentType: "Command"}
			out, err := r.Create(t.Context(), cfg)
			require.NoError(t, err)
			api.takeCalls()
			prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
				Inputs: r, Outputs: out}
			r.Content = "changed"
			api.fail = op
			_, err = r.Update(t.Context(), cfg, prior)
			require.ErrorContains(t, err, "operation failed")
			want := []string{"UpdateDocument", "UpdateDocumentDefaultVersion", "DescribeDocument",
				"DescribeDocument", "GetDocument", "DescribeDocumentPermission"}
			stop := slices.Index(want, op)
			if op == "GetDocument" || op == "DescribeDocumentPermission" {
				stop = slices.Index(want, op)
			}
			require.Equal(t, want[:stop+1], documentOperations(api.takeCalls()))
		})
	}
}

func TestDocumentSharingCleanupJoinsAndContinuesToDelete(t *testing.T) {
	api := newDocumentAPI(t)
	libs := documentLibraries(t)
	input := documentInputs()
	input["permissions"] = map[string]any{"type": "Share", "account_ids": "a"}
	api.fail = "ModifyDocumentPermission"
	api.failDelete = true
	e := documentExecutor(t, "resolved", api, libs, nil, input)
	saved := documentSaved(t, e)
	_, err := e.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "initialize document")
	require.ErrorContains(t, err, "modify document permissions")
	require.ErrorContains(t, err, "delete document")
	require.Equal(t, []string{"CreateDocument", "ModifyDocumentPermission",
		"ModifyDocumentPermission", "DeleteDocument"}, documentOperations(api.takeCalls()))
}

func TestDocumentSharingMultipleUpdateChunks(t *testing.T) {
	api := newDocumentAPI(t)
	cfg := documentConfiguration(api)
	oldIDs, newIDs := []string{}, []string{}
	for i := range 21 {
		oldIDs = append(oldIDs, fmt.Sprintf("old-%02d", i))
		newIDs = append(newIDs, fmt.Sprintf("new-%02d", i))
	}
	oldIDs = append(oldIDs[:19], "old-00", "", "", "old-20", "old-19", "old-20")
	newIDs = append(newIDs[:19], "new-00", "", "", "new-20", "new-19", "new-20")
	r := svc.DocumentResource{Name: "document", Content: "", DocumentType: "Command",
		Permissions: &map[string]string{"type": "Share", "account_ids": strings.Join(oldIDs, ",")}}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	api.takeCalls()
	prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
		Inputs: r, Outputs: out}
	prior.Outputs.Permissions = map[string]string{"type": "Share",
		"account_ids": strings.Join(oldIDs, ",")}
	r.Permissions = &map[string]string{"type": "Share", "account_ids": strings.Join(newIDs, ",")}
	_, err = r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, []documentCall{
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToAdd": stringsToAny(newIDs[:20])}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToAdd": stringsToAny([]string{"new-20", "new-19", "new-20"})}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToRemove": stringsToAny(oldIDs[:20])}},
		{"ModifyDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share",
			"AccountIdsToRemove": stringsToAny([]string{"old-20", "old-19", "old-20"})}},
	}, documentMutations(api.takeCalls()))
}

func TestDocumentReadDefaultMetadataAndLatestContent(t *testing.T) {
	api := newDocumentAPI(t)
	cfg := documentConfiguration(api)
	r := svc.DocumentResource{Name: "document", Content: "", DocumentType: "Command"}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	api.takeCalls()
	api.entries["document"]["DefaultVersion"] = "2"
	api.entries["document"]["DocumentVersion"] = "2"
	api.entries["document"]["LatestVersion"] = "7"
	api.entries["document"]["DocumentFormat"] = "YAML"
	api.content["document"] = "latest: raw content\n"
	prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
		Inputs: r, Outputs: out}
	out, err = r.Read(t.Context(), cfg, prior)
	require.NoError(t, err)
	require.Equal(t, "2", out.DefaultVersion)
	require.Equal(t, "2", out.DocumentVersion)
	require.Equal(t, "7", out.LatestVersion)
	require.Equal(t, "latest: raw content\n", out.Content)
	require.Equal(t, []documentCall{
		{"DescribeDocument", map[string]any{"Name": "document"}},
		{"GetDocument", map[string]any{"Name": "document", "DocumentFormat": "YAML",
			"DocumentVersion": "$LATEST"}},
		{"DescribeDocumentPermission", map[string]any{"Name": "document", "PermissionType": "Share"}},
	}, api.takeCalls())
}

func TestDocumentUpdatePopulatedAttachmentsAndTagFailures(t *testing.T) {
	for _, failure := range []string{"", "RemoveTagsFromResource", "AddTagsToResource"} {
		t.Run(failure, func(t *testing.T) {
			api := newDocumentAPI(t)
			cfg := documentConfiguration(api)
			r := svc.DocumentResource{Name: "document", Content: "original", DocumentType: "Command",
				Tags: &map[string]string{"old": "value"}}
			out, err := r.Create(t.Context(), cfg)
			require.NoError(t, err)
			api.takeCalls()
			prior := runtime.Prior[svc.DocumentResource, *svc.DocumentResourceOutput, *awscfg.Configuration]{
				Inputs: r, Outputs: out}
			r.Tags = &map[string]string{"new": "value"}
			r.TargetType = aws.String("/AWS::EC2::Instance")
			r.VersionName = aws.String("version")
			r.AttachmentsSource = &[]svc.DocumentAttachment{
				{Key: "AttachmentReference", Values: []string{"other/3/file"}},
				{Key: "S3FileUrl", Name: aws.String("file.py"), Values: []string{"s3://bucket/file"}},
			}
			api.fail = failure
			_, err = r.Update(t.Context(), cfg, prior)
			if failure != "" {
				require.ErrorContains(t, err, "operation failed")
				want := []string{"RemoveTagsFromResource"}
				if failure == "AddTagsToResource" {
					want = append(want, "AddTagsToResource")
				}
				require.Equal(t, want, documentOperations(api.takeCalls()))
				return
			}
			require.NoError(t, err)
			calls := documentMutations(api.takeCalls())
			require.Equal(t, []string{"RemoveTagsFromResource", "AddTagsToResource", "UpdateDocument",
				"UpdateDocumentDefaultVersion"}, documentOperations(calls))
			require.Equal(t, map[string]any{"Name": "document", "Content": "original",
				"DocumentFormat": "JSON", "DocumentVersion": "1", "TargetType": "/AWS::EC2::Instance",
				"VersionName": "version", "Attachments": []any{
					map[string]any{"Key": "AttachmentReference", "Values": []any{"other/3/file"}},
					map[string]any{"Key": "S3FileUrl", "Name": "file.py", "Values": []any{"s3://bucket/file"}},
				}}, calls[2].Body)
		})
	}
}
