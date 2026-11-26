package secretsmanager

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

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestSecretPolicyCompile(t *testing.T) {
	modules := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(modules, "local"), 0o700))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(modules, "local", "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/secret-policy-compile",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestSecretPolicyExtractedNullRules(t *testing.T) {
	schema := readLibrarySchema(t).Resources["secret-policy"]
	for _, field := range []string{"secret-arn", "policy"} {
		values := map[string]any{"secret-arn": "", "policy": ""}
		values[field] = nil
		failures := testutil.CheckConstraints(t, schema, values)
		require.Contains(t, strings.Join(failures, "\n"), field+" is required")
	}
	require.Empty(t, testutil.CheckConstraints(t, schema,
		map[string]any{"secret-arn": "", "policy": ""}))
}

func TestSecretPolicyCompiledCLIPlans(t *testing.T) {
	module, core := libraryModuleRoot(t), unobinModuleRoot(t)
	directory := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: "testdata/ub/secret-policy-runtime/evaluated", OutDir: directory, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(dir string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(dir), nil
		},
		Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	api := policyEndpoint(t)
	config, err := os.ReadFile("testdata/ub/secret-policy-runtime/evaluated/config.ub")
	require.NoError(t, err)
	config = []byte(strings.ReplaceAll(string(config), "ENDPOINT", api.url))
	configPath := filepath.Join(directory, "config.ub")
	require.NoError(t, os.WriteFile(configPath, config, 0o600))
	planPath := filepath.Join(directory, "saved.plan")
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = directory
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, string(output))
		return output
	}
	openPlan := func() *runtime.PlanFile {
		t.Helper()
		encoded, err := os.ReadFile(planPath)
		require.NoError(t, err)
		saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	plan := openPlan()
	require.Equal(t, runtime.DecisionCreate, policyStep(t, plan).Decision)
	require.Equal(t, map[string]any{"secret-arn": policyTestARN, "policy": "{}",
		"block-public-policy": nil}, policyStep(t, plan).Inputs)
	require.Empty(t, api.takeCalls())
	run("apply", planPath)
	require.Equal(t, []policyCall{policyPut(policyTestARN, "{}", nil)}, api.mutations())
	run("plan", "--config", configPath, "--out", planPath, "--allow-version-mismatch")
	require.Equal(t, runtime.DecisionNoOp, policyStep(t, openPlan()).Decision)
	run("apply", planPath)
	require.Empty(t, api.mutations())
	for _, tc := range []struct{ from, to, diagnostic string }{
		{"'{}'", "'{'", "policy must contain"},
		{"'{}'", "null", "required but is null"},
		{"'" + policyTestARN + "'", "'INVALID'", "secret-arn must be"},
		{"'" + policyTestARN + "'", "null", "required but is null"},
	} {
		invalid := strings.ReplaceAll(string(config), tc.from, tc.to)
		require.NotEqual(t, string(config), invalid)
		require.NoError(t, os.WriteFile(configPath, []byte(invalid), 0o600))
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "--config", configPath,
			"--allow-version-mismatch")
		cmd.Dir = directory
		output, err := cmd.CombinedOutput()
		require.Error(t, err, string(output))
		if tc.to != "null" {
			require.Contains(t, string(output), "resource.policy")
		}
		require.Contains(t, string(output), tc.diagnostic)
		require.Empty(t, api.mutations())
	}
}

func TestSecretPolicyManagedFactory(t *testing.T) {
	root := t.TempDir()
	scenario := filepath.Join(root, "managed")
	for _, pair := range []struct{ from, to string }{
		{"../../tests/integration/scenarios/secretsmanager/factory.ub", "src/factory.ub"},
		{"../../tests/integration/scenarios/secretsmanager/config.ub", "stacks/config.ub"},
		{"../../tests/integration/scenarios/secretsmanager/config-update.ub", "stacks/update.ub"},
		{"../../tests/integration/scenarios/secretsmanager/config-policy-removed.ub",
			"stacks/removed.ub"},
		{"testdata/ub/secret-policy-managed/case.json", "case.json"},
		{"testdata/ub/secret-policy-managed/want/validate.stdout", "want/validate.stdout"},
		{"testdata/ub/secret-policy-managed/want/validate.stderr", "want/validate.stderr"},
	} {
		contents, err := os.ReadFile(pair.from)
		require.NoError(t, err)
		target := filepath.Join(scenario, pair.to)
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.WriteFile(target, contents, 0o600))
	}
	module := libraryModuleRoot(t)
	e2etest.RunCompiledCases(t, root, e2etest.WithGoModule(module.Path, module.Dir))
}
