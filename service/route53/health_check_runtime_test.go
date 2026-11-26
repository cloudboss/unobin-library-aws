package route53

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/check"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type healthCheckXML struct {
	Type                         string          `xml:",omitempty"`
	IPAddress                    *string         `xml:",omitempty"`
	Port                         *int            `xml:",omitempty"`
	FullyQualifiedDomainName     *string         `xml:",omitempty"`
	ResourcePath                 *string         `xml:",omitempty"`
	SearchString                 *string         `xml:",omitempty"`
	RequestInterval              *int            `xml:",omitempty"`
	FailureThreshold             *int            `xml:",omitempty"`
	MeasureLatency               *bool           `xml:",omitempty"`
	Inverted                     *bool           `xml:",omitempty"`
	Disabled                     *bool           `xml:",omitempty"`
	EnableSNI                    *bool           `xml:",omitempty"`
	HealthThreshold              *int            `xml:",omitempty"`
	ChildHealthChecks            []string        `xml:"ChildHealthChecks>ChildHealthCheck,omitempty"`
	Regions                      []string        `xml:"Regions>Region,omitempty"`
	AlarmIdentifier              *healthAlarmXML `xml:",omitempty"`
	InsufficientDataHealthStatus string          `xml:",omitempty"`
	RoutingControlArn            *string         `xml:",omitempty"`
}

type healthAlarmXML struct {
	Name   string
	Region string
}
type healthTagXML struct {
	Key   string
	Value string
}
type healthCheckRequestXML struct {
	CallerReference   string
	HealthCheckConfig healthCheckXML
	HealthCheckId     string
	AddTags           []healthTagXML `xml:"AddTags>Tag"`
	RemoveTagKeys     []string       `xml:"RemoveTagKeys>Key"`
	healthCheckXML
}

type healthCheckAPI struct {
	mu           sync.Mutex
	calls        []string
	configs      map[string]healthCheckXML
	tags         map[string]map[string]string
	tokens       []string
	updates      []healthCheckXML
	fail         string
	retry        bool
	sequence     int
	cancelOnTags context.CancelFunc
}

