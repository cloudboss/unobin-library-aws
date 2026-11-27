package ssm

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	sdkstate "github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

type associationSeed struct {
	Value map[string]any `ub:"value"`
}

type associationSeedOutput struct {
	Name                          any `ub:"name"`
	ApplyOnlyAtCronInterval       any `ub:"apply-only-at-cron-interval"`
	AssociationName               any `ub:"association-name"`
	AutomationTargetParameterName any `ub:"automation-target-parameter-name"`
	CalendarNames                 any `ub:"calendar-names"`
	ComplianceSeverity            any `ub:"compliance-severity"`
	DocumentVersion               any `ub:"document-version"`
	MaxConcurrency                any `ub:"max-concurrency"`
	MaxErrors                     any `ub:"max-errors"`
	OutputLocation                any `ub:"output-location"`
	Parameters                    any `ub:"parameters"`
	ScheduleExpression            any `ub:"schedule-expression"`
	SyncCompliance                any `ub:"sync-compliance"`
	Targets                       any `ub:"targets"`
	Tags                          any `ub:"tags"`
	WaitForSuccessTimeoutSeconds  any `ub:"wait-for-success-timeout-seconds"`
}

func (s *associationSeed) Run(context.Context, any) (*associationSeedOutput, error) {
	v := s.Value
	return &associationSeedOutput{Name: v["name"],
		ApplyOnlyAtCronInterval:       v["apply-only-at-cron-interval"],
		AssociationName:               v["association-name"],
		AutomationTargetParameterName: v["automation-target-parameter-name"],
		CalendarNames:                 v["calendar-names"], ComplianceSeverity: v["compliance-severity"],
		DocumentVersion: v["document-version"], MaxConcurrency: v["max-concurrency"],
		MaxErrors: v["max-errors"], OutputLocation: v["output-location"], Parameters: v["parameters"],
		ScheduleExpression: v["schedule-expression"], SyncCompliance: v["sync-compliance"],
		Targets: v["targets"], Tags: v["tags"],
		WaitForSuccessTimeoutSeconds: v["wait-for-success-timeout-seconds"]}, nil
}

func associationLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.Schema = readLibrarySchema(t)
	for _, schema := range lib.Schema.Resources {
		schema.EvaluatedInputs = maps.Clone(schema.Inputs)
	}
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.association": lib.Schema.Resources["association"].Constraints}
	lib.Defaults = map[string][]lang.DefaultSpec{
		"resource.association": lib.Schema.Resources["association"].Defaults}
	return map[string]*runtime.Library{"ssm": lib, "test": {
		Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[associationSeed, *associationSeedOutput, any](),
		},
	}}
}

func associationInputs() map[string]any {
	return map[string]any{"name": "document", "apply-only-at-cron-interval": nil,
		"association-name": nil, "automation-target-parameter-name": nil, "calendar-names": nil,
		"compliance-severity": nil, "document-version": nil, "max-concurrency": nil, "max-errors": nil,
		"output-location": nil, "parameters": nil, "schedule-expression": nil, "sync-compliance": nil,
		"targets": nil, "tags": nil, "wait-for-success-timeout-seconds": nil}
}

func associationExecutor(t *testing.T, fixture string, api *associationAPI,
	libs map[string]*runtime.Library, store sdkstate.Backend, inputs map[string]any,
) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata", "ub", "association", "runtime", fixture, "factory.ub")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	f, err := syntax.ParseSource(path, src)
	require.NoError(t, err)
	if store == nil {
		store, err = local.NewStore(t.TempDir(), "association", "test", encrypters.Noop{})
		require.NoError(t, err)
	}
	body := &f.Factory.Body
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(*body, libs), SyntaxSource: body,
		Libraries: libs, Store: store, Inputs: map[string]any{
			"endpoint": api.endpoint, "region": "us-east-1", "association": inputs}}
}

