package testutil

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModuleRoots(t *testing.T) {
	libRoot := LibraryModuleRoot(t)
	assert.Equal(t, "github.com/cloudboss/unobin-library-aws", libRoot.Path)
	_, err := os.Stat(filepath.Join(libRoot.Dir, "go.mod"))
	require.NoError(t, err)

	coreRoot := UnobinModuleRoot(t)
	assert.Equal(t, "github.com/cloudboss/unobin", coreRoot.Path)
	info, err := os.Stat(coreRoot.Dir)
	require.NoError(t, err)
	assert.True(t, info.IsDir())
}

func TestNormalizeConstraintSpecs(t *testing.T) {
	in := []lang.ConstraintSpec{
		{
			Kind:    "predicate",
			When:    "((input.items != null) && (@core.length(input.items) >= 1))",
			Require: "(input.count == null || input.count >= 1) && " +
				"(input.name == null || @core.length(input.name) <= 64)",
			ForEach: "input.rules ?? []",
			ForEachLevels: []lang.ForEachSpecLevel{
				{Name: "@rule", In: "input.rules ?? []"},
				{Name: "@tag", In: "@rule.value.tags ?? {}"},
			},
		},
		{
			Kind:    "predicate",
			When:    "!((input.a != null) && (@core.length(input.a) >= 1))",
			Require: "(input.other == null || input.x > 0) && (input.x == null || input.x < 10)",
		},
	}

	got := NormalizeConstraintSpecs(in)
	assert.Equal(t, []lang.ConstraintSpec{
		{
			Kind:    "predicate",
			When:    "(@core.length(input.items) >= 1)",
			Require: "(input.count >= 1) && (@core.length(input.name) <= 64)",
			ForEach: "input.rules",
			ForEachLevels: []lang.ForEachSpecLevel{
				{Name: "@rule", In: "input.rules"},
				{Name: "@tag", In: "@rule.value.tags"},
			},
		},
		{
			Kind:    "predicate",
			When:    "!(@core.length(input.a) >= 1)",
			Require: "(input.other == null || input.x > 0) && (input.x < 10)",
		},
	}, got)
	// Confirm original slice was not mutated.
	assert.Equal(t, "input.rules ?? []", in[0].ForEach)
	assert.Equal(t, "input.rules ?? []", in[0].ForEachLevels[0].In)
}

func TestAssertTypeSchemaEqualAndConstraintsContain(t *testing.T) {
	want := &runtime.TypeSchema{
		Constraints: []lang.ConstraintSpec{
			{
				Kind:    "predicate",
				When:    "true",
				Require: "(@core.length(input.tags) <= 50)",
				Message: "tags limit",
			},
		},
	}
	got := &runtime.TypeSchema{
		Constraints: []lang.ConstraintSpec{
			{
				Kind:    "predicate",
				When:    "true",
				Require: "(@core.length(input.tags ?? {}) <= 50)",
				Message: "tags limit",
			},
		},
	}
	AssertTypeSchemaEqual(t, want, got)
	AssertConstraintsContain(t, got.Constraints, want.Constraints[0])
}

func TestCheckConstraintsCachesParsedSpecs(t *testing.T) {
	schema := &runtime.TypeSchema{
		Constraints: []lang.ConstraintSpec{
			{
				Kind:    "predicate",
				When:    "true",
				Require: "input.count >= 1",
				Message: "count must be positive",
			},
		},
	}
	assert.Empty(t, CheckConstraints(t, schema, map[string]any{"count": int64(1)}))
	errs := CheckConstraints(t, schema, map[string]any{"count": int64(0)})
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0], "count must be positive")
}