func healthCheckEndpoint(t *testing.T) (string, *healthCheckAPI) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	api := &healthCheckAPI{configs: map[string]healthCheckXML{}, tags: map[string]map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
		id := ""
		operation := request.Method
		if len(parts) >= 3 {
			id = parts[len(parts)-1]
		}
		if strings.Contains(request.URL.Path, "/tags/") {
			operation += "-tags"
		}
		var body healthCheckRequestXML
		if request.Method == "POST" {
			data, err := io.ReadAll(request.Body)
			require.NoError(t, err)
			require.NoError(t, xml.Unmarshal(data, &body))
		}
		api.calls = append(api.calls, operation+":"+id)
		w.Header().Set("Content-Type", "text/xml")
		fail := func(code, message string) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<ErrorResponse><Error><Code>%s</Code><Message>%s</Message>"+
				"</Error></ErrorResponse>", code, message)
		}
		if operation == "POST-tags" && api.cancelOnTags != nil {
			api.cancelOnTags()
		}
		if api.fail == operation && (request.Method != "POST" || id != "") {
			fail("InvalidInput", "follow-up failed")
			return
		}
		encode := func(root string, value any) {
			encoded, err := xml.Marshal(value)
			require.NoError(t, err)
			_, _ = fmt.Fprintf(w, "<%s>%s</%s>", root, encoded, root)
		}
		switch operation {
		case "POST":
			if id == "" {
				api.tokens = append(api.tokens, body.CallerReference)
				if api.retry && len(api.tokens) == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte("<ErrorResponse><Error><Code>InternalFailure</Code>" +
						"<Message>retry</Message></Error></ErrorResponse>"))
					return
				}
				api.sequence++
				id = fmt.Sprintf("health-%d", api.sequence)
				config := body.HealthCheckConfig
				if config.EnableSNI == nil {
					config.EnableSNI = new(true)
				}
				if config.FailureThreshold == nil {
					config.FailureThreshold = new(3)
				}
				if len(config.Regions) == 0 {
					config.Regions = []string{"us-east-1", "us-west-1", "us-west-2"}
				}
				api.configs[id], api.tags[id] = config, map[string]string{}
				w.WriteHeader(http.StatusCreated)
				encode("CreateHealthCheckResponse", struct {
					XMLName xml.Name `xml:"HealthCheck"`
					Id      string
				}{
					Id: id,
				})
				return
			}
			current := api.configs[id]
			old, update := reflect.ValueOf(&current).Elem(), reflect.ValueOf(body.healthCheckXML)
			for i := 0; i < update.NumField(); i++ {
				if !update.Field(i).IsZero() {
					old.Field(i).Set(update.Field(i))
				}
			}
			api.configs[id] = current
			api.updates = append(api.updates, body.healthCheckXML)
			_, _ = w.Write([]byte("<UpdateHealthCheckResponse/>"))
		case "GET":
			config, exists := api.configs[id]
			if !exists {
				fail("NoSuchHealthCheck", "missing")
				return
			}
			encode("GetHealthCheckResponse", struct {
				XMLName           xml.Name `xml:"HealthCheck"`
				Id                string
				HealthCheckConfig healthCheckXML
			}{Id: id, HealthCheckConfig: config})
		case "GET-tags":
			var tags []healthTagXML
			for key, value := range api.tags[id] {
				tags = append(tags, healthTagXML{key, value})
			}
			encode("ListTagsForResourceResponse", struct {
				XMLName      xml.Name `xml:"ResourceTagSet"`
				ResourceType string
				ResourceId   string
				Tags         []healthTagXML `xml:"Tags>Tag"`
			}{ResourceType: "healthcheck", ResourceId: id, Tags: tags})
		case "POST-tags":
			for _, key := range body.RemoveTagKeys {
				delete(api.tags[id], key)
			}
			for _, tag := range body.AddTags {
				api.tags[id][tag.Key] = tag.Value
			}
			_, _ = w.Write([]byte("<ChangeTagsForResourceResponse/>"))
		case "DELETE":
			delete(api.configs, id)
			delete(api.tags, id)
			_, _ = w.Write([]byte("<DeleteHealthCheckResponse/>"))
		default:
			t.Errorf("unexpected health check operation %s", operation)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, api
}

func (api *healthCheckAPI) mutations() []string {
	api.mu.Lock()
	defer api.mu.Unlock()
	var out []string
	for _, call := range api.calls {
		if !strings.HasPrefix(call, "GET") {
			out = append(out, call)
		}
	}
	api.calls = nil
	return out
}

type healthCheckSeed struct {
	Echo any `ub:"echo"`
}

func (s *healthCheckSeed) Run(context.Context, *awscfg.Configuration) (map[string]any, error) {
	return map[string]any{"value": s.Echo}, nil
}

var healthCheckSchemaOnce sync.Once
var healthCheckSchema *runtime.LibrarySchema

func healthCheckExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	healthCheckSchemaOnce.Do(func() { healthCheckSchema = readLibrarySchema(t) })
	lib := runtime.LibraryWithPath(Library(),
		"github.com/cloudboss/unobin-library-aws//service/route53")
	lib.Schema = healthCheckSchema
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.health-check": lib.Schema.Resources["health-check"].Constraints,
	}
	libraries := map[string]*runtime.Library{"route53": lib,
		"test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[healthCheckSeed, map[string]any, *awscfg.Configuration](),
		}}}
	path := filepath.Join("testdata", "ub", "health-check", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	checker := check.NewSyntax(body, libraries, nil, "")
	require.NoError(t, checker.References(nil).Err())
	require.NoError(t, checker.LiteralConstraints().Err())
	store, err := local.NewStore(t.TempDir(), "health-check", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: checker.DAG(), SyntaxSource: &body, Libraries: libraries,
		Store:   store,
		Factory: state.FactoryInfo{Name: "health-check", Version: "v0", ContentRevision: "test"}}
}

