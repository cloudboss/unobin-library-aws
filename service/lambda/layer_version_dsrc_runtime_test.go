package lambda

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

type layerLookupEndpoint struct {
	mu          sync.Mutex
	endpoint    string
	calls       []functionLookupRequest
	description string
	reverse     bool
}

func newLayerLookupEndpoint(t *testing.T) *layerLookupEndpoint {
	t.Helper()
	newFunctionLookupEndpoint(t)
	a := &layerLookupEndpoint{description: "initial"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		scope := strings.Split(req.Header.Get("Authorization"), "/")
		a.calls = append(a.calls, functionLookupRequest{req.Method, req.URL.RequestURI(),
			scope[2], req.Header.Get("Amz-Sdk-Request")})
		w.Header().Set("Content-Type", "application/json")
		var response any
		if strings.HasSuffix(req.URL.Path, "/versions") {
			response = map[string]any{"LayerVersions": []any{
				map[string]any{"Version": 2}, map[string]any{"Version": 99}}, "NextMarker": "ignored"}
		} else {
			runtimes := []string{"python3.12", "java25", "java25"}
			if a.reverse {
				runtimes = []string{"java25", "python3.12"}
			}
			response = map[string]any{
				"LayerArn":        "arn:aws:lambda:us-east-1:123456789012:layer:remote",
				"LayerVersionArn": "arn:aws:lambda:us-east-1:123456789012:layer:remote:2",
				"Version":         2, "Description": a.description,
				"CompatibleRuntimes": runtimes, "CompatibleArchitectures": []string{"arm64"},
				"Content": map[string]any{"CodeSha256": "hash", "CodeSize": int64(1 << 40),
					"Location": "expiring"},
			}
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	a.endpoint = server.URL
	return a
}

func (a *layerLookupEndpoint) takeCalls() []functionLookupRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.calls
	a.calls = nil
	return out
}

func requireLayerReads(t *testing.T, a *layerLookupEndpoint, count int) {
	t.Helper()
	var want []functionLookupRequest
	for range count {
		want = append(want,
			functionLookupRequest{"GET", "/2018-10-31/layers/selector/versions",
				"us-gov-west-1", "attempt=1; max=1"},
			functionLookupRequest{"GET", "/2018-10-31/layers/selector/versions/2",
				"us-gov-west-1", "attempt=1; max=1"})
	}
	require.Equal(t, want, a.takeCalls())
}

type layerLookupSeed struct {
	Name         *string `ub:"name"`
	Arn          *string `ub:"arn"`
	Version      *int64  `ub:"version"`
	Architecture *string `ub:"architecture"`
	Runtime      *string `ub:"runtime"`
}

type layerLookupSeedOutput struct {
	SelectedName       *string `ub:"selected-name"`
	SelectedArn        *string `ub:"selected-arn"`
	SelectedVersion    *int64  `ub:"selected-version"`
	FilterArchitecture *string `ub:"filter-architecture"`
	FilterRuntime      *string `ub:"filter-runtime"`
}

func (v *layerLookupSeed) Run(context.Context, any) (*layerLookupSeedOutput, error) {
	return &layerLookupSeedOutput{v.Name, v.Arn, v.Version, v.Architecture, v.Runtime}, nil
}

func layerLookupLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.Schema = readLibrarySchema(t)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"data-source.layer-version": lib.Schema.DataSources["layer-version"].Constraints,
	}
	return map[string]*runtime.Library{"lambda": lib, "test": {
		Resources: map[string]runtime.ResourceRegistration{
			"value": runtime.MakeResourceWith(
				runtime.ResourceDefinition[functionLookupValue, *functionLookupValue, any]{
					SchemaVersion: 1},
				func() *functionLookupValue {
					return &functionLookupValue{api: &functionLookupEndpoint{}}
				}),
		},
		Actions: map[string]runtime.ActionRegistration{
			"layer-seed": runtime.MakeAction[layerLookupSeed, *layerLookupSeedOutput, any](),
		},
	}}
}

