package ecr

import (
	"maps"
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ecr"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

// TestLibraryRegistersEcr checks the runtime registration: the repository
// resource is present under Resources and dispatches to its output type.
func TestLibraryRegistersEcr(t *testing.T) {
	lib := Library()
	resources := map[string]reflect.Type{
		"repository": reflect.TypeFor[*svc.RepositoryResourceOutput](),
	}
	for key, outputType := range resources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, lib.Resources, key)
			assert.Equal(t, outputType, lib.Resources[key].OutputType())
		})
	}
	dataSources := map[string]reflect.Type{
		"image": reflect.TypeFor[*svc.ImageDataSourceOutput](),
	}
	for key, outputType := range dataSources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, lib.DataSources, key)
			assert.Equal(t, outputType, lib.DataSources[key].OutputType())
		})
	}
}

// TestEcrSchemas asserts the whole derived TypeSchema for the repository:
// input and output field types, the mutability and encryption enums, the
// exclusion-filter rules, and the optional defaults.
func TestEcrSchemas(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	resources := map[string]*runtime.TypeSchema{
		"repository": {
			Inputs: map[string]typecheck.Type{
				"encryption-configuration": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "encryption-type", Type: typecheck.TString()},
					{Name: "kms-key", Type: typecheck.TString(), Optional: true},
				})),
				"force-delete":         typecheck.TOptional(typecheck.TBoolean()),
				"image-tag-mutability": typecheck.TOptional(typecheck.TString()),
				"image-tag-mutability-exclusion-filters": typecheck.TOptional(typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
					{Name: "filter", Type: typecheck.TString()},
					{Name: "filter-type", Type: typecheck.TString()},
				}))),
				"lifecycle-policy":  typecheck.TOptional(typecheck.TString()),
				"name":              typecheck.TString(),
				"repository-policy": typecheck.TOptional(typecheck.TString()),
				"scan-on-push":      typecheck.TOptional(typecheck.TBoolean()),
				"tags":              typecheck.TOptional(typecheck.TMap(typecheck.TString())),
			},
			Outputs: map[string]typecheck.Type{
				"arn":            typecheck.TString(),
				"name":           typecheck.TString(),
				"registry-id":    typecheck.TString(),
				"repository-uri": typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "predicate",
					When: "(input.image-tag-mutability != null)",
					Require: "(input.image-tag-mutability == 'MUTABLE' || " +
						"input.image-tag-mutability == 'IMMUTABLE' || " +
						"input.image-tag-mutability == 'MUTABLE_WITH_EXCLUSION' || " +
						"input.image-tag-mutability == 'IMMUTABLE_WITH_EXCLUSION')",
					Message: "image-tag-mutability must be a valid tag mutability setting",
				},
				{
					Kind: "predicate",
					When: "(@core.length(input.image-tag-mutability-exclusion-filters ?? []) >= 1)",
					Require: "(input.image-tag-mutability == 'MUTABLE_WITH_EXCLUSION' || " +
						"input.image-tag-mutability == 'IMMUTABLE_WITH_EXCLUSION')",
					Message: "exclusion filters require a WITH_EXCLUSION image-tag-mutability",
				},
				{
					Kind:    "predicate",
					When:    "true",
					Require: "(@core.length(input.image-tag-mutability-exclusion-filters ?? []) <= 5)",
					Message: "image-tag-mutability-exclusion-filters holds at most 5 filters",
				},
				{
					Kind:    "predicate",
					When:    "true",
					Require: "(@each.value.filter-type == 'WILDCARD')",
					Message: "a filter type must be WILDCARD",
					ForEach: "input.image-tag-mutability-exclusion-filters ?? []",
				},
				{
					Kind: "predicate",
					When: "(input.encryption-configuration.encryption-type != null)",
					Require: "(input.encryption-configuration.encryption-type == 'AES256' || " +
						"input.encryption-configuration.encryption-type == 'KMS' || " +
						"input.encryption-configuration.encryption-type == 'KMS_DSSE')",
					Message: "encryption-type must be AES256, KMS, or KMS_DSSE",
				},
			},
		},
	}
	for key, want := range resources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, schema.Resources, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.Resources[key])
		})
	}

	dataSources := map[string]*runtime.TypeSchema{
		"image": {
			Inputs: map[string]typecheck.Type{
				"image-digest":    typecheck.TOptional(typecheck.TString()),
				"image-tag":       typecheck.TOptional(typecheck.TString()),
				"most-recent":     typecheck.TOptional(typecheck.TBoolean()),
				"registry-id":     typecheck.TOptional(typecheck.TString()),
				"repository-name": typecheck.TString(),
			},
			Outputs: map[string]typecheck.Type{
				"image-digest":        typecheck.TString(),
				"image-pushed-at":     typecheck.TInteger(),
				"image-size-in-bytes": typecheck.TInteger(),
				"image-tags":          typecheck.TList(typecheck.TString()),
				"image-uri":           typecheck.TString(),
				"registry-id":         typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "at-least-one-of",
					Fields: []string{
						"input.image-digest",
						"input.image-tag",
						"input.most-recent",
					},
				},
				{
					Kind: "forbidden-with",
					Fields: []string{
						"input.most-recent",
						"input.image-digest",
						"input.image-tag",
					},
				},
				{
					Kind:    "predicate",
					When:    "(input.registry-id != null)",
					Require: "(@core.length(input.registry-id) >= 1)",
					Message: "registry-id must not be empty",
				},
			},
		},
	}
	for key, want := range dataSources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, schema.DataSources, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.DataSources[key])
		})
	}
}

