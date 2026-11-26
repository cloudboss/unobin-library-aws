package secretsmanager

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/e2etest"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestSecretRotationCompile(t *testing.T) {
	modules := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(modules, "local"), 0o700))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(modules, "local", "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/secret-rotation-compile",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestSecretRotationExtractedRules(t *testing.T) {
	schema := readLibrarySchema(t).Resources["secret-rotation"]
	require.NotNil(t, schema)
	for _, field := range []string{"secret-id", "rotation-rules"} {
		values := map[string]any{"secret-id": "", "rotation-rules": map[string]any{
			"automatically-after-days": int64(1)}}
		values[field] = nil
		failures := testutil.CheckConstraints(t, schema, values)
		require.Contains(t, strings.Join(failures, "\n"), field+" is required")
	}
	require.Empty(t, testutil.CheckConstraints(t, schema,
		map[string]any{"secret-id": "", "rotation-rules": map[string]any{
			"automatically-after-days": int64(1)}}))
}

func TestSecretRotationManagedFactory(t *testing.T) {
	root := t.TempDir()
	scenario := filepath.Join(root, "managed")
	for _, pair := range []struct{ from, to string }{
		{"../../tests/integration/scenarios/secretsmanager-secret-rotation/factory.ub", "src/factory.ub"},
		{"../../tests/integration/scenarios/secretsmanager-secret-rotation/config.ub",
			"stacks/config.ub"},
		{"../../tests/integration/scenarios/secretsmanager-secret-rotation/config-update.ub",
			"stacks/update.ub"},
		{"../../tests/integration/scenarios/secretsmanager-secret-rotation/config-immediate.ub",
			"stacks/immediate.ub"},
		{"../../tests/integration/scenarios/secretsmanager-secret-rotation/config-removed.ub",
			"stacks/removed.ub"},
		{"testdata/ub/secret-rotation-managed/case.json", "case.json"},
		{"testdata/ub/secret-rotation-managed/want/validate.stdout", "want/validate.stdout"},
		{"testdata/ub/secret-rotation-managed/want/validate.stderr", "want/validate.stderr"},
	} {
		contents, err := os.ReadFile(pair.from)
		require.NoError(t, err)
		target := filepath.Join(scenario, pair.to)
		require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o700))
		require.NoError(t, os.WriteFile(target, contents, 0o600))
	}
	prepare := exec.CommandContext(t.Context(), "go", "run",
		"../../tests/integration/scenarios/secretsmanager-secret-rotation/prepare")
	prepare.Env = append(os.Environ(), "SCENARIO_DIR="+filepath.Join(scenario, "src"))
	output, err := prepare.CombinedOutput()
	require.NoError(t, err, string(output))
	module := libraryModuleRoot(t)
	e2etest.RunCompiledCases(t, root, e2etest.WithGoModule(module.Path, module.Dir))
}
