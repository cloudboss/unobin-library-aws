package testutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/goschema"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/config"
)

const unobinModulePath = "github.com/cloudboss/unobin"

type cachedSchema struct {
	schema   *runtime.LibrarySchema
	warnings []string
	err      error
}

var (
	libraryRootOnce sync.Once
	libraryRootVal  goschema.ModuleRoot
	libraryRootErr  error

	unobinRootOnce sync.Once
	unobinRootVal  goschema.ModuleRoot
	unobinRootErr  error

	configViewOnce sync.Once
	configViewVal  cfg.LibraryConfigView
	configViewErr  error

	schemaCacheMu sync.Mutex
	schemaCache   = map[string]*cachedSchema{}
)

// LibraryModuleRoot returns the Go module root for this repository, cached per test binary.
func LibraryModuleRoot(t *testing.T) goschema.ModuleRoot {
	t.Helper()
	libraryRootOnce.Do(func() {
		libraryRootVal, libraryRootErr = findLibraryModuleRoot()
	})
	require.NoError(t, libraryRootErr)
	return libraryRootVal
}

func findLibraryModuleRoot() (goschema.ModuleRoot, error) {
	dir, err := os.Getwd()
	if err != nil {
		return goschema.ModuleRoot{}, err
	}
	for {
		goModPath := filepath.Join(dir, "go.mod")
		data, readErr := os.ReadFile(goModPath)
		if readErr == nil {
			for line := range strings.SplitSeq(string(data), "\n") {
				trimmed := strings.TrimSpace(line)
				if modPath, ok := strings.CutPrefix(trimmed, "module "); ok {
					return goschema.ModuleRoot{Path: strings.TrimSpace(modPath), Dir: dir}, nil
				}
			}
			return goschema.ModuleRoot{}, fmt.Errorf("missing module directive in %s", goModPath)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return goschema.ModuleRoot{}, fmt.Errorf("go.mod not found above working directory")
		}
		dir = parent
	}
}

// UnobinModuleRoot returns the Go module root for github.com/cloudboss/unobin, cached per binary.
func UnobinModuleRoot(t *testing.T) goschema.ModuleRoot {
	t.Helper()
	unobinRootOnce.Do(func() {
		out, err := exec.Command(
			"go", "list", "-m", "-f", "{{.Dir}}", unobinModulePath,
		).Output()
		if err != nil {
			unobinRootErr = err
			return
		}
		dir := strings.TrimSpace(string(out))
		if dir == "" {
			unobinRootErr = fmt.Errorf("empty module directory for %s", unobinModulePath)
			return
		}
		unobinRootVal = goschema.ModuleRoot{Path: unobinModulePath, Dir: dir}
	})
	require.NoError(t, unobinRootErr)
	return unobinRootVal
}

func libraryConfigView(t *testing.T) cfg.LibraryConfigView {
	t.Helper()
	configViewOnce.Do(func() {
		configViewVal, configViewErr = cfg.View(config.LibraryConfiguration())
	})
	require.NoError(t, configViewErr)
	return configViewVal
}

// ReadLibrarySchema extracts and caches the Unobin library schema for the current package.
func ReadLibrarySchema(t *testing.T) *runtime.LibrarySchema {
	t.Helper()
	absDir, err := filepath.Abs(".")
	require.NoError(t, err)

	schemaCacheMu.Lock()
	entry, ok := schemaCache[absDir]
	schemaCacheMu.Unlock()
	if !ok {
		moduleRoot := LibraryModuleRoot(t)
		unobinRoot := UnobinModuleRoot(t)
		schema, warnings, readErr := goschema.Read(".", moduleRoot, unobinRoot)
		entry = &cachedSchema{schema: schema, warnings: warnings, err: readErr}
		schemaCacheMu.Lock()
		if existing, exists := schemaCache[absDir]; exists {
			entry = existing
		} else {
			schemaCache[absDir] = entry
		}
		schemaCacheMu.Unlock()
	}

	require.NoError(t, entry.err)
	require.Empty(t, entry.warnings)
	require.True(t, entry.schema.HasConfiguration)

	view := libraryConfigView(t)
	require.Equal(t, view.Identity, entry.schema.ConfigurationIdentity)
	require.Equal(t, view.SchemaDigest, entry.schema.ConfigurationDigest)
	return entry.schema
}

// AssertTypeSchemaEqual compares two type schemas after normalizing constraint expressions.
func AssertTypeSchemaEqual(
	t *testing.T, want, got *runtime.TypeSchema, msgAndArgs ...any,
) {
	t.Helper()
	assert.Equal(t, normalizeTypeSchema(want), normalizeTypeSchema(got), msgAndArgs...)
}

// AssertConstraintsContain asserts that constraints contains want after expression normalization.
func AssertConstraintsContain(
	t *testing.T, constraints []lang.ConstraintSpec, want lang.ConstraintSpec,
) {
	t.Helper()
	assert.Contains(
		t,
		NormalizeConstraintSpecs(constraints),
		NormalizeConstraintSpecs([]lang.ConstraintSpec{want})[0],
	)
}