func healthCheckInputs(endpoint string) map[string]any {
	return map[string]any{"endpoint": endpoint, "seed-trigger": "first",
		"max-attempts": int64(1), "type": "HTTPS",
		"child-health-threshold": nil, "child-healthchecks": nil, "cloudwatch-alarm-name": nil,
		"cloudwatch-alarm-region": nil, "disabled": false, "measure-latency": false, "enable-sni": nil,
		"failure-threshold": nil, "fqdn": "example.org", "resource-path": "/ready?a=1&b=2",
		"search-string": nil, "insufficient-data-health-status": nil, "invert-healthcheck": false,
		"ip-address": "2001:db8::1", "port": int64(443), "reference-name": "test", "regions": nil,
		"request-interval": int64(30), "routing-control-arn": nil, "tags": map[string]any{"env": "test"},
		"triggers": nil}
}

func healthCheckStep(t *testing.T, plan *runtime.PlanFile) *runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.health" {
			return &step
		}
	}
	t.Fatal("missing health check step")
	return nil
}

func savedHealthCheckPlan(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	encoded, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}

func TestHealthCheckNativeLifecycle(t *testing.T) {
	endpoint, api := healthCheckEndpoint(t)
	executor := healthCheckExecutor(t, "evaluated")
	executor.Inputs = healthCheckInputs(endpoint)
	_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []string{"POST:", "POST-tags:health-1"}, api.mutations())
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	outputs := snapshot.Find("resource.health").Outputs
	assert.Equal(t, "health-1", outputs["health-check-id"])
	assert.Equal(t, "arn:aws:route53:::healthcheck/health-1", outputs["arn"])
	assert.Equal(t, true, outputs["enable-sni"])
	assert.Equal(t, int64(3), outputs["failure-threshold"])
	assert.Equal(t, map[string]any{"env": "test"}, outputs["tags"])
	assert.NotContains(t, outputs, "triggers")
	assert.NotContains(t, outputs, "reference-name")
	saved := savedHealthCheckPlan(t, executor)
	assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, saved).Decision)
	executor.Inputs = nil
	_, err = executor.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	assert.Empty(t, api.mutations())
	executor.Inputs = healthCheckInputs(endpoint)
	executor.Inputs["ip-address"] = "2001:0db8:0000:0000:0000:0000:0000:0001"
	assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, savedHealthCheckPlan(t,
		executor)).Decision)
	executor.Inputs = healthCheckInputs(endpoint)
	for key, value := range map[string]any{"type": "HTTP", "measure-latency": true,
		"request-interval": int64(10), "reference-name": "new",
		"routing-control-arn": "arn:aws:any:::r"} {
		old := executor.Inputs[key]
		executor.Inputs[key] = value
		assert.Equal(t, runtime.DecisionReplace, healthCheckStep(t,
			savedHealthCheckPlan(t, executor)).Decision, key)
		executor.Inputs[key] = old
	}
	api.mu.Lock()
	drift := api.configs["health-1"]
	drift.FullyQualifiedDomainName = new("drift")
	api.configs["health-1"] = drift
	api.tags["health-1"]["env"] = "drift"
	api.mu.Unlock()
	driftPlan := savedHealthCheckPlan(t, executor)
	assert.Equal(t, runtime.DecisionUpdate, healthCheckStep(t, driftPlan).Decision)
	_, err = executor.ApplyPlan(t.Context(), driftPlan)
	require.NoError(t, err)
	assert.Equal(t, []string{"POST-tags:health-1", "POST:health-1"}, api.mutations())
	assert.Equal(t, healthCheckXML{FullyQualifiedDomainName: new("example.org")}, api.updates[0])
	executor.Inputs["enable-sni"], executor.Inputs["failure-threshold"] = false, int64(4)
	executor.Inputs["regions"] = []any{"us-west-2", "us-east-1", "us-west-1"}
	_, err = executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	executor.Inputs["regions"] = []any{"us-west-1", "us-west-2", "us-east-1"}
	assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, savedHealthCheckPlan(t,
		executor)).Decision)
	executor.Inputs["enable-sni"], executor.Inputs["failure-threshold"], executor.Inputs["regions"] =
		nil, nil, nil
	_, err = executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	assert.Empty(t, api.mutations())
	assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, savedHealthCheckPlan(t,
		executor)).Decision)
	executor.Inputs["reference-name"] = "replacement"
	_, err = executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []string{"DELETE:health-1", "POST:", "POST-tags:health-2"}, api.mutations())
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []string{"DELETE:health-2"}, api.mutations())
}

