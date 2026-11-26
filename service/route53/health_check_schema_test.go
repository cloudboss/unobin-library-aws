package route53

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/e2etest"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHealthCheckCompile(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/health-check-compile",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestHealthCheckCompiledCLIPlan(t *testing.T) {
	module, unobin := libraryModuleRoot(t), unobinModuleRoot(t)
	for _, fixture := range []string{"testdata/ub/health-check-compile/valid/factory.ub",
		"../../tests/integration/scenarios/route53-health-check/factory.ub"} {
		t.Run(filepath.Base(filepath.Dir(fixture)), func(t *testing.T) {
			out := t.TempDir()
			result, err := compile.RunResult(compile.Options{
				FactoryPath: fixture, OutDir: out, Build: true,
				GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: unobin.Dir,
				ReplaceGoModules: map[string]string{module.Path: module.Dir},
				NewResolver: func(directory string) (resolve.Resolver, error) {
					return resolve.NewLocalResolver(directory), nil
				}, Stdout: io.Discard, Stderr: io.Discard,
			})
			require.NoError(t, err)
			if filepath.Base(filepath.Dir(fixture)) != "valid" {
				return
			}
			config, err := os.ReadFile("testdata/ub/health-check-compile/valid/config.ub")
			require.NoError(t, err)
			configPath := filepath.Join(out, "config.ub")
			require.NoError(t, os.WriteFile(configPath, config, 0o600))
			planPath := filepath.Join(out, "saved.plan")
			command := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
				"--out", planPath, "--allow-version-mismatch")
			command.Dir = out
			output, err := command.CombinedOutput()
			require.NoError(t, err, string(output))
			encoded, err := os.ReadFile(planPath)
			require.NoError(t, err)
			plan, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
				return encrypters.Noop{}, nil
			})
			require.NoError(t, err)
			step := healthCheckStep(t, plan)
			assert.Equal(t, runtime.DecisionCreate, step.Decision)
			assert.Equal(t, "HTTPS", step.Inputs["type"])
			assert.Equal(t, "/ready?a=1&b=2", step.Inputs["resource-path"])
			assert.Empty(t, step.SensitiveInputs)
			assert.Empty(t, step.SensitiveOutputs)
		})
	}
}
