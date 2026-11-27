package lambda

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/stretchr/testify/require"
)

func TestLayerLookupCompiledSavedPlan(t *testing.T) {
	a := newLayerLookupEndpoint(t)
	build := t.TempDir()
	options := functionLookupCompileOptions(t, "testdata/ub/layer-lookup/cli", build)
	options.StackName, options.Build, options.Version = "layer-lookup", true, "v0.0.0"
	result, err := compile.RunResult(options)
	require.NoError(t, err)
	writeStack := func(name string) {
		t.Helper()
		body, err := os.ReadFile(filepath.Join("testdata/ub/layer-lookup/cli", name+".ub"))
		require.NoError(t, err)
		body = []byte(strings.ReplaceAll(strings.ReplaceAll(string(body),
			"__ENDPOINT__", a.endpoint), "__REVISION__", result.ContentRevision))
		require.NoError(t, os.WriteFile(filepath.Join(build, "config.ub"), body, 0o600))
	}
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = build
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	writeStack("valid")
	output, err := run("plan", "-c", "config.ub", "-o", "saved.ubp")
	require.NoError(t, err, output)
	body, err := os.ReadFile(filepath.Join(build, "saved.ubp"))
	require.NoError(t, err)
	p, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	require.Equal(t, layerLookupExpected(),
		functionLookupStep(t, p, "data-source.lookup").ObservedOutputs)
	requireLayerReads(t, a, 1)
	output, err = run("apply", "saved.ubp")
	require.NoError(t, err, output)
	requireLayerReads(t, a, 1)
	for _, bad := range []string{"null", "conflict"} {
		writeStack(bad)
		output, err = run("plan", "-c", "config.ub", "-o", "invalid.ubp")
		require.Error(t, err)
		require.Contains(t, output, "data-source.lookup")
		require.Contains(t, output, "constraints[")
		requireLayerReads(t, a, 0)
	}
	writeStack("valid")
	output, err = run("plan", "-c", "config.ub", "-o", "saved.ubp")
	require.NoError(t, err, output)
	requireLayerReads(t, a, 1)
	a.mu.Lock()
	a.description = "changed"
	a.mu.Unlock()
	output, err = run("apply", "saved.ubp")
	require.Error(t, err)
	require.Contains(t, output, "data source data-source.lookup changed since the plan was computed")
	requireLayerReads(t, a, 1)
}

func TestLayerLookupIntegrationFactory(t *testing.T) {
	module := libraryModuleRoot(t)
	source := filepath.Join(module.Dir, "tests/integration/scenarios/lambda-layer-version-lookup")
	factory := t.TempDir()
	body, err := os.ReadFile(filepath.Join(source, "factory.ub"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(factory, "factory.ub"), body, 0o600))
	prepare := exec.CommandContext(t.Context(), "go", "run", "./prepare")
	prepare.Dir = source
	prepare.Env = append(os.Environ(), "SCENARIO_DIR="+factory)
	output, err := prepare.CombinedOutput()
	require.NoError(t, err, string(output))
	options := functionLookupCompileOptions(t, factory, t.TempDir())
	options.StackName = "lambda-layer-version-lookup"
	_, err = compile.RunResult(options)
	require.NoError(t, err)
}
