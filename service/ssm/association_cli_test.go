package ssm

import (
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
	"github.com/stretchr/testify/require"
)

func TestAssociationCompiledSavedPlan(t *testing.T) {
	api := newAssociationAPI(t)
	build := t.TempDir()
	module, unobin := libraryModuleRoot(t), unobinModuleRoot(t)
	fixtures := filepath.Join("testdata", "ub", "association", "compile", "evaluated")
	result, err := compile.RunResult(compile.Options{
		FactoryPath: filepath.Join(fixtures, "factory.ub"), OutDir: build,
		CLIVersion: "v0.13.2-a.1", GoVersion: "1.26.2", StackName: "association",
		Build: true, Version: "v0.0.0", ReplaceUnobin: unobin.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		NewResolver: func(dir string) (resolve.Resolver, error) {
			return resolve.NewLocalResolver(dir), nil
		},
		Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	writeConfig := func(name string) {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(fixtures, name+".ub"))
		require.NoError(t, err)
		text := strings.ReplaceAll(string(body), "__ENDPOINT__", api.endpoint)
		text = strings.ReplaceAll(text, "__REVISION__", result.ContentRevision)
		require.NoError(t, os.WriteFile(filepath.Join(build, "config.ub"), []byte(text), 0o600))
	}
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
		cmd.Dir = build
		body, err := cmd.CombinedOutput()
		return string(body), err
	}
	openPlan := func() *runtime.PlanFile {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(build, "saved.ubp"))
		require.NoError(t, err)
		plan, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		require.NoError(t, err)
		return plan
	}
	writeConfig("valid")
	out, err := run("plan", "-c", "config.ub", "-o", "saved.ubp")
	require.NoError(t, err, out)
	require.Equal(t, runtime.DecisionCreate, documentStep(t, openPlan()).Decision)
	out, err = run("apply", "saved.ubp")
	require.NoError(t, err, out)
	require.Equal(t, []associationCall{{"CreateAssociation", map[string]any{
		"Name": "document", "ComplianceSeverity": "INFORMATIONAL", "Targets": []any{
			map[string]any{"Key": "tag:key", "Values": []any{}}}}}}, associationMutations(api.takeCalls()))
	out, err = run("plan", "-c", "config.ub", "-o", "saved.ubp")
	require.NoError(t, err, out)
	require.Equal(t, runtime.DecisionNoOp, documentStep(t, openPlan()).Decision)
	api.takeCalls()
	out, err = run("apply", "saved.ubp")
	require.NoError(t, err, out)
	require.Empty(t, api.takeCalls())
	for _, name := range []string{"invalid", "null-name"} {
		writeConfig(name)
		out, err = run("plan", "-c", "config.ub", "-o", "invalid.ubp")
		require.Error(t, err)
		if name == "invalid" {
			require.Contains(t, out, "resource.subject: schema:")
			require.Contains(t, out, "constraints[")
			require.Contains(t, out, "invalid compliance-severity")
		} else {
			require.Contains(t, out, `input "name": required but is null`)
		}
		require.Empty(t, associationMutations(api.takeCalls()))
	}
}
