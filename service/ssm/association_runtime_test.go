package ssm

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ssm"
)

type associationCall struct {
	Operation string
	Body      map[string]any
}

type associationAPI struct {
	mu         sync.Mutex
	endpoint   string
	entries    map[string]map[string]any
	tags       map[string]map[string]string
	calls      []associationCall
	next       int
	fail, code string
	failDelete bool
	missingID  bool
	emptyRead  string
	status     string
	account    string
	onCall     func(string)
}

func newAssociationAPI(t *testing.T) *associationAPI {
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
	a := &associationAPI{entries: map[string]map[string]any{},
		tags: map[string]map[string]string{}, account: "123456789012"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if r.Header.Get("X-Amz-Target") == "" {
			a.calls = append(a.calls, associationCall{"GetCallerIdentity", map[string]any{}})
			w.Header().Set("Content-Type", "text/xml")
			if a.fail == "GetCallerIdentity" {
				w.WriteHeader(403)
				fmt.Fprint(w, `<ErrorResponse><Error><Code>AccessDenied</Code>`+
					`<Message>identity failed</Message></Error></ErrorResponse>`)
				return
			}
			fmt.Fprintf(w, `<GetCallerIdentityResponse><GetCallerIdentityResult>`+
				`<Account>%s</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`, a.account)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AmazonSSM.")
		a.calls = append(a.calls, associationCall{op, body})
		if a.onCall != nil {
			a.onCall(op)
		}
		fail := func(code string) {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{"__type": code, "message": "operation failed"})
		}
		if op == a.fail || op == "DeleteAssociation" && a.failDelete {
			code := a.code
			if code == "" || op == "DeleteAssociation" && a.failDelete {
				code = "AccessDeniedException"
			}
			fail(code)
			return
		}
		id, _ := body["AssociationId"].(string)
		if id == "" {
			id, _ = body["ResourceId"].(string)
		}
		entry := a.entries[id]
		if op != "CreateAssociation" && entry == nil {
			fail("AssociationDoesNotExist")
			return
		}
		switch op {
		case "CreateAssociation":
			if a.missingID {
				fmt.Fprint(w, `{}`)
				return
			}
			a.next++
			id = fmt.Sprintf("association-%d", a.next)
			entry = maps.Clone(body)
			delete(entry, "Tags")
			entry["AssociationId"], entry["AssociationVersion"] = id, "1"
			if _, ok := entry["DocumentVersion"]; !ok {
				entry["DocumentVersion"] = "$DEFAULT"
			}
			if _, ok := entry["SyncCompliance"]; !ok {
				entry["SyncCompliance"] = "AUTO"
			}
			entry["Overview"] = map[string]any{"Status": "Success"}
			a.entries[id], a.tags[id] = entry, documentTagMap(body["Tags"])
			_ = json.NewEncoder(w).Encode(map[string]any{"AssociationDescription": entry})
		case "DescribeAssociation":
			if a.emptyRead == "response" {
				fmt.Fprint(w, `{}`)
				return
			}
			entry = maps.Clone(entry)
			if a.emptyRead == "overview" {
				delete(entry, "Overview")
			}
			if a.status != "" {
				entry["Overview"] = map[string]any{"Status": a.status, "DetailedStatus": "failed detail"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"AssociationDescription": entry})
		case "UpdateAssociation":
			maps.Copy(entry, body)
			entry["AssociationVersion"] = "2"
			_ = json.NewEncoder(w).Encode(map[string]any{"AssociationDescription": entry})
		case "ListTagsForResource":
			var tags []any
			for _, key := range slices.Sorted(maps.Keys(a.tags[id])) {
				tags = append(tags, map[string]any{"Key": key, "Value": a.tags[id][key]})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"TagList": tags})
		case "RemoveTagsFromResource", "AddTagsToResource":
			for _, key := range documentStringList(body["TagKeys"]) {
				delete(a.tags[id], key)
			}
			maps.Copy(a.tags[id], documentTagMap(body["Tags"]))
			fmt.Fprint(w, `{}`)
		case "DeleteAssociation":
			delete(a.entries, id)
			delete(a.tags, id)
			fmt.Fprint(w, `{}`)
		default:
			t.Errorf("unexpected association operation %s", op)
			fail("UnknownOperation")
		}
	}))
	t.Cleanup(server.Close)
	a.endpoint = server.URL
	return a
}

