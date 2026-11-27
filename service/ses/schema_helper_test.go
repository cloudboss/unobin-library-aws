package ses

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/goschema"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

func moduleRoot(t *testing.T, name string) goschema.ModuleRoot {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Path}}\n{{.Dir}}", name).Output()
	require.NoError(t, err)
	parts := strings.Split(strings.TrimSpace(string(out)), "\n")
	require.Len(t, parts, 2)
	return goschema.ModuleRoot{Path: parts[0], Dir: parts[1]}
}

func readLibrarySchema(t *testing.T) *runtime.LibrarySchema {
	t.Helper()
	schema, warnings, err := goschema.Read(".", moduleRoot(t,
		"github.com/cloudboss/unobin-library-aws"), moduleRoot(t, "github.com/cloudboss/unobin"))
	require.NoError(t, err)
	require.Empty(t, warnings)
	return schema
}
