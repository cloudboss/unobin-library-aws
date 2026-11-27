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
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/stretchr/testify/require"
)

func compileSendEmail(t *testing.T, fixture string) (*compile.Result, string) {
	t.Helper()
	module := moduleRoot(t, "github.com/cloudboss/unobin-library-aws")
	core := moduleRoot(t, "github.com/cloudboss/unobin")
	out := t.TempDir()
	result, err := compile.RunResult(compile.Options{
		FactoryPath: fixture, OutDir: out, Build: true,
		GoVersion: "1.26.2", CLIVersion: "v0.13.2-a.1", ReplaceUnobin: core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(directory string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(directory), nil
		}, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	return result, out
}

func TestSendEmailCompiledScenarioPlan(t *testing.T) {
	api := sendEndpoint(t)
	result, out := compileSendEmail(t, "../../tests/integration/scenarios/ses-send-email")
	configSource, err := os.ReadFile("../../tests/integration/scenarios/ses-send-email/config.ub")
	require.NoError(t, err)
	config := filepath.Join(out, "config.ub")
	require.NoError(t, os.WriteFile(config, configSource, 0o600))
	planPath := filepath.Join(out, "scenario.plan")
	command := exec.CommandContext(t.Context(), result.BinaryPath, "plan", "-c", config,
		"-o", planPath, "--allow-version-mismatch")
	command.Dir = out
	output, err := command.CombinedOutput()
	require.NoError(t, err, string(output))
	body, err := os.ReadFile(planPath)
	require.NoError(t, err)
	plan, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	decisions := map[string]runtime.Decision{}
	inputs := map[string]map[string]any{}
	for _, step := range plan.Steps {
		if step.Kind == runtime.NodeResource {
			decisions[step.Address] = step.Decision
			inputs[step.Address] = step.Inputs
		}
	}
	require.Equal(t, map[string]runtime.Decision{
		"resource.sender": runtime.DecisionCreate, "resource.recipient": runtime.DecisionCreate,
	}, decisions)
	require.Equal(t, map[string]map[string]any{
		"resource.sender":    {"email": "unobin-ses-sender@sender.invalid"},
		"resource.recipient": {"email": "unobin-ses-recipient@recipient.invalid"},
	}, inputs)
	require.Equal(t, runtime.DecisionRerun, sendStep(t, plan).Decision)
	require.Equal(t, map[string]any{
		"source": "unobin-ses-sender@sender.invalid", "subject": "applied",
		"text-body": "", "to-addresses": []any{"unobin-ses-recipient@recipient.invalid"},
	}, sendStep(t, plan).Inputs)
	require.Empty(t, api.snapshot())
}

func TestSendEmailCompiledCLIEnvelopes(t *testing.T) {
	api := sendEndpoint(t)
	result, out := compileSendEmail(t, "testdata/ub/send-email/evaluated")
	source, err := os.ReadFile("testdata/ub/send-email/evaluated/config.ub")
	require.NoError(t, err)
	config := filepath.Join(out, "config.ub")
	require.NoError(t, os.WriteFile(config,
		[]byte(strings.ReplaceAll(string(source), "ENDPOINT", api.url)), 0o600))
	planPath := filepath.Join(out, "saved.plan")
	command := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = out
		return cmd.CombinedOutput()
	}
	plan := func() *runtime.PlanFile {
		t.Helper()
		output, err := command("plan", "-c", config, "-o", planPath, "--allow-version-mismatch")
		require.NoError(t, err, string(output))
		body, err := os.ReadFile(planPath)
		require.NoError(t, err)
		saved, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return saved
	}
	first := plan()
	require.Equal(t, runtime.DecisionRerun, sendStep(t, first).Decision)
	require.Empty(t, api.snapshot())
	output, err := command("apply", planPath)
	require.NoError(t, err, string(output))
	require.Contains(t, string(output), "message-id: 'message-1'")
	skip := plan()
	require.Equal(t, runtime.DecisionSkip, sendStep(t, skip).Decision)
	before := api.snapshot()
	output, err = command("apply", planPath)
	require.NoError(t, err, string(output))
	require.Contains(t, string(output), "message-id: 'message-1'")
	require.Equal(t, before, api.snapshot())

	for _, decision := range []runtime.Decision{runtime.DecisionSkip, runtime.DecisionRerun} {
		configuration := strings.ReplaceAll(string(source), "ENDPOINT", api.url)
		if decision == runtime.DecisionRerun {
			configuration = strings.ReplaceAll(configuration, "'fixed'", "'rerun'")
		}
		require.NoError(t, os.WriteFile(config, []byte(configuration), 0o600))
		for _, invalid := range []struct {
			field, diagnostic string
			value             any
		}{
			{"source", `field "source": required but is null`, nil},
			{"subject", `field "subject": required but is null`, nil},
			{"text", bodyRule, nil},
			{"addresses", `field "bcc-addresses[0]": required but is null`, []any{nil}},
			{"addresses", `field "bcc-addresses[0]": expected string`, []any{42}},
		} {
			saved := plan()
			require.Equal(t, decision, sendStep(t, saved).Decision)
			saved.Inputs[invalid.field] = invalid.value
			plain, err := json.Marshal(saved)
			require.NoError(t, err)
			body, err := state.Seal(plain, state.PayloadTypePlan, encrypters.Noop{})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(planPath, body, 0o600))
			output, err = command("apply", planPath)
			require.Error(t, err, string(output))
			require.Contains(t, string(output), sendAddress)
			require.Contains(t, string(output), invalid.diagnostic)
			require.Equal(t, before, api.snapshot())
		}
	}
}