func (a *associationAPI) takeCalls() []associationCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	calls := a.calls
	a.calls = nil
	return calls
}

func associationMutations(calls []associationCall) []associationCall {
	var out []associationCall
	for _, c := range calls {
		if c.Operation != "DescribeAssociation" && c.Operation != "ListTagsForResource" &&
			c.Operation != "GetCallerIdentity" {
			out = append(out, c)
		}
	}
	return out
}

func associationConfiguration(a *associationAPI) *awscfg.Configuration {
	return &awscfg.Configuration{Region: aws.String("us-east-1"),
		EndpointURL: aws.String(a.endpoint), MaxAttempts: aws.Int64(1)}
}

func TestAssociationLifecycle(t *testing.T) {
	a := newAssociationAPI(t)
	r := svc.AssociationResource{Name: "document"}
	out, err := r.Create(t.Context(), associationConfiguration(a))
	require.NoError(t, err)
	require.Equal(t, &svc.AssociationResourceOutput{AssociationId: "association-1", Name: "document",
		ARN:             "arn:aws:ssm:us-east-1:123456789012:association/association-1",
		DocumentVersion: "$DEFAULT", SyncCompliance: "AUTO", Parameters: map[string]string{},
		Tags: map[string]string{}}, out)
	require.Equal(t, []associationCall{
		{"CreateAssociation", map[string]any{"Name": "document"}},
		{"DescribeAssociation", map[string]any{"AssociationId": "association-1"}},
		{"ListTagsForResource", map[string]any{
			"ResourceId": "association-1", "ResourceType": "Association"}},
	}, a.takeCalls())
	prior := runtime.Prior[svc.AssociationResource, *svc.AssociationResourceOutput,
		*awscfg.Configuration]{Inputs: r, Outputs: out}
	r.Name = "replacement"
	require.NoError(t, r.Delete(t.Context(), associationConfiguration(a), prior))
	require.Equal(t, []associationCall{{"DeleteAssociation",
		map[string]any{"AssociationId": "association-1"}}}, a.takeCalls())
	require.Empty(t, a.entries)
}

