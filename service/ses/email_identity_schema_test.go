package ses

import (
	"encoding/json"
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
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/stretchr/testify/require"
)

func TestEmailIdentityCompile(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(moduleRoot(t,
		"github.com/cloudboss/unobin-library-aws").Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/compile",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestEmailCompiledCLIPlan(t *testing.T) {
	module := moduleRoot(t, "github.com/cloudboss/unobin-library-aws")
	core := moduleRoot(t, "github.com/cloudboss/unobin")
	out := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: "testdata/ub/runtime/cli", OutDir: out, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	api := emailEndpoint(t)
	configPath := filepath.Join(out, "config.ub")
	config, err := os.ReadFile("testdata/ub/runtime/cli/config.ub")
	require.NoError(t, err)
	config = []byte(strings.ReplaceAll(string(config), "ENDPOINT", api.url))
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
	require.Equal(t, runtime.DecisionCreate, emailStep(t, open()).Decision)
	require.Empty(t, api.takeCalls())
	run("apply", planPath)
	require.Equal(t, []emailCall{{"VerifyEmailIdentity", "a@example.test", "us-east-1"}},
		api.mutations())
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionNoOp, emailStep(t, open()).Decision)
	run("apply", planPath)
	require.Empty(t, api.mutations())
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionNoOp, emailStep(t, open()).Decision)
	require.Empty(t, api.mutations())
	invalid := strings.ReplaceAll(string(config), "'a@example.test.'", "null")
	require.NoError(t, os.WriteFile(configPath, []byte(invalid), 0o600))
	command := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
		"--allow-version-mismatch")
	command.Dir = out
	output, err := command.CombinedOutput()
	require.Error(t, err, string(output))
	require.Contains(t, string(output), `input "email": required but is null`)
	require.Empty(t, api.mutations())
	// A saved envelope's changed desired input must also fail before any mutation.
	saved := open()
	saved.Inputs["email"] = nil
	body, err := json.Marshal(saved)
	require.NoError(t, err)
	encoded, err := state.Seal(body, state.PayloadTypePlan, encrypters.Noop{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(planPath, encoded, 0o600))
	command = exec.CommandContext(t.Context(), result.BinaryPath, "apply", planPath)
	command.Dir = out
	output, err = command.CombinedOutput()
	require.Error(t, err, string(output))
	require.Contains(t, string(output), `resource.identity: field "email": required but is null`)
	require.Empty(t, api.mutations())
}

func TestEmailCompiledScenarioPlan(t *testing.T) {
	module := moduleRoot(t, "github.com/cloudboss/unobin-library-aws")
	core := moduleRoot(t, "github.com/cloudboss/unobin")
	out := t.TempDir()
	scenario := "../../tests/integration/scenarios/ses-email-identity"
	result, err := compile.RunResult(compile.Options{
		FactoryPath: scenario, OutDir: out, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	config, err := os.ReadFile(filepath.Join(scenario, "config.ub"))
	require.NoError(t, err)
	configPath := filepath.Join(out, "config.ub")
	require.NoError(t, os.WriteFile(configPath, config, 0o600))
	planPath := filepath.Join(out, "scenario.plan")
	command := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
		"--out", planPath, "--allow-version-mismatch")
	command.Dir = out
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
	encoded, err := os.ReadFile(planPath)
	require.NoError(t, err)
	saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	require.Equal(t, runtime.DecisionCreate, emailStep(t, saved).Decision)
	require.Equal(t, map[string]any{"email": "unobin-ses-initial@example.test."},
		emailStep(t, saved).Inputs)
}