func TestImageDataSourceDerivedConstraints(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)
	imageSchema := schema.DataSources["image"]
	require.NotNil(t, imageSchema)
	entries, parseErrors := lang.ParseSpecs(imageSchema.Constraints)
	require.Zero(t, parseErrors.Len(), parseErrors.Err())

	cases := []struct {
		name       string
		values     map[string]any
		wantErrors int
	}{
		{
			name:       "rejects no selector",
			values:     map[string]any{"repository-name": "repo"},
			wantErrors: 1,
		},
		{
			name:   "accepts digest",
			values: map[string]any{"repository-name": "repo", "image-digest": "sha256:digest"},
		},
		{
			name:   "accepts tag",
			values: map[string]any{"repository-name": "repo", "image-tag": "release"},
		},
		{
			name: "accepts digest and tag",
			values: map[string]any{
				"repository-name": "repo",
				"image-digest":    "sha256:digest",
				"image-tag":       "release",
			},
		},
		{
			name: "accepts false most recent alone",
			values: map[string]any{
				"repository-name": "repo",
				"most-recent":     false,
			},
		},
		{
			name: "rejects false most recent with digest",
			values: map[string]any{
				"repository-name": "repo",
				"most-recent":     false,
				"image-digest":    "sha256:digest",
			},
			wantErrors: 1,
		},
		{
			name: "rejects most recent with tag",
			values: map[string]any{
				"repository-name": "repo",
				"most-recent":     true,
				"image-tag":       "release",
			},
			wantErrors: 1,
		},
		{
			name: "rejects empty registry id",
			values: map[string]any{
				"repository-name": "repo",
				"image-tag":       "release",
				"registry-id":     "",
			},
			wantErrors: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]any{
				"image-digest": nil,
				"image-tag":    nil,
				"most-recent":  nil,
				"registry-id":  nil,
			}
			maps.Copy(values, tc.values)
			eval := func(expr lang.Expr, _ []lang.EachBinding) (any, error) {
				return runtime.Eval(expr, &runtime.EvalContext{Inputs: values})
			}
			errs := lang.CheckConstraintEntries(
				entries,
				values,
				eval,
				lang.DisplayNodeRelative,
			)
			assert.Equal(t, tc.wantErrors, errs.Len(), errs.Err())
		})
	}
}