func normalizeTypeSchema(in *runtime.TypeSchema) *runtime.TypeSchema {
	if in == nil {
		return nil
	}
	out := *in
	out.Constraints = NormalizeConstraintSpecs(in.Constraints)
	return &out
}

// NormalizeConstraintSpecs returns a copy of in with null-guard and fallback idioms normalized.
func NormalizeConstraintSpecs(in []lang.ConstraintSpec) []lang.ConstraintSpec {
	if in == nil {
		return nil
	}
	out := make([]lang.ConstraintSpec, len(in))
	for i, c := range in {
		out[i] = c
		out[i].When = normalizeConstraintExpr(c.When)
		out[i].Require = normalizeConstraintExpr(c.Require)
		out[i].ForEach = normalizeConstraintExpr(c.ForEach)
		if len(c.ForEachLevels) > 0 {
			out[i].ForEachLevels = append([]lang.ForEachSpecLevel(nil), c.ForEachLevels...)
			for j := range out[i].ForEachLevels {
				out[i].ForEachLevels[j].In = normalizeConstraintExpr(out[i].ForEachLevels[j].In)
			}
		}
	}
	return out
}

var (
	constraintFallbackPattern = regexp.MustCompile(`\s+\?\?\s+(\[\]|\{\}|'')`)
	constraintPresentPattern  = regexp.MustCompile(
		`\(\(([^()]+) != null\) && \(@core\.length\(([^()]+)\) >= 1\)\)`,
	)
	constraintAbsentPattern = regexp.MustCompile(
		`!\(\(([^()]+) != null\) && \(@core\.length\(([^()]+)\) >= 1\)\)`,
	)
	constraintLowerPattern = regexp.MustCompile(
		`([@a-zA-Z0-9_.-]+) == null \|\| ([@a-zA-Z0-9_.-]+) >= ([^)]+)`,
	)
	constraintUpperPattern = regexp.MustCompile(
		`([@a-zA-Z0-9_.-]+) == null \|\| ([@a-zA-Z0-9_.-]+) <= ([^)]+)`,
	)
	constraintAbovePattern = regexp.MustCompile(
		`([@a-zA-Z0-9_.-]+) == null \|\| ([@a-zA-Z0-9_.-]+) > ([^)]+)`,
	)
	constraintBelowPattern = regexp.MustCompile(
		`([@a-zA-Z0-9_.-]+) == null \|\| ([@a-zA-Z0-9_.-]+) < ([^)]+)`,
	)
	constraintLengthLowerPattern = regexp.MustCompile(
		`([@a-zA-Z0-9_.-]+) == null \|\| @core\.length\(([@a-zA-Z0-9_.-]+)\) >= ([^)]+)`,
	)
	constraintLengthUpperPattern = regexp.MustCompile(
		`([@a-zA-Z0-9_.-]+) == null \|\| @core\.length\(([@a-zA-Z0-9_.-]+)\) <= ([^)]+)`,
	)
)

func normalizeConstraintExpr(in string) string {
	out := constraintFallbackPattern.ReplaceAllString(in, "")
	out = replaceMatchingFields(out, constraintAbsentPattern,
		func(field string) string { return "!(@core.length(" + field + ") >= 1)" })
	out = replaceMatchingFields(out, constraintPresentPattern,
		func(field string) string { return "(@core.length(" + field + ") >= 1)" })
	out = replaceMatchingBounds(out, constraintLengthLowerPattern, "@core.length", ">=")
	out = replaceMatchingBounds(out, constraintLengthUpperPattern, "@core.length", "<=")
	out = replaceMatchingBounds(out, constraintLowerPattern, "", ">=")
	out = replaceMatchingBounds(out, constraintUpperPattern, "", "<=")
	out = replaceMatchingBounds(out, constraintAbovePattern, "", ">")
	out = replaceMatchingBounds(out, constraintBelowPattern, "", "<")
	return out
}

func replaceMatchingFields(
	in string, pattern *regexp.Regexp, replacement func(string) string,
) string {
	return pattern.ReplaceAllStringFunc(in, func(match string) string {
		parts := pattern.FindStringSubmatch(match)
		if len(parts) != 3 || parts[1] != parts[2] {
			return match
		}
		return replacement(parts[1])
	})
}

func replaceMatchingBounds(in string, pattern *regexp.Regexp, fn, op string) string {
	return pattern.ReplaceAllStringFunc(in, func(match string) string {
		parts := pattern.FindStringSubmatch(match)
		if len(parts) != 4 || parts[1] != parts[2] {
			return match
		}
		field := parts[1]
		if fn != "" {
			field = fn + "(" + field + ")"
		}
		return field + " " + op + " " + parts[3]
	})
}