func TestAssociationNativeConstraints(t *testing.T) {
	api := newAssociationAPI(t)
	libs := associationLibraries(t)
	for _, tc := range []struct {
		name, field string
		value       any
		message     string
	}{
		{"null name", "name", nil, "name is required"},
		{"association short", "association-name", "ab", "invalid association-name"},
		{"association long", "association-name", strings.Repeat("a", 129), "invalid association-name"},
		{"association pattern", "association-name", "a/b", "invalid association-name"},
		{"automation empty", "automation-target-parameter-name", "", "must be 1 to 50 bytes"},
		{"automation bytes", "automation-target-parameter-name", strings.Repeat("é", 26),
			"1 to 50 bytes"},
		{"schedule empty", "schedule-expression", "", "must be 1 to 256 bytes"},
		{"schedule bytes", "schedule-expression", strings.Repeat("é", 129), "1 to 256 bytes"},
		{"version zero", "document-version", "0", "invalid document-version"},
		{"version case", "document-version", "$default", "invalid document-version"},
		{"concurrency zero", "max-concurrency", "0", "invalid max-concurrency"},
		{"concurrency leading zero", "max-concurrency", "01", "invalid max-concurrency"},
		{"concurrency percent", "max-concurrency", "101%", "invalid max-concurrency"},
		{"errors negative", "max-errors", "-1", "invalid max-errors"},
		{"errors percent", "max-errors", "101%", "invalid max-errors"},
		{"severity case", "compliance-severity", "informational", "invalid compliance-severity"},
		{"severity other", "compliance-severity", "INFO", "invalid compliance-severity"},
		{"sync case", "sync-compliance", "auto", "invalid sync-compliance"},
		{"too many targets", "targets", associationTargets(6, 1), "at most five targets"},
		{"raw too many empty values", "targets", associationTargets(1, 51), "at most 50 target values"},
		{"null target key", "targets", []any{map[string]any{"key": nil, "values": []any{}}},
			"target key is required"},
		{"null target values", "targets", []any{map[string]any{"key": "key", "values": nil}},
			"target values are required"},
		{"target empty key", "targets", []any{map[string]any{"key": "", "values": []any{}}},
			"target key must be 1 to 163 bytes"},
		{"target key bytes", "targets", []any{map[string]any{"key": strings.Repeat("é", 82),
			"values": []any{}}}, "target key must be 1 to 163 bytes"},
		{"null bucket", "output-location", map[string]any{"s3-bucket-name": nil},
			"output bucket is required"},
		{"short bucket", "output-location", map[string]any{"s3-bucket-name": "ab"}, "3 to 63 bytes"},
		{"bucket bytes", "output-location", map[string]any{"s3-bucket-name": strings.Repeat("é", 32)},
			"3 to 63 bytes"},
		{"prefix bytes", "output-location", map[string]any{"s3-bucket-name": "bucket",
			"s3-key-prefix": strings.Repeat("é", 251)}, "at most 500 bytes"},
		{"region short", "output-location", map[string]any{"s3-bucket-name": "bucket", "s3-region": "ab"},
			"3 to 20 bytes"},
		{"region bytes", "output-location", map[string]any{"s3-bucket-name": "bucket",
			"s3-region": strings.Repeat("é", 11)}, "3 to 20 bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := libs
			if strings.Contains(tc.name, "null") {
				current = associationLibraries(t)
				current["ssm"].Schema.Resources["association"].EvaluatedInputs = nil
			}
			api.entries, api.tags = map[string]map[string]any{}, map[string]map[string]string{}
			e := associationExecutor(t, "resolved", api, current, nil, associationInputs())
			documentApply(t, e, runtime.DecisionCreate)
			api.takeCalls()
			saved := documentSaved(t, e)
			require.Equal(t, runtime.DecisionNoOp, documentStep(t, saved).Decision)
			api.takeCalls()
			invalid := associationInputs()
			invalid[tc.field] = tc.value
			bad := associationExecutor(t, "resolved", api, current, e.Store, invalid)
			check := func(err error) {
				t.Helper()
				require.ErrorContains(t, err, "resource.subject: schema: constraints[")
				require.ErrorContains(t, err, tc.message)
				require.Empty(t, associationMutations(api.takeCalls()))
			}
			_, err := bad.Plan(t.Context())
			check(err)
			_, err = bad.ApplyPlan(t.Context(), saved)
			check(err)
			deferred := associationExecutor(t, "deferred", api, current, e.Store, invalid)
			pending := documentSaved(t, deferred)
			require.NotEmpty(t, documentStep(t, pending).UnresolvedInputs)
			api.takeCalls()
			_, err = deferred.ApplyPlan(t.Context(), pending)
			check(err)
			snapshot, err := e.Store.Current()
			require.NoError(t, err)
			snapshot.Find("resource.subject").Inputs[tc.field] = tc.value
			revision, err := e.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, e.Store.SetCurrent(revision))
			_, err = bad.Plan(t.Context())
			check(err)
		})
	}
}

