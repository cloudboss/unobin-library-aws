package ec2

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

func TestVpcAttributesCompileInputsAndOutputs(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/vpc-attributes/compile",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestVpcAttributesCompiledCLIPlanAndApply(t *testing.T) {
	module, unobin := libraryModuleRoot(t), unobinModuleRoot(t)
	for _, fixture := range []string{"valid", "omitted", "scenario"} {
		t.Run(fixture, func(t *testing.T) {
			path := filepath.Join("testdata/ub/vpc-attributes/compile", fixture, "factory.ub")
			if fixture == "scenario" {
				path = "../../tests/integration/scenarios/ec2-vpc/factory.ub"
			}
			out := t.TempDir()
			result, err := compile.RunResult(compile.Options{
				FactoryPath: path, OutDir: out, Build: true, GoVersion: "1.26.2", CLIVersion: "v0.13.0",
				ReplaceUnobin: unobin.Dir, ReplaceGoModules: map[string]string{module.Path: module.Dir},
				NewResolver: func(directory string) (resolve.Resolver, error) {
					return resolve.NewLocalResolver(directory), nil
				}, Stdout: io.Discard, Stderr: io.Discard,
			})
			require.NoError(t, err)
			if fixture == "scenario" {
				return
			}
			cloud := &vpcAttributeCloud{}
			endpoint := cloud.endpoint(t)
			vpcAttributeInputs(t, endpoint)
			t.Setenv("AWS_ENDPOINT_URL", endpoint)
			t.Setenv("AWS_REGION", "us-east-1")
			config, err := os.ReadFile("testdata/ub/vpc-attributes/cli-config.ub")
			require.NoError(t, err)
			configPath := filepath.Join(out, "config.ub")
			require.NoError(t, os.WriteFile(configPath, config, 0o600))
			run := func(args ...string) {
				cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
				cmd.Dir = out
				output, err := cmd.CombinedOutput()
				require.NoError(t, err, string(output))
			}
			for _, decision := range []runtime.Decision{runtime.DecisionCreate, runtime.DecisionNoOp} {
				planPath := filepath.Join(out, "saved.plan")
				run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
				encoded, err := os.ReadFile(planPath)
				require.NoError(t, err)
				plan, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
					return encrypters.Noop{}, nil
				})
				require.NoError(t, err)
				step := peeringRuntimeStep(t, plan)
				assert.Equal(t, decision, step.Decision)
				assert.Equal(t, fixture == "omitted", step.Inputs["enable-dns-support"])
				assert.Empty(t, step.ReplacementReasons)
				run("apply", planPath)
			}
			assert.True(t, cloud.exists)
			assert.Equal(t, map[string]bool{"enableDnsHostnames": fixture == "valid",
				"enableDnsSupport":                 fixture == "omitted",
				"enableNetworkAddressUsageMetrics": fixture == "valid"},
				cloud.values)
			planPath := filepath.Join(out, "destroy.plan")
			run("plan", "--destroy", "--config", configPath, "--out", planPath,
				"--allow-version-mismatch")
			run("apply", planPath)
			assert.False(t, cloud.exists)
		})
	}
}