var invalidHealthCheckInputs = []struct {
	field      string
	value      any
	diagnostic string
}{
	{"type", nil, "type is required"},
	{"type", "bad", "type must be a supported"},
	{"child-health-threshold", int64(257), "child-health-threshold must be at most 256"},
	{"child-healthchecks", []any{strings.Repeat("é", 33)}, "entries must be at most 64 bytes"},
	{"child-healthchecks", repeatHealthCheckValue("child", 257), "at most 256 entries"},
	{"cloudwatch-alarm-region", "bad", "cloudwatch-alarm-region must be a supported"},
	{"failure-threshold", int64(0), "failure-threshold must be 1-10"},
	{"failure-threshold", int64(11), "failure-threshold must be 1-10"},
	{"fqdn", strings.Repeat("é", 128), "fqdn must be at most 255 bytes"},
	{"resource-path", strings.Repeat("x", 256), "resource-path must be at most 255 bytes"},
	{"search-string", strings.Repeat("x", 256), "search-string must be at most 255 bytes"},
	{"insufficient-data-health-status", "bad", "insufficient-data-health-status must be"},
	{"ip-address", "bad", "ip-address must be IPv4 or IPv6"},
	{"port", int64(0), "port must be 1-65535"},
	{"port", int64(65536), "port must be 1-65535"},
	{"reference-name", strings.Repeat("é", 14), "reference-name must be at most 27 bytes"},
	{"regions", []any{"us-east-1", "us-west-1"}, "regions must have 3-64 entries"},
	{"regions", repeatHealthCheckValue("us-east-1", 65), "regions must have 3-64 entries"},
	{"regions", []any{"bad", "us-east-1", "us-west-1"}, "regions entries must be supported"},
	{"request-interval", int64(20), "request-interval must be 10 or 30"},
}

func repeatHealthCheckValue(value string, count int) []any {
	out := make([]any, count)
	for i := range out {
		out[i] = value
	}
	return out
}

func TestHealthCheckNativeInvalidSavedNoOp(t *testing.T) {
	endpoint, api := healthCheckEndpoint(t)
	executor := healthCheckExecutor(t, "evaluated")
	executor.Inputs = healthCheckInputs(endpoint)
	_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	for index, tt := range invalidHealthCheckInputs {
		t.Run(fmt.Sprintf("%d-%s", index, tt.field), func(t *testing.T) {
			executor.Inputs = healthCheckInputs(endpoint)
			saved := savedHealthCheckPlan(t, executor)
			require.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, saved).Decision)
			executor.Inputs[tt.field] = tt.value
			_, err := executor.Plan(t.Context())
			require.ErrorContains(t, err, tt.diagnostic)
			require.ErrorContains(t, err, "resource.health")
			require.ErrorContains(t, err, "constraints[")
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, tt.diagnostic)
			require.ErrorContains(t, err, "constraints[")
			assert.Empty(t, api.mutations())
		})
	}
	executor.Inputs = healthCheckInputs(endpoint)
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.health").Inputs["type"] = "historically-invalid"
	revision, err := executor.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, executor.Store.SetCurrent(revision))
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	assert.Equal(t, []string{"DELETE:health-1"}, api.mutations())
}