func associationTargets(count, values int) []any {
	out := make([]any, count)
	for i := range out {
		items := make([]any, values)
		for j := range items {
			items[j] = ""
		}
		out[i] = map[string]any{"key": "tag:key", "values": items}
	}
	return out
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

func TestAssociationNativeValidBoundariesAndSets(t *testing.T) {
	api := newAssociationAPI(t)
	libs := associationLibraries(t)
	inputs := associationInputs()
	inputs["name"] = "unrestricted/document token"
	inputs["association-name"] = strings.Repeat("a", 128)
	inputs["automation-target-parameter-name"] = strings.Repeat("é", 25)
	inputs["calendar-names"] = []any{"b", "a", "a"}
	inputs["schedule-expression"] = strings.Repeat("é", 128)
	inputs["document-version"] = "$DEFAULT"
	inputs["max-concurrency"], inputs["max-errors"] = "100%", "0%"
	inputs["targets"] = associationTargets(5, 50)
	inputs["output-location"] = map[string]any{"s3-bucket-name": strings.Repeat("a", 63),
		"s3-key-prefix": strings.Repeat("é", 250), "s3-region": strings.Repeat("r", 20)}
	inputs["parameters"] = map[string]any{"empty": "", "comma": "a,b"}
	e := associationExecutor(t, "resolved", api, libs, nil, inputs)
	documentApply(t, e, runtime.DecisionCreate)
	api.takeCalls()
	severities := []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL", "UNSPECIFIED"}
	for _, severity := range severities {
		inputs["compliance-severity"] = severity
		documentApply(t, e, runtime.DecisionUpdate)
		calls := associationMutations(api.takeCalls())
		require.Equal(t, "UpdateAssociation", calls[0].Operation)
		require.Equal(t, severity, calls[0].Body["ComplianceSeverity"])
		documentApply(t, e, runtime.DecisionNoOp)
		require.Empty(t, associationMutations(api.takeCalls()))
	}
	inputs["calendar-names"] = []any{"a", "b"}
	documentApply(t, e, runtime.DecisionNoOp)
	require.Empty(t, associationMutations(api.takeCalls()))
	for _, version := range []string{"$LATEST", "1", "999999999999999999999999999999999"} {
		inputs["document-version"] = version
		documentApply(t, e, runtime.DecisionUpdate)
		require.Equal(t, version, associationMutations(api.takeCalls())[0].Body["DocumentVersion"])
	}
	for _, rate := range []string{"1", "9%", "99%", "100%", "12345678901234567890"} {
		inputs["max-concurrency"], inputs["max-errors"] = rate, rate
		documentApply(t, e, runtime.DecisionUpdate)
		calls := associationMutations(api.takeCalls())
		require.Equal(t, rate, calls[0].Body["MaxConcurrency"])
		require.Equal(t, rate, calls[0].Body["MaxErrors"])
	}
	inputs["targets"] = []any{map[string]any{"key": strings.Repeat("k", 163), "values": []any{}}}
	inputs["output-location"] = map[string]any{"s3-bucket-name": "abc", "s3-key-prefix": "",
		"s3-region": "abc"}
	inputs["association-name"], inputs["automation-target-parameter-name"] = "abc", "a"
	inputs["schedule-expression"], inputs["max-errors"] = "a", "0"
	inputs["sync-compliance"] = "MANUAL"
	documentApply(t, e, runtime.DecisionUpdate)
	api.takeCalls()
	documentApply(t, e, runtime.DecisionNoOp)
	require.Empty(t, associationMutations(api.takeCalls()))
}

func TestAssociationNativeDeferredAndHistoricalInputs(t *testing.T) {
	api := newAssociationAPI(t)
	libs := associationLibraries(t)
	inputs := associationInputs()
	inputs["compliance-severity"] = "invalid"
	e := associationExecutor(t, "deferred", api, libs, nil, inputs)
	saved := documentSaved(t, e)
	require.Equal(t, runtime.DecisionCreate, documentStep(t, saved).Decision)
	_, err := e.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "schema: constraints[")
	require.ErrorContains(t, err, "invalid compliance-severity")
	require.Empty(t, associationMutations(api.takeCalls()))
	inputs["compliance-severity"] = "INFORMATIONAL"
	documentApply(t, e, runtime.DecisionCreate)
	api.takeCalls()
	saved = documentSaved(t, e)
	api.takeCalls()
	_, err = e.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	require.Empty(t, associationMutations(api.takeCalls()))
	inputs["association-name"] = "mutable"
	documentApply(t, e, runtime.DecisionReplace)
	require.Equal(t, []associationCall{{"UpdateAssociation", map[string]any{
		"AssociationId": "association-1", "AssociationName": "mutable",
		"ComplianceSeverity": "INFORMATIONAL", "DocumentVersion": "$DEFAULT"}}},
		associationMutations(api.takeCalls()))
	inputs["name"], inputs["compliance-severity"] = "replacement", "invalid"
	saved = documentSaved(t, e)
	require.Contains(t, documentStep(t, saved).PendingReplacementReasons, "name")
	api.takeCalls()
	_, err = e.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "invalid compliance-severity")
	require.Empty(t, associationMutations(api.takeCalls()))
	inputs["compliance-severity"] = "LOW"
	documentApply(t, e, runtime.DecisionReplace)
	require.Equal(t, []associationCall{
		{"DeleteAssociation", map[string]any{"AssociationId": "association-1"}},
		{"CreateAssociation", map[string]any{"Name": "replacement", "AssociationName": "mutable",
			"ComplianceSeverity": "LOW"}},
	}, associationMutations(api.takeCalls()))
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	entry := snapshot.Find("resource.subject")
	entry.Inputs["name"], entry.Inputs["compliance-severity"] = nil, "historically invalid"
	entry.Inputs["targets"] = []any{map[string]any{"key": nil, "values": nil}}
	revision, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(revision))
	e.Destroy = true
	documentApply(t, e, runtime.DecisionDestroy)
	require.Equal(t, []associationCall{{"DeleteAssociation",
		map[string]any{"AssociationId": "association-2"}}}, associationMutations(api.takeCalls()))
}

