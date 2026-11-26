package dynamodb

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/e2etest"
	"github.com/stretchr/testify/require"
)

func TestTableLookupCompile(t *testing.T) {
	modules := t.TempDir()
	local := filepath.Join(modules, "local")
	require.NoError(t, os.Mkdir(local, 0o755))
	require.NoError(t, os.Symlink(libraryModuleRoot(t).Dir, filepath.Join(local, "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/table-lookup",
		e2etest.WithSourceDirectory("modules", modules))
}

func tableLookupBuild(t *testing.T, fixture string) string {
	t.Helper()
	module := libraryModuleRoot(t)
	core := unobinModuleRoot(t)
	out := t.TempDir()
	err := compile.Run(compile.Options{
		FactoryPath: filepath.Join("testdata", "ub", "table-lookup", fixture),
		OutDir:      out, GoVersion: "1.26.2", CLIVersion: "v0.13.0",
		ReplaceUnobin:    core.Dir,
		ReplaceGoModules: map[string]string{module.Path: module.Dir},
		Build:            true, Stdout: io.Discard, Stderr: io.Discard,
	})
	require.NoError(t, err)
	return out
}
