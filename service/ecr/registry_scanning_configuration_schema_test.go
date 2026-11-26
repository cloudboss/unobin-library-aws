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

func TestScanningConfigurationCompile(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/scanning-compile",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestScanningCompiledCLIPlan(t *testing.T) {
	module, core := libraryModuleRoot(t), unobinModuleRoot(t)
	out := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: "testdata/ub/scanning-runtime/evaluated", OutDir: out, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		},
		Stdout: io.Discard, Stderr: io.Discard})
	require.NoError(t, err)
	api := scanningEndpoint(t)
	config, err := os.ReadFile("testdata/ub/scanning-runtime/evaluated/config.ub")
	require.NoError(t, err)
	configPath, planPath := filepath.Join(out, "config.ub"), filepath.Join(out, "saved.plan")
	config = []byte(strings.ReplaceAll(string(config), "ENDPOINT", api.url))
	require.NoError(t, os.WriteFile(configPath, config, 0o600))
	run := func(args ...string) []byte {
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = out
		output, err := cmd.CombinedOutput()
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
	saved := open()
	require.Equal(t, runtime.DecisionCreate, scanningStep(t, saved).Decision)
	require.Equal(t, map[string]any{"scan-type": "ENHANCED", "rules": scanningConfiguration(
		"ENHANCED", true)["rules"]}, scanningStep(t, saved).Inputs)
	require.Empty(t, api.takeCalls())
	run("apply", planPath)
	require.Equal(t, []scanningCall{scanningPut("ENHANCED", true, "us-east-1")}, api.mutations())
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionNoOp, scanningStep(t, open()).Decision)
	run("apply", planPath)
	require.Empty(t, api.mutations())
	invalid := strings.ReplaceAll(string(config), "ENHANCED", "enhanced")
	require.NoError(t, os.WriteFile(configPath, []byte(invalid), 0o600))
	cmd := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
		"--allow-version-mismatch")
	cmd.Dir = out
	output, err := cmd.CombinedOutput()
	require.Error(t, err, string(output))
	require.Contains(t, string(output), "resource.scanning")
	require.Contains(t, string(output), "constraints[")
	require.Contains(t, string(output), "scan-type must be BASIC or ENHANCED")
	require.Empty(t, api.mutations())
	missing := strings.ReplaceAll(string(config), "scan-type: 'ENHANCED'", "")
	require.NoError(t, os.WriteFile(configPath, []byte(missing), 0o600))
	cmd = exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
		"--allow-version-mismatch")
	cmd.Dir = out
	output, err = cmd.CombinedOutput()
	require.Error(t, err, string(output))
	require.Contains(t, string(output), "scan-type")
	require.Empty(t, api.mutations())
}
