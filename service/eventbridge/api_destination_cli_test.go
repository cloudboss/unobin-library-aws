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

func TestApiDestinationCompiledCLI(t *testing.T) {
	endpoint, api := destinationEndpoint(t)
	module, dep := libraryModuleRoot(t), unobinModuleRoot(t)
	build := t.TempDir()
	options := compile.Options{
		FactoryPath: "testdata/ub/api-destination/cli/factory.ub", OutDir: build, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.2-a.1", ReplaceUnobin: dep.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(dir string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(dir), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	}
	result, err := compile.RunResult(options)
	require.NoError(t, err)
	source, err := os.ReadFile("testdata/ub/api-destination/cli/config.ub")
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
		encoded, err := os.ReadFile(filepath.Join(build, "saved.ubp"))
		require.NoError(t, err)
		saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	created := plan()
	assert.Equal(t, runtime.DecisionCreate, destinationStep(t, created).Decision)
	assert.Equal(t, int64(300), destinationStep(t, created).Inputs["invocation-rate-limit-per-second"])
	assert.Empty(t, destinationStep(t, created).SensitiveInputs)
	assert.Empty(t, destinationStep(t, created).SensitiveOutputs)
	output, err := run("apply", "saved.ubp")
	require.NoError(t, err, string(output))
	assert.Equal(t, []busPolicyRequest{destinationCall("CreateApiDestination", "cli")},
		api.mutations())
	output, err = run("output", "-c", "config.ub")
	require.NoError(t, err, string(output))
	assert.Contains(t, string(output), "arn:aws:events:us-east-1:123456789012:api-destination/cli")
	unchanged := plan()
	require.Equal(t, runtime.DecisionNoOp, destinationStep(t, unchanged).Decision)
	api.mutations()
	output, err = run("apply", "saved.ubp")
	require.NoError(t, err, string(output))
	assert.Empty(t, api.mutations())
	unchanged = plan()
	api.mutations()
	invalidName := strings.Repeat("x", 65)
	unchanged.Inputs["name"] = invalidName
	destinationStep(t, unchanged).Inputs["name"] = invalidName
	body, err := json.Marshal(unchanged)
	require.NoError(t, err)
	sealed, err := state.Seal(body, state.PayloadTypePlan, encrypters.Noop{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(build, "invalid.ubp"), sealed, 0o600))
	output, err = run("apply", "invalid.ubp")
	require.Error(t, err)
	assert.Contains(t, string(output), "resource.destination: schema: constraints[")
	assert.Contains(t, string(output), "name must be 1-64 bytes")
	assert.Empty(t, api.mutations())
	output, err = run("plan", "--destroy", "-c", "config.ub", "-o", "destroy.ubp",
		"--allow-version-mismatch")
	require.NoError(t, err, string(output))
	output, err = run("apply", "destroy.ubp")
	require.NoError(t, err, string(output))
	assert.Equal(t, []busPolicyRequest{{"DeleteApiDestination", map[string]any{"Name": "cli"}}},
		api.mutations())
	options.FactoryPath = "../../tests/integration/scenarios/eventbridge-api-destination/factory.ub"
	options.OutDir, options.Build = t.TempDir(), false
	_, err = compile.RunResult(options)
	require.NoError(t, err)
}
