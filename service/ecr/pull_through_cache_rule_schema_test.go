package ecr

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/e2etest"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/stretchr/testify/require"
)

func TestPullCacheCompile(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/pull-cache-compile",
		e2etest.WithSourceDirectory("modules", modules))
}
func TestPullCacheCompiledCLI(t *testing.T) {
	module, core := libraryModuleRoot(t), unobinModuleRoot(t)
	out := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: "testdata/ub/pull-cache-runtime/cli", OutDir: out, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	api := pullCacheEndpoint(t)
	config, err := os.ReadFile("testdata/ub/pull-cache-runtime/cli/config.ub")
	require.NoError(t, err)
	config = []byte(strings.ReplaceAll(string(config), "ENDPOINT", api.url))
	configPath := filepath.Join(out, "config.ub")
	require.NoError(t, os.WriteFile(configPath, config, 0o600))
	planPath := filepath.Join(out, "saved.plan")
	run := func(args ...string) []byte {
		command := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		command.Dir = out
		output, err := command.CombinedOutput()
		require.NoError(t, err, string(output))
		return output
	}
	open := func() *runtime.PlanFile {
		encoded, err := os.ReadFile(planPath)
		require.NoError(t, err)
		saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionCreate, pullCacheStep(t, open()).Decision)
	require.Equal(t, map[string]any{"ecr-repository-prefix": "cache",
		"upstream-registry-url": "public.ecr.aws", "upstream-repository-prefix": nil,
		"credential-arn": "arn:aws::::credential", "custom-role-arn": "arn:aws::::role"},
		pullCacheStep(t, open()).Inputs)
	require.Empty(t, api.mutations())
	run("apply", planPath)
	require.Equal(t, []pullCacheCall{pullCacheCreate("us-east-1")}, api.mutations())
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionNoOp, pullCacheStep(t, open()).Decision)
	run("apply", planPath)
	require.Empty(t, api.mutations())
	invalid := strings.ReplaceAll(string(config), "'cache'", "'INVALID'")
	require.NotEqual(t, string(config), invalid)
	require.NoError(t, os.WriteFile(configPath, []byte(invalid), 0o600))
	command := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
		"--allow-version-mismatch")
	command.Dir = out
	output, err := command.CombinedOutput()
	require.Error(t, err, string(output))
	require.Contains(t, string(output), "resource.cache")
	require.Contains(t, string(output), "constraints[")
	require.Contains(t, string(output), "repository prefix syntax")
	require.Empty(t, api.mutations())
}

func TestPullCacheScenarioCompiledPlan(t *testing.T) {
	module, core := libraryModuleRoot(t), unobinModuleRoot(t)
	out := t.TempDir()
	scenario := "../../tests/integration/scenarios/ecr-pull-through-cache-rule"
	result, err := compile.RunResult(compile.Options{
		FactoryPath: scenario, OutDir: out, Build: true, GoVersion: "1.26.2", CLIVersion: "v0.13.0",
		ReplaceUnobin: core.Dir, ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	config, err := os.ReadFile(filepath.Join(scenario, "config.ub"))
	require.NoError(t, err)
	path := filepath.Join(out, "config.ub")
	require.NoError(t, os.WriteFile(path, config, 0o600))
	command := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", path,
		"--out", filepath.Join(out, "scenario.plan"), "--allow-version-mismatch")
	command.Dir = out
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
	encoded, err := os.ReadFile(filepath.Join(out, "scenario.plan"))
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	require.Equal(t, runtime.DecisionCreate, pullCacheStep(t, saved).Decision)
	require.Equal(t, "unobin-it-cache", pullCacheStep(t, saved).Inputs["ecr-repository-prefix"])
}