func TestAssociationNativeManagedObservationAndTagOnly(t *testing.T) {
	api := newAssociationAPI(t)
	libs := associationLibraries(t)
	inputs := associationInputs()
	inputs["association-name"] = "managed"
	inputs["tags"] = map[string]any{"old": "value"}
	e := associationExecutor(t, "resolved", api, libs, nil, inputs)
	documentApply(t, e, runtime.DecisionCreate)
	api.takeCalls()
	api.entries["association-1"]["AssociationName"] = "drift"
	documentApply(t, e, runtime.DecisionUpdate)
	require.Equal(t, []associationCall{{"UpdateAssociation", map[string]any{
		"AssociationId": "association-1", "AssociationName": "managed", "DocumentVersion": "$DEFAULT"}}},
		associationMutations(api.takeCalls()))
	inputs["tags"] = map[string]any{"new": "value"}
	documentApply(t, e, runtime.DecisionUpdate)
	require.Equal(t, []associationCall{
		{"RemoveTagsFromResource", map[string]any{"ResourceId": "association-1",
			"ResourceType": "Association", "TagKeys": []any{"old"}}},
		{"AddTagsToResource", map[string]any{"ResourceId": "association-1", "ResourceType": "Association",
			"Tags": []any{map[string]any{"Key": "new", "Value": "value"}}}},
	}, associationMutations(api.takeCalls()))
}

func TestAssociationNativeCreateCleanup(t *testing.T) {
	libs := associationLibraries(t)
	for _, fail := range []string{"DescribeAssociation", "ListTagsForResource"} {
		api := newAssociationAPI(t)
		api.fail = fail
		e := associationExecutor(t, "resolved", api, libs, nil, associationInputs())
		saved := documentSaved(t, e)
		_, err := e.ApplyPlan(t.Context(), saved)
		require.ErrorContains(t, err, "initialize association association-1")
		require.Equal(t, []associationCall{
			{"CreateAssociation", map[string]any{"Name": "document"}},
			{"DeleteAssociation", map[string]any{"AssociationId": "association-1"}},
		}, associationMutations(api.takeCalls()))
		snapshot, err := e.Store.Current()
		require.ErrorIs(t, err, sdkstate.ErrNoCurrent)
		require.Nil(t, snapshot)
		require.Empty(t, api.entries)
	}
}

func TestAssociationNativeDefaultInputs(t *testing.T) {
	api := newAssociationAPI(t)
	inputs := associationInputs()
	libs := associationLibraries(t)
	e := associationExecutor(t, "defaults", api, libs, nil, inputs)
	documentApply(t, e, runtime.DecisionCreate)
	api.takeCalls()
	inputs["apply-only-at-cron-interval"] = false
	inputs["wait-for-success-timeout-seconds"] = int64(0)
	e = associationExecutor(t, "resolved", api, libs, e.Store, inputs)
	documentApply(t, e, runtime.DecisionNoOp)
	require.Empty(t, associationMutations(api.takeCalls()))
}
