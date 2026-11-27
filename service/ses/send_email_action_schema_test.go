package ses

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/e2etest"
	"github.com/stretchr/testify/require"
)

func TestSendEmailSourceCases(t *testing.T) {
	modules := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(modules, "local"), 0o700))
	require.NoError(t, os.Symlink(moduleRoot(t,
		"github.com/cloudboss/unobin-library-aws").Dir, filepath.Join(modules, "local", "aws")))
	e2etest.RunSourceCases(t, "testdata/ub/send-email/source",
		e2etest.WithSourceDirectory("modules", modules))
}

func TestSendEmailCompiledCases(t *testing.T) {
	module := moduleRoot(t, "github.com/cloudboss/unobin-library-aws")
	e2etest.RunCompiledCases(t, "testdata/ub/send-email/compiled",
		e2etest.WithGoModule(module.Path, module.Dir))
}
