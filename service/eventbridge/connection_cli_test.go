package eventbridge

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnectionCompiledCLI(t *testing.T) {
	endpoint, api := connectionEndpoint(t)
	module, dep := libraryModuleRoot(t), unobinModuleRoot(t)
	build := t.TempDir()
	options := compile.Options{
		FactoryPath: "testdata/ub/connection/cli/factory.ub", OutDir: build, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: dep.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(dir string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(dir), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	}
	result, err := compile.RunResult(options)
	require.NoError(t, err)
	source, err := os.ReadFile("testdata/ub/connection/cli/config.ub")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(build, "config.ub"),
		[]byte(strings.ReplaceAll(string(source), "__ENDPOINT__", endpoint)), 0o600))
	run := func(args ...string) ([]byte, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = build
		return cmd.CombinedOutput()
	}
	plan := func() *runtime.PlanFile {
		t.Helper()
		output, err := run("plan", "-c", "config.ub", "-o", "saved.ubp", "--allow-version-mismatch")
		require.NoError(t, err, string(output))
		assert.NotContains(t, string(output), "secret-marker")
		encoded, err := os.ReadFile(filepath.Join(build, "saved.ubp"))
		require.NoError(t, err)
		saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	created := plan()
	assert.Equal(t, runtime.DecisionCreate, connectionStep(t, created).Decision)
	assert.Equal(t, []string{"auth-parameters"}, connectionStep(t, created).SensitiveInputs)
	assert.Equal(t, []string{"auth-parameters"}, connectionStep(t, created).SensitiveOutputs)
	output, err := run("apply", "saved.ubp")
	require.NoError(t, err, string(output))
	assert.Contains(t, string(output), "password: <sensitive>")
	assert.NotContains(t, string(output), "secret-marker")
	assert.Equal(t, []busPolicyRequest{connectionCall("CreateConnection", "cli", "user",
		"secret-marker")},
		api.mutations())
	output, err = run("output", "-c", "config.ub")
	require.NoError(t, err, string(output))
	assert.Contains(t, string(output), "auth: <sensitive>")
	assert.Contains(t, string(output), "password: <sensitive>")
	assert.NotContains(t, string(output), "secret-marker")
	unchanged := plan()
	require.Equal(t, runtime.DecisionNoOp, connectionStep(t, unchanged).Decision)
	api.mutations()
	output, err = run("apply", "saved.ubp")
	require.NoError(t, err, string(output))
	assert.Empty(t, api.mutations())
	unchanged = plan()
	api.mutations()
	invalidName := strings.Repeat("x", 65)
	unchanged.Inputs["name"] = invalidName
	connectionStep(t, unchanged).Inputs["name"] = invalidName
	body, err := json.Marshal(unchanged)
	require.NoError(t, err)
	sealed, err := state.Seal(body, state.PayloadTypePlan, encrypters.Noop{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(build, "invalid.ubp"), sealed, 0o600))
	output, err = run("apply", "invalid.ubp")
	require.Error(t, err)
	assert.Contains(t, string(output), "resource.connection: schema: constraints[")
	assert.Contains(t, string(output), "name must be 1-64 bytes")
	assert.NotContains(t, string(output), "secret-marker")
	assert.Empty(t, api.mutations())
	output, err = run("plan", "--destroy", "-c", "config.ub", "-o", "destroy.ubp",
		"--allow-version-mismatch")
	require.NoError(t, err, string(output))
	output, err = run("apply", "destroy.ubp")
	require.NoError(t, err, string(output))
	assert.Equal(t, []busPolicyRequest{{"DeleteConnection", map[string]any{"Name": "cli"}}},
		api.mutations())
	options.FactoryPath = "../../tests/integration/scenarios/eventbridge-connection/factory.ub"
	options.OutDir, options.Build = t.TempDir(), false
	_, err = compile.RunResult(options)
	require.NoError(t, err)
}