func TestAssociationSerializedCollections(t *testing.T) {
	for _, tc := range []struct {
		name       string
		calendars  *[]string
		targets    *[]svc.AssociationTarget
		parameters *map[string]string
		want       map[string]any
	}{
		{name: "omitted", want: map[string]any{"Name": "document"}},
		{name: "raw empty", calendars: &[]string{}, targets: &[]svc.AssociationTarget{},
			parameters: &map[string]string{}, want: map[string]any{"Name": "document"}},
		{name: "empty strings", calendars: &[]string{"", ""},
			targets: &[]svc.AssociationTarget{{Key: "key", Values: []string{""}},
				{Key: "second", Values: []string{}}}, parameters: &map[string]string{"empty": ""},
			want: map[string]any{"Name": "document", "CalendarNames": []any{},
				"Targets": []any{map[string]any{"Key": "key", "Values": []any{}},
					map[string]any{"Key": "second", "Values": []any{}}},
				"Parameters": map[string]any{"empty": []any{""}}}},
		{name: "mixed", calendars: &[]string{"b", "", "a", "b"},
			targets: &[]svc.AssociationTarget{{Key: "second", Values: []string{"b", "", "a"}},
				{Key: "first", Values: []string{"a"}}}, parameters: &map[string]string{"comma": "a,b"},
			want: map[string]any{"Name": "document", "CalendarNames": []any{"a", "b"},
				"Targets": []any{map[string]any{"Key": "second", "Values": []any{"b", "a"}},
					map[string]any{"Key": "first", "Values": []any{"a"}}},
				"Parameters": map[string]any{"comma": []any{"a,b"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newAssociationAPI(t)
			r := svc.AssociationResource{Name: "document", CalendarNames: tc.calendars,
				Targets: tc.targets, Parameters: tc.parameters}
			out, err := r.Create(t.Context(), associationConfiguration(a))
			require.NoError(t, err)
			require.Equal(t, []associationCall{{"CreateAssociation", tc.want}},
				associationMutations(a.takeCalls()))
			if tc.name == "mixed" {
				require.Equal(t, []string{"a", "b"}, out.CalendarNames)
				require.Equal(t, []svc.AssociationTarget{{Key: "second", Values: []string{"b", "a"}},
					{Key: "first", Values: []string{"a"}}}, out.Targets)
				a.entries[out.AssociationId]["Parameters"] = map[string]any{
					"comma": []any{"a", "b"}, "empty": []any{""}}
				prior := runtime.Prior[svc.AssociationResource, *svc.AssociationResourceOutput,
					*awscfg.Configuration]{Inputs: r, Outputs: out}
				out, err = r.Read(t.Context(), associationConfiguration(a), prior)
				require.NoError(t, err)
				require.Equal(t, map[string]string{"comma": "a,b", "empty": ""}, out.Parameters)
			}
		})
	}
}

func TestAssociationUpdateCompleteRequestAndTags(t *testing.T) {
	a := newAssociationAPI(t)
	cfg := associationConfiguration(a)
	r := svc.AssociationResource{Name: "document", ApplyOnlyAtCronInterval: aws.Bool(true),
		AssociationName: aws.String("association"), AutomationTargetParameterName: aws.String("Target"),
		CalendarNames: &[]string{"b", "a"}, ComplianceSeverity: aws.String("INFORMATIONAL"),
		DocumentVersion: aws.String("$LATEST"), MaxConcurrency: aws.String("100%"),
		MaxErrors: aws.String("0"), OutputLocation: &svc.AssociationOutputLocation{
			S3BucketName: "bucket", S3Region: aws.String("us-east-1")},
		Parameters:         &map[string]string{"comma": "a,b", "empty": ""},
		ScheduleExpression: aws.String("cron(unparsed API expression)"),
		SyncCompliance:     aws.String("AUTO"),
		Targets:            &[]svc.AssociationTarget{{Key: "tag:key", Values: []string{"one", "two"}}},
		Tags:               &map[string]string{"old": "value"}}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	create := a.takeCalls()[0].Body
	require.Equal(t, map[string]any{
		"Name": "document", "ApplyOnlyAtCronInterval": true, "AssociationName": "association",
		"AutomationTargetParameterName": "Target", "CalendarNames": []any{"a", "b"},
		"ComplianceSeverity": "INFORMATIONAL", "DocumentVersion": "$LATEST", "MaxConcurrency": "100%",
		"MaxErrors": "0", "OutputLocation": map[string]any{"S3Location": map[string]any{
			"OutputS3BucketName": "bucket", "OutputS3KeyPrefix": "", "OutputS3Region": "us-east-1"}},
		"Parameters":         map[string]any{"comma": []any{"a,b"}, "empty": []any{""}},
		"ScheduleExpression": "cron(unparsed API expression)", "SyncCompliance": "AUTO",
		"Targets": []any{map[string]any{"Key": "tag:key", "Values": []any{"one", "two"}}},
		"Tags":    []any{map[string]any{"Key": "old", "Value": "value"}},
	}, create)
	require.Equal(t, "association", out.AssociationName)
	require.Equal(t, "Target", out.AutomationTargetParameterName)
	require.Equal(t, "INFORMATIONAL", out.ComplianceSeverity)
	require.Equal(t, r.OutputLocation.S3BucketName, out.OutputLocation.S3BucketName)
	require.Equal(t, "", aws.ToString(out.OutputLocation.S3KeyPrefix))
	require.Equal(t, "us-east-1", aws.ToString(out.OutputLocation.S3Region))
	prior := runtime.Prior[svc.AssociationResource, *svc.AssociationResourceOutput,
		*awscfg.Configuration]{Inputs: r, Outputs: out}
	a.tags[out.AssociationId]["aws:owned"] = "preserved"
	r.Tags = &map[string]string{"new": "value"}
	r.WaitForSuccessTimeoutSeconds = aws.Int64(99)
	r.ApplyOnlyAtCronInterval = aws.Bool(false)
	r.DocumentVersion, r.Parameters, r.Targets = nil, nil, nil
	out, err = r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	update := maps.Clone(create)
	delete(update, "Name")
	delete(update, "Tags")
	delete(update, "SyncCompliance")
	delete(update, "ApplyOnlyAtCronInterval")
	update["AssociationId"] = "association-1"
	require.Equal(t, []associationCall{
		{"RemoveTagsFromResource", map[string]any{"ResourceId": "association-1",
			"ResourceType": "Association", "TagKeys": []any{"old"}}},
		{"AddTagsToResource", map[string]any{"ResourceId": "association-1", "ResourceType": "Association",
			"Tags": []any{map[string]any{"Key": "new", "Value": "value"}}}},
		{"UpdateAssociation", update},
		{"DescribeAssociation", map[string]any{"AssociationId": "association-1"}},
		{"ListTagsForResource", map[string]any{
			"ResourceId": "association-1", "ResourceType": "Association"}},
	}, a.takeCalls())
	require.Equal(t, map[string]string{"new": "value", "aws:owned": "preserved"}, out.Tags)
	require.Equal(t, "$LATEST", out.DocumentVersion)
}

func TestAssociationUpdateObservationAndGates(t *testing.T) {
	for _, mode := range []string{"tags", "managed drift", "computed drift", "sync drift",
		"timeout only", "target order", "calendar set", "calendar empty membership"} {
		t.Run(mode, func(t *testing.T) {
			a := newAssociationAPI(t)
			cfg := associationConfiguration(a)
			r := svc.AssociationResource{Name: "document", AssociationName: aws.String("association"),
				CalendarNames: &[]string{"b", "a"}, SyncCompliance: aws.String("AUTO"),
				Targets: &[]svc.AssociationTarget{{Key: "first", Values: []string{"one"}},
					{Key: "second", Values: []string{"two"}}}, Tags: &map[string]string{"old": "value"}}
			if mode == "computed drift" {
				r.Targets = nil
			}
			if mode == "calendar empty membership" {
				r.CalendarNames = &[]string{}
			}
			out, err := r.Create(t.Context(), cfg)
			require.NoError(t, err)
			a.takeCalls()
			known := *out
			prior := runtime.Prior[svc.AssociationResource, *svc.AssociationResourceOutput,
				*awscfg.Configuration]{Inputs: r, Outputs: out, Observed: &known}
			write := true
			switch mode {
			case "tags":
				r.Tags = &map[string]string{"new": "value"}
				write = false
			case "managed drift":
				known.AssociationName = "drift"
			case "computed drift":
				known.DocumentVersion, known.Parameters = "9", map[string]string{"remote": "one,two"}
				known.Targets = []svc.AssociationTarget{{Key: "remote", Values: []string{"remote"}}}
				write = false
			case "sync drift":
				known.SyncCompliance = "MANUAL"
			case "timeout only":
				r.WaitForSuccessTimeoutSeconds = aws.Int64(1)
			case "target order":
				r.Targets = &[]svc.AssociationTarget{(*r.Targets)[1], (*r.Targets)[0]}
			case "calendar set":
				r.CalendarNames = &[]string{"a", "a", "b"}
				write = false
			case "calendar empty membership":
				r.CalendarNames = &[]string{""}
			}
			_, err = r.Update(t.Context(), cfg, prior)
			require.NoError(t, err)
			calls := associationMutations(a.takeCalls())
			if mode == "tags" {
				require.Equal(t, []associationCall{
					{"RemoveTagsFromResource", map[string]any{"ResourceId": "association-1",
						"ResourceType": "Association", "TagKeys": []any{"old"}}},
					{"AddTagsToResource", map[string]any{"ResourceId": "association-1",
						"ResourceType": "Association",
						"Tags":         []any{map[string]any{"Key": "new", "Value": "value"}}}},
				}, calls)
			} else if write {
				expected := map[string]any{"AssociationId": "association-1", "AssociationName": "association",
					"DocumentVersion": "$DEFAULT", "CalendarNames": []any{"a", "b"},
					"Targets": []any{map[string]any{"Key": "first", "Values": []any{"one"}},
						map[string]any{"Key": "second", "Values": []any{"two"}}}}
				if mode == "sync drift" {
					expected["SyncCompliance"] = "AUTO"
				}
				if mode == "target order" {
					expected["Targets"] = []any{map[string]any{"Key": "second", "Values": []any{"two"}},
						map[string]any{"Key": "first", "Values": []any{"one"}}}
				}
				if mode == "calendar empty membership" {
					expected["CalendarNames"] = []any{}
				}
				require.Equal(t, []associationCall{{"UpdateAssociation", expected}}, calls)
			} else {
				require.Empty(t, calls)
			}
		})
	}
}

func TestAssociationFailuresAndAbsence(t *testing.T) {
	for _, mode := range []string{"create", "id", "wait", "read", "tags", "identity", "cancel",
		"empty response", "empty overview"} {
		for _, cleanupFails := range []bool{false, true} {
			t.Run(fmt.Sprint(mode, cleanupFails), func(t *testing.T) {
				a := newAssociationAPI(t)
				cfg := associationConfiguration(a)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				a.failDelete = cleanupFails
				r := svc.AssociationResource{Name: "document"}
				switch mode {
				case "create":
					a.fail = "CreateAssociation"
				case "id":
					a.missingID = true
				case "wait":
					a.status = "Failed"
					r.WaitForSuccessTimeoutSeconds = aws.Int64(1)
				case "read":
					a.fail = "DescribeAssociation"
				case "tags":
					a.fail = "ListTagsForResource"
				case "identity":
					t.Setenv("AWS_ACCOUNT_ID", "")
					cfg.Endpoints = &awscfg.Endpoints{STS: aws.String(a.endpoint)}
					a.fail = "GetCallerIdentity"
				case "cancel":
					a.onCall = func(op string) {
						if op == "DescribeAssociation" {
							cancel()
						}
					}
				case "empty response":
					a.emptyRead = "response"
				case "empty overview":
					a.emptyRead = "overview"
				}
				out, err := r.Create(ctx, cfg)
				require.Error(t, err)
				require.Nil(t, out)
				calls := associationMutations(a.takeCalls())
				want := []associationCall{{"CreateAssociation", map[string]any{"Name": "document"}}}
				if mode != "create" && mode != "id" {
					want = append(want, associationCall{"DeleteAssociation",
						map[string]any{"AssociationId": "association-1"}})
					if cleanupFails {
						require.ErrorContains(t, err, "delete association")
					}
				}
				require.Equal(t, want, calls)
				if cleanupFails && mode != "create" && mode != "id" {
					require.Contains(t, a.entries, "association-1")
				} else {
					require.Empty(t, a.entries)
				}
			})
		}
	}
}

func TestAssociationReadDeleteIdentityAndErrors(t *testing.T) {
	a, different := newAssociationAPI(t), newAssociationAPI(t)
	cfg := associationConfiguration(a)
	cfg.Region = aws.String("cn-north-1")
	r := svc.AssociationResource{Name: "document"}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	require.Equal(t, "arn:aws-cn:ssm:cn-north-1:123456789012:association/association-1", out.ARN)
	a.takeCalls()
	prior := runtime.Prior[svc.AssociationResource, *svc.AssociationResourceOutput,
		*awscfg.Configuration]{Inputs: r, Outputs: out, Configuration: cfg}
	current := associationConfiguration(different)
	r.Name = "replacement"
	read, err := r.Read(t.Context(), current, prior)
	require.NoError(t, err)
	require.Equal(t, out, read)
	require.Empty(t, different.takeCalls())
	require.Equal(t, []associationCall{
		{"DescribeAssociation", map[string]any{"AssociationId": "association-1"}},
		{"ListTagsForResource", map[string]any{
			"ResourceId": "association-1", "ResourceType": "Association"}},
	}, a.takeCalls())
	for _, mode := range []string{"response", "overview", "typed", "other"} {
		a.emptyRead, a.fail, a.code = "", "", ""
		if mode == "response" || mode == "overview" {
			a.emptyRead = mode
		} else {
			a.fail = "DescribeAssociation"
			a.code = "AssociationDoesNotExist"
			if mode == "other" {
				a.code = "InvalidAssociation"
			}
		}
		_, err := r.Read(t.Context(), current, prior)
		if mode == "other" {
			require.ErrorContains(t, err, "InvalidAssociation")
			require.NotErrorIs(t, err, runtime.ErrNotFound)
		} else {
			require.ErrorIs(t, err, runtime.ErrNotFound)
		}
		a.takeCalls()
	}
	a.emptyRead, a.fail, a.code = "", "DeleteAssociation", "AssociationDoesNotExist"
	require.NoError(t, r.Delete(t.Context(), current, prior))
	require.Equal(t, []associationCall{{"DeleteAssociation",
		map[string]any{"AssociationId": "association-1"}}}, a.takeCalls())
	a.code = "AccessDeniedException"
	require.ErrorContains(t, r.Delete(t.Context(), current, prior), "AccessDeniedException")
	a.takeCalls()
	a.fail = ""
	require.NoError(t, r.Delete(t.Context(), current, prior))
	require.NoError(t, r.Delete(t.Context(), current, prior))
	require.Equal(t, []associationCall{
		{"DeleteAssociation", map[string]any{"AssociationId": "association-1"}},
		{"DeleteAssociation", map[string]any{"AssociationId": "association-1"}},
	}, a.takeCalls())
}

func TestAssociationAccountAndZeroWait(t *testing.T) {
	a := newAssociationAPI(t)
	identity := newAssociationAPI(t)
	t.Setenv("AWS_ACCOUNT_ID", "")
	cfg := associationConfiguration(a)
	cfg.Region = aws.String("us-gov-west-1")
	cfg.Endpoints = &awscfg.Endpoints{STS: aws.String(identity.endpoint)}
	a.status = "Failed"
	r := svc.AssociationResource{Name: "document", WaitForSuccessTimeoutSeconds: aws.Int64(0)}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	wantARN := "arn:aws-us-gov:ssm:us-gov-west-1:123456789012:association/association-1"
	require.Equal(t, wantARN, out.ARN)
	require.Equal(t, []associationCall{
		{"CreateAssociation", map[string]any{"Name": "document"}},
		{"DescribeAssociation", map[string]any{"AssociationId": "association-1"}},
		{"ListTagsForResource", map[string]any{
			"ResourceId": "association-1", "ResourceType": "Association"}},
	}, a.takeCalls())
	require.Equal(t, []associationCall{{"GetCallerIdentity", map[string]any{}}}, identity.takeCalls())
	identity.account = ""
	_, err = r.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "association account is empty")
	require.Equal(t, []associationCall{
		{"CreateAssociation", map[string]any{"Name": "document"}},
		{"DeleteAssociation", map[string]any{"AssociationId": "association-2"}},
	}, associationMutations(a.takeCalls()))
}

func TestAssociationUpdateErrors(t *testing.T) {
	for _, operation := range []string{"RemoveTagsFromResource", "AddTagsToResource",
		"UpdateAssociation", "DescribeAssociation", "ListTagsForResource"} {
		t.Run(operation, func(t *testing.T) {
			a := newAssociationAPI(t)
			cfg := associationConfiguration(a)
			r := svc.AssociationResource{Name: "document", Tags: &map[string]string{"old": "value"}}
			out, err := r.Create(t.Context(), cfg)
			require.NoError(t, err)
			a.takeCalls()
			prior := runtime.Prior[svc.AssociationResource, *svc.AssociationResourceOutput,
				*awscfg.Configuration]{Inputs: r, Outputs: out}
			r.Tags, r.MaxErrors = &map[string]string{"new": "value"}, aws.String("1")
			a.fail = operation
			_, err = r.Update(t.Context(), cfg, prior)
			require.ErrorContains(t, err, "operation failed")
			var got []string
			for _, call := range a.takeCalls() {
				got = append(got, call.Operation)
			}
			all := []string{"RemoveTagsFromResource", "AddTagsToResource", "UpdateAssociation",
				"DescribeAssociation", "ListTagsForResource"}
			require.Equal(t, all[:slices.Index(all, operation)+1], got)
		})
	}
}
