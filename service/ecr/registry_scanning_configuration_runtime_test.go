package ecr

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/state/local"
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
	failRead      bool
	failAfterPut  bool
	failPut       bool
	identityError bool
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
			if api.failAfterPut {
				api.failRead = true
			}
			_, _ = io.WriteString(w, `{}`)
		case "GetRegistryScanningConfiguration":
			require.Equal(t, map[string]any{}, body)
			if api.failRead {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"__type":"InvalidParameterException","message":"read failed"}`)
				return
			}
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

func scanningConfiguration(scanType string, rules bool) map[string]any {
	value := map[string]any{"scan-type": scanType, "rules": []any{}}
	if rules {
		value["rules"] = []any{map[string]any{"scan-frequency": "CONTINUOUS_SCAN",
			"repository-filters": []any{map[string]any{"filter": "app/*", "filter-type": "WILDCARD"}}}}
	}
	return value
}
func scanningHTTPConfiguration(scanType string, rules bool) map[string]any {
	value := map[string]any{"scanType": scanType, "rules": []any{}}
	if rules {
		value["rules"] = []any{map[string]any{"scanFrequency": "CONTINUOUS_SCAN",
			"repositoryFilters": []any{map[string]any{"filter": "app/*", "filterType": "WILDCARD"}}}}
	}
	return value
}

func scanningExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	lib := runtime.LibraryWithPath(Library(), "github.com/cloudboss/unobin-library-aws//service/ecr")
	lib.Schema = readLibrarySchema(t)
	// Match the metadata emitted by the production compiler.
	lib.Schema.Resources["registry-scanning-configuration"].EvaluatedInputs =
		maps.Clone(lib.Schema.Resources["registry-scanning-configuration"].Inputs)
	rules := lib.Schema.Resources["registry-scanning-configuration"].Constraints
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.registry-scanning-configuration": rules,
	}
	libs := map[string]*runtime.Library{
		"ecr": lib, "test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[replicationSeed, map[string]any, *awscfg.Configuration](),
		}}}
	path := filepath.Join("testdata", "ub", "scanning-runtime", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	store, err := local.NewStore(t.TempDir(), "scanning", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(body, libs), SyntaxSource: &body,
		Libraries: libs, Store: store}
}

func scanningInputs(api *scanningAPI) map[string]any {
	return map[string]any{"endpoint": api.url, "region": "us-east-1",
		"configuration": scanningConfiguration("ENHANCED", true), "trigger": "initial"}
}

func savedScanningPlan(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	data, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(data, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return saved
}

func scanningStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.scanning" {
			return step
		}
	}
	t.Fatal("scanning step missing")
	return runtime.PlanStep{}
}

func scanningPut(scanType string, rules bool, region string) scanningCall {
	return scanningCall{"PutRegistryScanningConfiguration",
		scanningHTTPConfiguration(scanType, rules), region}
}
func scanningClear(region string) scanningCall { return scanningPut("BASIC", false, region) }

func TestScanningNativeLifecycle(t *testing.T) {
	api := scanningEndpoint(t)
	executor := scanningExecutor(t, "evaluated")
	executor.Inputs = scanningInputs(api)
	created := savedScanningPlan(t, executor)
	require.Equal(t, runtime.DecisionCreate, scanningStep(t, created).Decision)
	_, err := executor.ApplyPlan(t.Context(), created)
	require.NoError(t, err)
	require.Equal(t, []scanningCall{scanningPut("ENHANCED", true, "us-east-1")}, api.mutations())
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	require.Equal(t, map[string]any{"registry-id": "123456789012", "region": "us-east-1",
		"scanning-configuration": scanningConfiguration("ENHANCED", true)},
		snapshot.Find("resource.scanning").Outputs)
	unchanged := savedScanningPlan(t, executor)
	require.Equal(t, runtime.DecisionNoOp, scanningStep(t, unchanged).Decision)
	_, err = executor.ApplyPlan(t.Context(), unchanged)
	require.NoError(t, err)
	require.Empty(t, api.mutations())
	for _, drift := range []map[string]any{scanningHTTPConfiguration("BASIC", true),
		scanningHTTPConfiguration("ENHANCED", false)} {
		api.configuration = drift
		plan := savedScanningPlan(t, executor)
		require.Equal(t, runtime.DecisionUpdate, scanningStep(t, plan).Decision)
		_, err = executor.ApplyPlan(t.Context(), plan)
		require.NoError(t, err)
		require.Equal(t, []scanningCall{scanningPut("ENHANCED", true, "us-east-1")}, api.mutations())
	}
	executor.Inputs["configuration"] = scanningConfiguration("BASIC", false)
	_, err = executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
	require.NoError(t, err)
	require.Equal(t, []scanningCall{scanningClear("us-east-1")}, api.mutations())
	executor.Inputs["region"] = "us-gov-west-1"
	replaced := savedScanningPlan(t, executor)
	require.Equal(t, runtime.DecisionReplace, scanningStep(t, replaced).Decision)
	_, err = executor.ApplyPlan(t.Context(), replaced)
	require.NoError(t, err)
	require.Equal(t, []scanningCall{scanningClear("us-east-1"), scanningClear("us-gov-west-1")},
		api.mutations())
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
	require.NoError(t, err)
	require.Equal(t, []scanningCall{scanningClear("us-gov-west-1")}, api.mutations())
}

type scanningInvalidCase struct {
	name       string
	value      map[string]any
	diagnostic string
}

func scanningInvalidInputs() []scanningInvalidCase {
	var cases []scanningInvalidCase
	add := func(name, diagnostic string, change func(map[string]any, map[string]any, map[string]any)) {
		value := scanningConfiguration("ENHANCED", true)
		rule := value["rules"].([]any)[0].(map[string]any)
		filter := rule["repository-filters"].([]any)[0].(map[string]any)
		change(value, rule, filter)
		cases = append(cases, scanningInvalidCase{name, value, diagnostic})
	}
	for _, field := range []string{"scan-type", "scan-frequency", "filter-type", "filter"} {
		for _, mode := range []string{"null", "missing", "empty", "lowercase", "unknown"} {
			add(field+"/"+mode, field, func(value, rule, filter map[string]any) {
				target := filter
				if field == "scan-type" {
					target = value
				}
				if field == "scan-frequency" {
					target = rule
				}
				switch mode {
				case "null":
					target[field] = nil
				case "missing":
					delete(target, field)
				case "empty":
					target[field] = ""
				case "lowercase":
					target[field] = "invalid"
				case "unknown":
					target[field] = "UNKNOWN"
				}
				if field == "filter" && mode == "lowercase" {
					target[field] = "a:b"
				}
			})
		}
	}
	for _, mode := range []string{"null", "missing", "empty"} {
		add("filters/"+mode, "repository-filters", func(value, rule, filter map[string]any) {
			switch mode {
			case "null":
				rule["repository-filters"] = nil
			case "missing":
				delete(rule, "repository-filters")
			case "empty":
				rule["repository-filters"] = []any{}
			}
		})
	}
	add("101 rules", "rules must contain", func(value, rule, filter map[string]any) {
		rules := make([]any, 101)
		for i := range rules {
			rules[i] = rule
		}
		value["rules"] = rules
	})
	add("257 chars", "filter must contain", func(value, rule, filter map[string]any) {
		filter["filter"] = strings.Repeat("a", 257)
	})
	return cases
}
func requireScanningDiagnostic(t *testing.T, err error, tc scanningInvalidCase) {
	t.Helper()
	require.ErrorContains(t, err, "resource.scanning")
	require.ErrorContains(t, err, tc.diagnostic)
	if !strings.Contains(tc.name, "missing") && !strings.Contains(tc.name, "null") {
		require.ErrorContains(t, err, "constraints[")
	}
}
func TestScanningNativeInvalidSavedNoOpAndHistoricalDestroy(t *testing.T) {
	api := scanningEndpoint(t)
	executor := scanningExecutor(t, "evaluated")
	executor.Inputs = scanningInputs(api)
	_, err := executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
	require.NoError(t, err)
	api.takeCalls()
	for _, tc := range scanningInvalidInputs() {
		t.Run(tc.name, func(t *testing.T) {
			executor.Inputs = scanningInputs(api)
			saved := savedScanningPlan(t, executor)
			require.Equal(t, runtime.DecisionNoOp, scanningStep(t, saved).Decision)
			api.takeCalls()
			executor.Inputs["configuration"] = tc.value
			plan, err := executor.Plan(t.Context())
			if tc.name == "scan-type/missing" {
				require.NoError(t, err)
				for _, step := range plan.Steps {
					if step.Address == "resource.scanning" {
						require.Equal(t, map[string][]string{"scan-type": {"input.configuration.scan-type"}},
							step.UnresolvedInputs)
					}
				}
			} else {
				requireScanningDiagnostic(t, err, tc)
			}
			require.Empty(t, api.mutations())
			_, err = executor.ApplyPlan(t.Context(), saved)
			requireScanningDiagnostic(t, err, tc)
			require.Empty(t, api.mutations())
		})
	}
	executor.Inputs = scanningInputs(api)
	snapshot, err := executor.Store.Current()
	require.NoError(t, err)
	snapshot.Find("resource.scanning").Inputs["scan-type"] = "HISTORICAL"
	revision, err := executor.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, executor.Store.SetCurrent(revision))
	executor.Destroy = true
	_, err = executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
	require.NoError(t, err)
	require.Equal(t, []scanningCall{scanningClear("us-east-1")}, api.mutations())
}
func TestScanningNativeDeferred(t *testing.T) {
	for _, stage := range []string{"create", "unchanged", "update", "replace"} {
		t.Run(stage, func(t *testing.T) {
			api := scanningEndpoint(t)
			executor := scanningExecutor(t, "deferred")
			executor.Inputs = scanningInputs(api)
			if stage != "create" {
				_, err := executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
				require.NoError(t, err)
				api.takeCalls()
			}
			cases := append(scanningInvalidInputs(), scanningInvalidCase{name: "valid"})
			for index, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					executor.Inputs = scanningInputs(api)
					executor.Inputs["trigger"] = fmt.Sprintf("changed-%d", index)
					if stage == "replace" {
						executor.Inputs["region"] = "us-gov-west-1"
					}
					if stage == "update" {
						executor.Inputs["configuration"] = scanningConfiguration("BASIC", false)
					}
					if tc.value != nil {
						executor.Inputs["configuration"] = tc.value
					}
					saved := savedScanningPlan(t, executor)
					require.Equal(t, map[string][]string{"scan-type": {"action.seed.value.scan-type"},
						"rules": {"action.seed.value.rules"}}, scanningStep(t, saved).UnresolvedInputs)
					api.takeCalls()
					executor.Inputs = nil
					_, err := executor.ApplyPlan(t.Context(), saved)
					if tc.value != nil {
						requireScanningDiagnostic(t, err, tc)
						require.Empty(t, api.mutations())
						return
					}
					require.NoError(t, err)
					var want []scanningCall
					switch stage {
					case "create":
						want = []scanningCall{scanningPut("ENHANCED", true, "us-east-1")}
					case "update":
						want = []scanningCall{scanningClear("us-east-1")}
					case "replace":
						want = []scanningCall{scanningClear("us-east-1"),
							scanningPut("ENHANCED", true, "us-gov-west-1")}
					}
					require.Equal(t, want, api.mutations())
				})
			}
		})
	}
}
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

func TestScanningNativeBoundsAndOmission(t *testing.T) {
	api := scanningEndpoint(t)
	executor := scanningExecutor(t, "evaluated")
	executor.Inputs = scanningInputs(api)
	for _, filter := range []string{"a", "*", "0", "a_b.c/d-e*f", strings.Repeat("a", 256)} {
		for _, frequency := range []string{"SCAN_ON_PUSH", "CONTINUOUS_SCAN", "MANUAL"} {
			value := scanningConfiguration("BASIC", true)
			rule := value["rules"].([]any)[0].(map[string]any)
			rule["scan-frequency"] = frequency
			filterCount, ruleCount := 1, 1
			if filter == "a" && frequency == "SCAN_ON_PUSH" {
				filterCount, ruleCount = 101, 100
			}
			filters := make([]any, filterCount)
			for i := range filters {
				filters[i] = map[string]any{"filter": filter, "filter-type": "WILDCARD"}
			}
			rule["repository-filters"] = filters
			rules := make([]any, ruleCount)
			for i := range rules {
				rules[i] = rule
			}
			value["rules"] = rules
			executor.Inputs["configuration"] = value
			require.Equal(t, runtime.DecisionCreate,
				scanningStep(t, savedScanningPlan(t, executor)).Decision)
			require.Empty(t, api.takeCalls())
		}
	}
	for _, rules := range []any{nil, []any{}} {
		executor.Inputs["configuration"] = map[string]any{"scan-type": "BASIC", "rules": rules}
		_, err := executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
		require.NoError(t, err)
		require.Equal(t, []scanningCall{scanningClear("us-east-1")}, api.mutations())
		executor.Destroy = true
		_, err = executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
		require.NoError(t, err)
		require.Equal(t, []scanningCall{scanningClear("us-east-1")}, api.mutations())
		executor.Destroy = false
	}
}

func TestScanningNativeFailedCreateAndUpdateOwnership(t *testing.T) {
	api := scanningEndpoint(t)
	executor := scanningExecutor(t, "evaluated")
	executor.Inputs = scanningInputs(api)
	saved := savedScanningPlan(t, executor)
	api.failAfterPut = true
	_, err := executor.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "read failed")
	require.Equal(t, []scanningCall{scanningPut("ENHANCED", true, "us-east-1"),
		scanningClear("us-east-1")}, api.mutations())
	snapshot, err := executor.Store.Current()
	if err == nil {
		require.Nil(t, snapshot.Find("resource.scanning"))
	} else {
		require.ErrorContains(t, err, "no current snapshot")
	}
	api.failAfterPut, api.failRead = false, false
	_, err = executor.ApplyPlan(t.Context(), savedScanningPlan(t, executor))
	require.NoError(t, err)
	api.takeCalls()
	snapshot, err = executor.Store.Current()
	require.NoError(t, err)
	prior := snapshot.Find("resource.scanning").Outputs
	executor.Inputs["configuration"] = scanningConfiguration("BASIC", false)
	saved = savedScanningPlan(t, executor)
	api.failAfterPut = true
	_, err = executor.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "read failed")
	require.Equal(t, []scanningCall{scanningClear("us-east-1")}, api.mutations())
	snapshot, err = executor.Store.Current()
	require.NoError(t, err)
	require.Equal(t, prior, snapshot.Find("resource.scanning").Outputs)
}

func TestScanningKnownInvalidBesidePending(t *testing.T) {
	api := scanningEndpoint(t)
	executor := scanningExecutor(t, "partial")
	executor.Inputs = scanningInputs(api)
	executor.Inputs["configuration"] = scanningConfiguration("enhanced", true)
	_, err := executor.Plan(t.Context())
	require.ErrorContains(t, err, "resource.scanning")
	require.ErrorContains(t, err, "constraints[")
	require.ErrorContains(t, err, "scan-type must be BASIC or ENHANCED")
	require.Empty(t, api.takeCalls())
}
