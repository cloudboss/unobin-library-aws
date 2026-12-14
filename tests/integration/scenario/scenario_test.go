package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testCommandEnv = "SCENARIO_TEST_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(testCommandEnv) == "1" {
		os.Exit(runTestBinary())
	}
	os.Exit(m.Run())
}

type loggedCommand struct {
	Dir  string   `json:"dir"`
	Args []string `json:"args"`
}

func runTestBinary() int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	logPath := os.Getenv("SCENARIO_TEST_LOG")
	var history []loggedCommand
	if data, err := os.ReadFile(logPath); err == nil {
		if err := json.Unmarshal(data, &history); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	args := os.Args[1:]
	history = append(history, loggedCommand{Dir: wd, Args: args})
	encoded, err := json.Marshal(history)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.WriteFile(logPath, encoded, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if failArg := os.Getenv("SCENARIO_TEST_FAIL_SUBCMD"); failArg != "" &&
		len(args) > 0 && args[0] == failArg {
		fmt.Fprintf(os.Stderr, "failed %s\n", failArg)
		return 1
	}
	if len(args) >= 5 && args[0] == "plan" && args[3] == "-o" {
		planBytes, err := os.ReadFile(os.Getenv("SCENARIO_TEST_PLAN"))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		target := args[4]
		if !filepath.IsAbs(target) {
			target = filepath.Join(wd, target)
		}
		if err := os.WriteFile(target, planBytes, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return 0
}

func TestStateRootAndSnapshotStore(t *testing.T) {
	buildDir := t.TempDir()
	assert.Equal(t, filepath.Join(buildDir, ".unobin", "state"), StateRoot(buildDir))

	_, err := CurrentSnapshot(t.Context(), buildDir, "demo")
	require.ErrorIs(t, err, state.ErrNoCurrent)

	snapshot := state.NewSnapshot(state.FactoryInfo{Name: "demo"}, DefaultStack)
	snapshot.Outputs = map[string]any{"id": "abc"}
	snapshot.Entries = []*state.Entry{{
		Address:  "resource.item",
		Category: "resource",
		Binding:  &state.Binding{Alias: "aws", Export: "item"},
		Outputs:  map[string]any{"arn": "arn:aws:demo"},
	}}
	require.NoError(t, SaveSnapshot(t.Context(), buildDir, "demo", snapshot))

	got, err := CurrentSnapshot(t.Context(), buildDir, "demo")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"id": "abc"}, got.Outputs)
	entry := got.Find("resource.item")
	require.NotNil(t, entry)
	assert.Equal(t, map[string]any{"arn": "arn:aws:demo"}, entry.Outputs)

	factory := Factory{Dir: buildDir, Name: "demo"}
	fromFactory, err := factory.CurrentSnapshot(t.Context())
	require.NoError(t, err)
	assert.Equal(t, got.Outputs, fromFactory.Outputs)
}

func TestSnapshotErrors(t *testing.T) {
	t.Run("empty build dir", func(t *testing.T) {
		_, err := OpenStore("", "demo")
		require.Error(t, err)
	})
	t.Run("empty name", func(t *testing.T) {
		_, err := OpenStore(t.TempDir(), "")
		require.Error(t, err)
	})
	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := CurrentSnapshot(ctx, t.TempDir(), "demo")
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestSealAndOpenPlan(t *testing.T) {
	plan := &runtime.Plan{
		Steps: []*runtime.PlanStep{{
			Address:  "resource.bucket",
			Kind:     runtime.NodeResource,
			Decision: runtime.DecisionNoOp,
		}},
	}
	sealed, err := SealPlan(t.Context(), plan)
	require.NoError(t, err)

	opened, err := OpenPlan(t.Context(), sealed)
	require.NoError(t, err)
	require.Len(t, opened.Steps, 1)
	assert.Equal(t, "resource.bucket", opened.Steps[0].Address)
	assert.Equal(t, runtime.DecisionNoOp, opened.Steps[0].Decision)

	path := filepath.Join(t.TempDir(), "saved.plan")
	require.NoError(t, WritePlanFile(t.Context(), path, plan))
	fromFile, err := OpenPlanFile(t.Context(), path)
	require.NoError(t, err)
	require.Len(t, fromFile.Steps, 1)
	assert.Equal(t, "resource.bucket", fromFile.Steps[0].Address)
}

func TestOpenPlanRejectsErrors(t *testing.T) {
	t.Run("invalid envelope", func(t *testing.T) {
		_, err := OpenPlan(t.Context(), []byte("not a plan"))
		require.Error(t, err)
	})
	t.Run("missing file", func(t *testing.T) {
		_, err := OpenPlanFile(t.Context(), filepath.Join(t.TempDir(), "missing.plan"))
		require.Error(t, err)
	})
	t.Run("non-noop encrypter", func(t *testing.T) {
		t.Setenv("SCENARIO_TEST_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
		enc, err := encrypters.NewEnvKey("SCENARIO_TEST_KEY")
		require.NoError(t, err)
		body, err := runtime.SealPlan(t.Context(), &runtime.Plan{}, enc)
		require.NoError(t, err)
		_, err = OpenPlan(t.Context(), body)
		require.ErrorContains(t, err, "unsupported plan encrypter")
	})
	t.Run("canceled context", func(t *testing.T) {
		body, err := SealPlan(t.Context(), &runtime.Plan{})
		require.NoError(t, err)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = OpenPlan(ctx, body)
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestApplyArgs(t *testing.T) {
	assert.Equal(
		t,
		[]string{"apply", "--allow-unencrypted-plan", "plan.json"},
		ApplyArgs("plan.json"),
	)
}

func TestFactoryCommandsAndApplyConfig(t *testing.T) {
	buildDir := t.TempDir()
	binary, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(binary, filepath.Join(buildDir, "demo")))

	planFixture := filepath.Join(t.TempDir(), "fixture.plan")
	require.NoError(t, WritePlanFile(t.Context(), planFixture, &runtime.Plan{
		Steps: []*runtime.PlanStep{{
			Address:  "resource.demo",
			Kind:     runtime.NodeResource,
			Decision: runtime.DecisionUpdate,
		}},
	}))

	logPath := filepath.Join(t.TempDir(), "log.json")
	t.Setenv(testCommandEnv, "1")
	t.Setenv("SCENARIO_TEST_LOG", logPath)
	t.Setenv("SCENARIO_TEST_PLAN", planFixture)

	factory := Factory{Dir: buildDir, Name: "demo"}
	plan, err := factory.ApplyConfig(
		t.Context(), "extra", []byte("encryption: noop {}\n"), "extra.plan",
	)
	require.NoError(t, err)
	require.Len(t, plan.Steps, 1)
	assert.Equal(t, "resource.demo", plan.Steps[0].Address)
	assert.Equal(t, runtime.DecisionUpdate, plan.Steps[0].Decision)

	staged, err := os.ReadFile(filepath.Join(buildDir, "extra", "config.ub"))
	require.NoError(t, err)
	assert.Equal(t, "encryption: noop {}\n", string(staged))

	rawLog, err := os.ReadFile(logPath)
	require.NoError(t, err)
	var history []loggedCommand
	require.NoError(t, json.Unmarshal(rawLog, &history))
	assert.Equal(t, []loggedCommand{
		{Dir: buildDir, Args: []string{"pin", "-c", filepath.Join("extra", "config.ub")}},
		{
			Dir:  buildDir,
			Args: []string{"plan", "-c", filepath.Join("extra", "config.ub"), "-o", "extra.plan"},
		},
		{Dir: buildDir, Args: []string{"apply", "--allow-unencrypted-plan", "extra.plan"}},
	}, history)
}

func TestFactoryPlanAndOpenAbsolutePath(t *testing.T) {
	buildDir := t.TempDir()
	binary, err := os.Executable()
	require.NoError(t, err)
	require.NoError(t, os.Symlink(binary, filepath.Join(buildDir, "demo")))

	planFixture := filepath.Join(t.TempDir(), "fixture.plan")
	require.NoError(t, WritePlanFile(t.Context(), planFixture, &runtime.Plan{
		Steps: []*runtime.PlanStep{{
			Address:  "resource.abs",
			Kind:     runtime.NodeResource,
			Decision: runtime.DecisionNoOp,
		}},
	}))

	logPath := filepath.Join(t.TempDir(), "log.json")
	t.Setenv(testCommandEnv, "1")
	t.Setenv("SCENARIO_TEST_LOG", logPath)
	t.Setenv("SCENARIO_TEST_PLAN", planFixture)

	absPlan := filepath.Join(buildDir, "abs.plan")
	factory := Factory{Dir: buildDir, Name: "demo"}
	opened, err := factory.PlanAndOpen(t.Context(), "config.ub", absPlan)
	require.NoError(t, err)
	require.Len(t, opened.Steps, 1)
	assert.Equal(t, "resource.abs", opened.Steps[0].Address)
}

func TestFactoryErrors(t *testing.T) {
	t.Run("missing dir", func(t *testing.T) {
		err := (Factory{Name: "demo"}).Run(t.Context(), "plan")
		require.ErrorContains(t, err, "directory")
	})
	t.Run("missing name", func(t *testing.T) {
		err := (Factory{Dir: t.TempDir()}).Run(t.Context(), "plan")
		require.ErrorContains(t, err, "name")
	})
	t.Run("command failure includes stderr", func(t *testing.T) {
		buildDir := t.TempDir()
		binary, err := os.Executable()
		require.NoError(t, err)
		require.NoError(t, os.Symlink(binary, filepath.Join(buildDir, "demo")))
		t.Setenv(testCommandEnv, "1")
		t.Setenv("SCENARIO_TEST_LOG", filepath.Join(t.TempDir(), "log.json"))
		t.Setenv("SCENARIO_TEST_FAIL_SUBCMD", "apply")

		err = (Factory{Dir: buildDir, Name: "demo"}).Apply(t.Context(), "plan.json")
		require.Error(t, err)
		assert.True(t, strings.Contains(err.Error(), "failed apply"))
	})
}
