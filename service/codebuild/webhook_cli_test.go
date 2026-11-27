package codebuild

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

func TestWebhookCompiledCLI(t *testing.T) {
	c := newWebhookCloud(t)
	module, unobin := moduleRoot(t), moduleRoot(t, "github.com/cloudboss/unobin")
	out := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: "testdata/ub/webhook/compiled/factory.ub", OutDir: out,
		Build: true, GoVersion: "1.26.2", CLIVersion: "v0.13.0",
		ReplaceUnobin: unobin.Dir, ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(dir string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(dir), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	source, err := os.ReadFile("testdata/ub/webhook/evaluated/config.ub")
	require.NoError(t, err)
	config := filepath.Join(out, "config.ub")
	require.NoError(t, os.WriteFile(config,
		[]byte(strings.ReplaceAll(string(source), "ENDPOINT", c.endpoint)), 0o600))
	planPath := filepath.Join(out, "saved.plan")
	command := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = out
		return cmd.CombinedOutput()
	}
	plan := func() *runtime.PlanFile {
		output, err := command("plan", "-c", config, "-o", planPath, "--allow-version-mismatch")
		require.NoError(t, err, string(output))
		encoded, err := os.ReadFile(planPath)
		require.NoError(t, err)
		saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	first := plan()
	assert.Equal(t, runtime.DecisionCreate, webhookStep(t, first).Decision)
	output, err := command("apply", planPath)
	require.NoError(t, err, string(output))
	saved := plan()
	assert.Equal(t, runtime.DecisionNoOp, webhookStep(t, saved).Decision)
	c.take()
	body, err := json.Marshal(saved)
	require.NoError(t, err)
	output, err = command("output", "-c", config, "--format", "json")
	require.NoError(t, err, string(output))
	assert.NotContains(t, string(output), "retained-secret")
	assert.Contains(t, string(output), "sensitive")
	assert.Equal(t, []string{"secret"}, webhookStep(t, saved).SensitiveOutputs)
	for _, tc := range []struct {
		field   string
		invalid any
		message string
	}{
		{"project-name", nil, "required but is null"},
		{"build-type", "build", "build-type must be a supported webhook build type"},
		{"filter-groups", []any{[]any{map[string]any{"type": "EVENT", "pattern": nil}}},
			"required but is null"},
		{"pull-request-build-policy", map[string]any{"requires-comment-approval": nil},
			"required but is null"},
		{"scope-configuration", map[string]any{"name": nil, "scope": "GITHUB_GLOBAL"},
			"required but is null"},
	} {
		require.NoError(t, json.Unmarshal(body, &saved))
		saved.Inputs["value"].(map[string]any)[tc.field] = tc.invalid
		for i := range saved.Steps {
			if saved.Steps[i].Address == "resource.webhook" {
				saved.Steps[i].Inputs[tc.field] = tc.invalid
			}
		}
		changed, err := json.Marshal(saved)
		require.NoError(t, err)
		encoded, err := state.Seal(changed, state.PayloadTypePlan, encrypters.Noop{})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(planPath, encoded, 0o600))
		output, err = command("apply", planPath)
		require.Error(t, err)
		assert.Contains(t, string(output), "resource.webhook:")
		assert.Contains(t, string(output), tc.message)
		assert.Empty(t, c.take())
	}
}