func TestHealthCheckNativeDeferred(t *testing.T) {
	cases := append([]struct {
		field      string
		value      any
		diagnostic string
	}{}, invalidHealthCheckInputs...)
	cases = append(cases, struct {
		field      string
		value      any
		diagnostic string
	}{})
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		for index, tt := range cases {
			t.Run(fmt.Sprintf("%s-%d-%s", stage, index, tt.field), func(t *testing.T) {
				endpoint, api := healthCheckEndpoint(t)
				executor := healthCheckExecutor(t, "deferred")
				executor.Inputs = healthCheckInputs(endpoint)
				if stage != "create" {
					_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
					require.NoError(t, err)
					api.mutations()
				}
				executor.Inputs["seed-trigger"] = "second"
				if stage == "update" {
					executor.Inputs["fqdn"] = "updated.example.org"
				}
				if stage == "replace" {
					executor.Inputs["reference-name"] = "replacement"
				}
				if tt.field != "" {
					executor.Inputs[tt.field] = tt.value
				}
				saved := savedHealthCheckPlan(t, executor)
				require.Contains(t, healthCheckStep(t, saved).UnresolvedInputs, "type")
				executor.Inputs = nil
				_, err := executor.ApplyPlan(t.Context(), saved)
				if tt.diagnostic != "" {
					require.ErrorContains(t, err, tt.diagnostic)
					require.ErrorContains(t, err, "resource.health")
					require.ErrorContains(t, err, "constraints[")
					assert.Empty(t, api.mutations())
				} else {
					require.NoError(t, err)
					var want []string
					switch stage {
					case "create":
						want = []string{"POST:", "POST-tags:health-1"}
					case "update":
						want = []string{"POST:health-1"}
					case "replace":
						want = []string{"DELETE:health-1", "POST:", "POST-tags:health-2"}
					}
					assert.Equal(t, want, api.mutations())
				}
			})
		}
	}
}

func TestHealthCheckNativeCreateCleanupAndARNPreflight(t *testing.T) {
	for _, failure := range []string{"POST-tags", "GET", "GET-tags"} {
		t.Run(failure, func(t *testing.T) {
			endpoint, api := healthCheckEndpoint(t)
			executor := healthCheckExecutor(t, "evaluated")
			executor.Inputs = healthCheckInputs(endpoint)
			plan := savedHealthCheckPlan(t, executor)
			api.fail = failure
			_, err := executor.ApplyPlan(t.Context(), plan)
			require.ErrorContains(t, err, "follow-up failed")
			calls := api.mutations()
			assert.Equal(t, "POST:", calls[0])
			assert.Equal(t, "DELETE:health-1", calls[len(calls)-1])
			assert.Empty(t, api.configs)
			snapshot, snapshotErr := executor.Store.Current()
			if snapshotErr == nil {
				assert.Nil(t, snapshot.Find("resource.health"))
			} else {
				require.ErrorContains(t, snapshotErr, "no current snapshot")
			}
		})
	}
	for _, fixture := range []string{"evaluated", "deferred"} {
		t.Run(fixture, func(t *testing.T) {
			endpoint, api := healthCheckEndpoint(t)
			executor := healthCheckExecutor(t, fixture)
			executor.Inputs = healthCheckInputs(endpoint)
			_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
			require.NoError(t, err)
			api.mutations()
			executor.Inputs["routing-control-arn"] = "malformed"
			executor.Inputs["reference-name"] = "replacement"
			executor.Inputs["seed-trigger"] = "second"
			_, err = executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
			require.ErrorContains(t, err, "routing-control-arn must be a valid ARN")
			assert.Empty(t, api.mutations())
			assert.Equal(t, map[string]string{"env": "test"}, maps.Clone(api.tags["health-1"]))
		})
	}
}

func TestHealthCheckNativeBooleanDefaults(t *testing.T) {
	endpoint, api := healthCheckEndpoint(t)
	executor := healthCheckExecutor(t, "evaluated")
	executor.Inputs = healthCheckInputs(endpoint)
	executor.Inputs["disabled"], executor.Inputs["measure-latency"] = nil, nil
	_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	api.mutations()
	executor.Inputs["disabled"], executor.Inputs["measure-latency"] = false, false
	assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, savedHealthCheckPlan(t,
		executor)).Decision)
}

