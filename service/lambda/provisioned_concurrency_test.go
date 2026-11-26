package lambda

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/e2etest"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConcurrencySourceCases(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/provisioned-concurrency/source",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestConcurrencyCompiledSavedPlan(t *testing.T) {
	api := concurrencyAPI(t)
	build := t.TempDir()
	options := functionLookupCompileOptions(t, "testdata/ub/provisioned-concurrency/cli", build)
	options.StackName, options.Build, options.Version = "concurrency", true, "v0.0.0"
	result, err := compile.RunResult(options)
	require.NoError(t, err)
	src, err := os.ReadFile("testdata/ub/provisioned-concurrency/cli/config.ub")
	require.NoError(t, err)
	text := strings.ReplaceAll(string(src), "__ENDPOINT__", api.server.URL)
	text = strings.ReplaceAll(text, "__REVISION__", result.ContentRevision)
	require.NoError(t, os.WriteFile(filepath.Join(build, "config.ub"), []byte(text), 0o600))
	run := func(args ...string) {
		t.Helper()
		command := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		command.Dir = build
		out, err := command.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	openPlan := func() *runtime.PlanFile {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(build, "saved.ubp"))
		require.NoError(t, err)
		plan, err := runtime.OpenPlan(raw, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return plan
	}
	run("plan", "-c", "config.ub", "-o", "saved.ubp")
	step := eventInvokePlanStep(t, openPlan().Steps)
	assert.Equal(t, runtime.DecisionCreate, step.Decision)
	assert.Equal(t, map[string]any{"function-name": "fn", "qualifier": "1",
		"provisioned-concurrent-executions": int64(9), "skip-destroy": false}, step.Inputs)
	run("apply", "saved.ubp")
	get, put := concurrencyCall("GET", "fn", "1"), concurrencyCall("PUT", "fn", "1")
	assert.Equal(t, []eventInvokeCall{put, get, get}, api.takeCalls())
	run("plan", "-c", "config.ub", "-o", "saved.ubp")
	assert.Equal(t, runtime.DecisionNoOp, eventInvokePlanStep(t, openPlan().Steps).Decision)
	run("apply", "saved.ubp")
	assert.Equal(t, []eventInvokeCall{get}, api.takeCalls())
	run("plan", "--destroy", "-c", "config.ub", "-o", "saved.ubp")
	run("apply", "saved.ubp")
	assert.Equal(t, []eventInvokeCall{get, get, concurrencyCall("DELETE", "fn", "1")}, api.takeCalls())
}

func TestConcurrencyDefaultAndIntegrationCompile(t *testing.T) {
	options := functionLookupCompileOptions(
		t, "testdata/ub/provisioned-concurrency/default", t.TempDir(),
	)
	_, err := compile.RunResult(options)
	require.NoError(t, err)
	root := libraryModuleRoot(t).Dir
	scenario := filepath.Join(root, "tests/integration/scenarios/lambda-provisioned-concurrency")
	factory := t.TempDir()
	src, err := os.ReadFile(filepath.Join(scenario, "factory.ub"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(factory, "factory.ub"), src, 0o600))
	command := exec.CommandContext(t.Context(), "go", "run", "./prepare")
	command.Dir = scenario
	command.Env = append(os.Environ(), "SCENARIO_DIR="+factory)
	out, err := command.CombinedOutput()
	require.NoError(t, err, string(out))
	options = functionLookupCompileOptions(t, factory, t.TempDir())
	_, err = compile.RunResult(options)
	require.NoError(t, err)
}