func layerLookupExecutor(t *testing.T, fixture string, a *layerLookupEndpoint) *runtime.Executor {
	t.Helper()
	libs := layerLookupLibraries(t)
	path := filepath.Join("testdata/ub/layer-lookup", fixture, "factory.ub")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	f, err := syntax.ParseSource(path, body)
	require.NoError(t, err)
	store, err := local.NewStore(t.TempDir(), "layer-lookup", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{
		DAG: runtime.BuildSyntaxDAG(f.Factory.Body, libs), SyntaxSource: &f.Factory.Body,
		Libraries: libs, Store: store,
		Inputs: map[string]any{"endpoint": a.endpoint, "name": "selector", "arn": nil,
			"version": nil, "architecture": nil, "runtime": nil, "generation": "first"},
	}
}

func TestLayerLookupNativeReplacementDependency(t *testing.T) {
	a := newLayerLookupEndpoint(t)
	e := layerLookupExecutor(t, "dependent", a)
	api := &functionLookupEndpoint{}
	e.Libraries["test"].Resources["value"] = runtime.MakeResourceWith(
		runtime.ResourceDefinition[functionLookupValue, *functionLookupValue, any]{
			SchemaVersion: 1,
			Replace: runtime.Replacement[functionLookupValue, *functionLookupValue, any]{
				Fields: []runtime.AnyInputField[functionLookupValue]{
					runtime.InputField(func(v *functionLookupValue) **string { return &v.Name }),
				},
			},
		}, func() *functionLookupValue { return &functionLookupValue{api: api} })
	p := functionLookupPlan(t, e)
	_, err := e.ApplyPlan(t.Context(), p)
	require.NoError(t, err)
	requireLayerReads(t, a, 1)
	e.Inputs["generation"] = "second"
	p = functionLookupPlan(t, e)
	require.Equal(t, runtime.DecisionReplace,
		functionLookupStep(t, p, "resource.producer").Decision)
	require.Nil(t, functionLookupStep(t, p, "data-source.lookup").ObservedOutputs)
	requireLayerReads(t, a, 0)
	_, err = e.ApplyPlan(t.Context(), p)
	require.NoError(t, err)
	requireLayerReads(t, a, 1)
}

func layerLookupExpected() map[string]any {
	base := "arn:aws:lambda:us-east-1:123456789012:layer:remote"
	return map[string]any{
		"layer-version-arn": base + ":2", "layer-arn": base, "layer-name": "remote",
		"version": int64(2), "description": "initial", "license-info": "", "created-date": "",
		"compatible-architectures": []any{"arm64"},
		"compatible-runtimes":      []any{"java25", "python3.12"},
		"content": map[string]any{"code-sha256": "hash", "code-size": int64(1 << 40),
			"signing-job-arn": "", "signing-profile-version-arn": ""},
	}
}

func TestLayerLookupNativeSavedNoOpAndChangedOutputs(t *testing.T) {
	a := newLayerLookupEndpoint(t)
	e := layerLookupExecutor(t, "runtime", a)
	p := functionLookupPlan(t, e)
	require.Equal(t, runtime.DecisionRead, functionLookupStep(t, p, "data-source.lookup").Decision)
	require.Equal(t, layerLookupExpected(),
		functionLookupStep(t, p, "data-source.lookup").ObservedOutputs)
	_, err := e.ApplyPlan(t.Context(), p)
	require.NoError(t, err)
	requireLayerReads(t, a, 2)
	a.mu.Lock()
	a.reverse = true
	a.mu.Unlock()
	p = functionLookupPlan(t, e)
	require.Equal(t, runtime.DecisionNoOp, functionLookupStep(t, p, "resource.consumer").Decision)
	_, err = e.ApplyPlan(t.Context(), p)
	require.NoError(t, err)
	requireLayerReads(t, a, 2)
	e.Inputs["name"] = nil
	_, err = e.Plan(t.Context())
	require.ErrorContains(t, err, "data-source.lookup: schema: constraints[0] (predicate)")
	requireLayerReads(t, a, 0)
	e.Inputs["name"] = "selector"
	p = functionLookupPlan(t, e)
	requireLayerReads(t, a, 1)
	e.Inputs["name"] = nil
	_, err = e.ApplyPlan(t.Context(), p)
	require.ErrorContains(t, err, "data-source.lookup: schema: constraints[0] (predicate)")
	requireLayerReads(t, a, 0)
	e.Inputs["name"] = "selector"
	e.Inputs["runtime"] = "BAD"
	_, err = e.ApplyPlan(t.Context(), p)
	require.ErrorContains(t, err, "data-source.lookup: schema: constraints[5] (predicate)")
	requireLayerReads(t, a, 0)
	e.Inputs["runtime"] = nil
	a.mu.Lock()
	a.description = "changed"
	a.mu.Unlock()
	_, err = e.ApplyPlan(t.Context(), p)
	require.ErrorContains(t, err, "data source data-source.lookup changed since the plan was computed")
	requireLayerReads(t, a, 1)
}

func TestLayerLookupNativeConflicts(t *testing.T) {
	for _, fixture := range []string{"runtime", "deferred"} {
		for _, filter := range []string{"runtime", "architecture", "version"} {
			for _, arn := range []bool{false, true} {
				if !arn && filter == "version" {
					continue
				}
				t.Run(fmt.Sprint(fixture, filter, arn), func(t *testing.T) {
					a := newLayerLookupEndpoint(t)
					e := layerLookupExecutor(t, fixture, a)
					rule := 3
					if arn {
						e.Inputs["name"] = nil
						e.Inputs["arn"] = "arn:aws:s3:::bucket"
						rule = 2
					} else {
						e.Inputs["version"] = int64(0)
					}
					value := any("python3.12")
					if filter == "architecture" {
						value = "arm64"
					}
					if filter == "version" {
						value = int64(0)
					}
					e.Inputs[filter] = value
					var err error
					if fixture == "deferred" {
						p := functionLookupPlan(t, e)
						requireLayerReads(t, a, 0)
						_, err = e.ApplyPlan(t.Context(), p)
					} else {
						_, err = e.Plan(t.Context())
					}
					require.ErrorContains(t, err,
						fmt.Sprintf("data-source.lookup: schema: constraints[%d]", rule))
					requireLayerReads(t, a, 0)
				})
			}
		}
	}
}

func TestLayerLookupNativeEvaluatedAndDeferredRules(t *testing.T) {
	bad := []struct {
		field string
		value any
		rule  int
	}{
		{"name", nil, 0}, {"name", "", 0}, {"arn", "", 1},
		{"arn", "arn:aws:s3:::bucket", 1},
		{"architecture", "ARM64", 4}, {"architecture", "", 4},
		{"runtime", "Python3.12", 5}, {"runtime", "", 5},
	}
	for _, fixture := range []string{"runtime", "deferred"} {
		for _, tt := range bad {
			t.Run(fmt.Sprint(fixture, tt.field, tt.value), func(t *testing.T) {
				a := newLayerLookupEndpoint(t)
				e := layerLookupExecutor(t, fixture, a)
				e.Inputs[tt.field] = tt.value
				var err error
				if fixture == "deferred" {
					p := functionLookupPlan(t, e)
					require.Nil(t, functionLookupStep(t, p, "data-source.lookup").ObservedOutputs)
					requireLayerReads(t, a, 0)
					_, err = e.ApplyPlan(t.Context(), p)
				} else {
					_, err = e.Plan(t.Context())
				}
				require.ErrorContains(t, err,
					fmt.Sprintf("data-source.lookup: schema: constraints[%d]", tt.rule))
				requireLayerReads(t, a, 0)
			})
		}
	}
	for _, fixture := range []string{"deferred", "dependent"} {
		t.Run(fixture, func(t *testing.T) {
			a := newLayerLookupEndpoint(t)
			e := layerLookupExecutor(t, fixture, a)
			p := functionLookupPlan(t, e)
			require.Nil(t, functionLookupStep(t, p, "data-source.lookup").ObservedOutputs)
			requireLayerReads(t, a, 0)
			_, err := e.ApplyPlan(t.Context(), p)
			require.NoError(t, err)
			requireLayerReads(t, a, 1)
			if fixture == "dependent" {
				e.Inputs["name"] = "selector"
				p = functionLookupPlan(t, e)
				require.Equal(t, runtime.DecisionNoOp,
					functionLookupStep(t, p, "resource.producer").Decision)
				requireLayerReads(t, a, 1)
			}
			snapshot, err := e.Store.Current()
			require.NoError(t, err)
			snapshot.Find("data-source.lookup").Inputs = map[string]any{"layer-name": nil}
			revision, err := e.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, e.Store.SetCurrent(revision))
			e.Destroy = true
			e.Inputs["name"] = nil
			p = functionLookupPlan(t, e)
			_, err = e.ApplyPlan(t.Context(), p)
			require.NoError(t, err)
			requireLayerReads(t, a, 0)
			snapshot, err = e.Store.Current()
			require.NoError(t, err)
			require.Empty(t, snapshot.Entries)
		})
	}
}