func TestHealthCheckNativeRetryAndChildSets(t *testing.T) {
	endpoint, api := healthCheckEndpoint(t)
	executor := healthCheckExecutor(t, "evaluated")
	executor.Inputs = healthCheckInputs(endpoint)
	executor.Inputs["max-attempts"] = int64(2)
	executor.Inputs["type"] = "CALCULATED"
	executor.Inputs["child-health-threshold"] = int64(0)
	executor.Inputs["child-healthchecks"] = []any{"child-b", "child-a"}
	api.retry = true
	_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	require.Len(t, api.tokens, 2)
	assert.NotEmpty(t, api.tokens[0])
	assert.Equal(t, []string{api.tokens[0], api.tokens[0]}, api.tokens)
	assert.Equal(t, []string{"child-a", "child-b"}, api.configs["health-1"].ChildHealthChecks)
	assert.Equal(t, new(0), api.configs["health-1"].HealthThreshold)
	api.mutations()
	executor.Inputs["child-healthchecks"] = []any{"child-a", "child-b"}
	assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, savedHealthCheckPlan(t,
		executor)).Decision)
	assert.Empty(t, api.mutations())
}

func TestHealthCheckNativeCancelledCreateCleanup(t *testing.T) {
	endpoint, api := healthCheckEndpoint(t)
	executor := healthCheckExecutor(t, "evaluated")
	executor.Inputs = healthCheckInputs(endpoint)
	saved := savedHealthCheckPlan(t, executor)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	api.cancelOnTags = cancel
	_, err := executor.ApplyPlan(ctx, saved)
	require.ErrorContains(t, err, "context canceled")
	assert.Equal(t, []string{"POST:", "POST-tags:health-1", "DELETE:health-1"}, api.mutations())
	assert.Empty(t, api.configs)
}

func TestHealthCheckNativeSDKOutputs(t *testing.T) {
	endpoint, api := healthCheckEndpoint(t)
	executor := healthCheckExecutor(t, "evaluated")
	executor.Inputs = healthCheckInputs(endpoint)
	_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
	require.NoError(t, err)
	api.mu.Lock()
	api.configs["health-1"] = healthCheckXML{
		Type: "HTTPS_STR_MATCH", AlarmIdentifier: &healthAlarmXML{Name: "remote", Region: "us-west-2"},
		ChildHealthChecks: []string{"b", "a", "a"}, Disabled: new(true), EnableSNI: new(false),
		FailureThreshold: new(5), FullyQualifiedDomainName: new("remote.example.org"),
		HealthThreshold: new(0), IPAddress: new("192.0.2.2"),
		InsufficientDataHealthStatus: "LastKnownStatus", Inverted: new(true), MeasureLatency: new(true),
		Port: new(8443), Regions: []string{"us-west-2", "us-east-1", "us-west-1"},
		RequestInterval: new(10), ResourcePath: new("/remote?x=1&y=2"),
		RoutingControlArn: new("arn:aws:other:::remote"), SearchString: new("remote status"),
	}
	api.tags["health-1"] = map[string]string{"remote": "tag", "aws:hidden": "hidden"}
	api.mu.Unlock()
	step := healthCheckStep(t, savedHealthCheckPlan(t, executor))
	assert.Equal(t, map[string]any{
		"health-check-id": "health-1", "arn": "arn:aws:route53:::healthcheck/health-1",
		"type":                "HTTPS_STR_MATCH",
		"alarm-identifier":    map[string]any{"name": "remote", "region": "us-west-2"},
		"child-health-checks": []any{"a", "b"}, "disabled": true, "enable-sni": false,
		"failure-threshold": int64(5), "fully-qualified-domain-name": "remote.example.org",
		"health-threshold": int64(0), "ip-address": "192.0.2.2",
		"insufficient-data-health-status": "LastKnownStatus", "inverted": true, "measure-latency": true,
		"port": int64(8443), "regions": []any{"us-east-1", "us-west-1", "us-west-2"},
		"request-interval": int64(10), "resource-path": "/remote?x=1&y=2",
		"routing-control-arn": "arn:aws:other:::remote", "search-string": "remote status",
		"tags": map[string]any{"remote": "tag"},
	}, step.ObservedOutputs)
	for _, alias := range []string{"fqdn", "child-health-threshold", "child-healthchecks",
		"cloudwatch-alarm-name", "cloudwatch-alarm-region", "invert-healthcheck", "reference-name",
		"triggers", "caller-reference", "health-check-version", "linked-service"} {
		assert.NotContains(t, step.ObservedOutputs, alias)
	}
}

func TestHealthCheckNativeRenamedFieldDrift(t *testing.T) {
	cases := []struct {
		name   string
		inputs map[string]any
		mutate func(*healthCheckXML)
		want   healthCheckXML
	}{
		{"fqdn", nil, func(c *healthCheckXML) { c.FullyQualifiedDomainName = new("drift.example.org") },
			healthCheckXML{FullyQualifiedDomainName: new("example.org")}},
		{"inverted", nil, func(c *healthCheckXML) { c.Inverted = new(true) },
			healthCheckXML{Inverted: new(false)}},
		{"threshold", map[string]any{"type": "CALCULATED", "child-health-threshold": int64(0)},
			func(c *healthCheckXML) { c.HealthThreshold = new(1) },
			healthCheckXML{HealthThreshold: new(0)}},
		{"children", map[string]any{"type": "CALCULATED", "child-healthchecks": []any{"child-a"}},
			func(c *healthCheckXML) { c.ChildHealthChecks = []string{"drift"} },
			healthCheckXML{ChildHealthChecks: []string{"child-a"}}},
		{"alarm name", map[string]any{"type": "CLOUDWATCH_METRIC", "cloudwatch-alarm-name": "wanted",
			"cloudwatch-alarm-region": "us-east-1"},
			func(c *healthCheckXML) { c.AlarmIdentifier = &healthAlarmXML{"drift", "us-east-1"} },
			healthCheckXML{AlarmIdentifier: &healthAlarmXML{"wanted", "us-east-1"}}},
		{"alarm region", map[string]any{"type": "CLOUDWATCH_METRIC", "cloudwatch-alarm-name": "wanted",
			"cloudwatch-alarm-region": "us-east-1"},
			func(c *healthCheckXML) { c.AlarmIdentifier = &healthAlarmXML{"wanted", "us-west-2"} },
			healthCheckXML{AlarmIdentifier: &healthAlarmXML{"wanted", "us-east-1"}}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			endpoint, api := healthCheckEndpoint(t)
			executor := healthCheckExecutor(t, "evaluated")
			executor.Inputs = healthCheckInputs(endpoint)
			maps.Copy(executor.Inputs, tt.inputs)
			_, err := executor.ApplyPlan(t.Context(), savedHealthCheckPlan(t, executor))
			require.NoError(t, err)
			api.mutations()
			api.mu.Lock()
			drift := api.configs["health-1"]
			tt.mutate(&drift)
			api.configs["health-1"] = drift
			api.mu.Unlock()
			plan := savedHealthCheckPlan(t, executor)
			require.Equal(t, runtime.DecisionUpdate, healthCheckStep(t, plan).Decision)
			_, err = executor.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			assert.Equal(t, []healthCheckXML{tt.want}, api.updates)
			assert.Equal(t, []string{"POST:health-1"}, api.mutations())
			settled := savedHealthCheckPlan(t, executor)
			assert.Equal(t, runtime.DecisionNoOp, healthCheckStep(t, settled).Decision)
			executor.Inputs = nil
			_, err = executor.ApplyPlan(t.Context(), settled)
			require.NoError(t, err)
			assert.Empty(t, api.mutations())
		})
	}
}
