package ssm

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ssm"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

// TestLibraryRegistersSsm checks the runtime registration: the SSM parameter
// resource and data source are present under their categories and dispatch to
// their output types.
func TestLibraryRegistersSsm(t *testing.T) {
	lib := Library()
	resources := map[string]reflect.Type{
		"parameter": reflect.TypeFor[*svc.ParameterResourceOutput](),
	}
	for key, outputType := range resources {
		t.Run("resource/"+key, func(t *testing.T) {
			require.Contains(t, lib.Resources, key)
			assert.Equal(t, outputType, lib.Resources[key].OutputType())
		})
	}
	dataSources := map[string]reflect.Type{
		"parameter": reflect.TypeFor[*svc.ParameterDataSourceOutput](),
	}
	for key, outputType := range dataSources {
		t.Run("data-source/"+key, func(t *testing.T) {
			require.Contains(t, lib.DataSources, key)
			assert.Equal(t, outputType, lib.DataSources[key].OutputType())
		})
	}
}

// TestSsmSchemas asserts the whole derived TypeSchema for the SSM parameter
// resource and data source: input and output field types, sensitivity, defaults,
// and the resource's derived constraints.
func TestSsmSchemas(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	resources := map[string]*runtime.TypeSchema{
		"parameter": {
			Inputs: map[string]typecheck.Type{
				"allowed-pattern": typecheck.TOptional(typecheck.TString()),
				"data-type":       typecheck.TOptional(typecheck.TString()),
				"description":     typecheck.TOptional(typecheck.TString()),
				"insecure-value":  typecheck.TOptional(typecheck.TString()),
				"key-id":          typecheck.TOptional(typecheck.TString()),
				"name":            typecheck.TString(),
				"tags":            typecheck.TOptional(typecheck.TMap(typecheck.TString())),
				"tier":            typecheck.TOptional(typecheck.TString()),
				"type":            typecheck.TString(),
				"value":           typecheck.TOptional(typecheck.TString()),
			},
			Outputs: map[string]typecheck.Type{
				"arn":     typecheck.TString(),
				"name":    typecheck.TString(),
				"version": typecheck.TInteger(),
			},
			SensitiveInputs: []string{"value"},
			Constraints: []lang.ConstraintSpec{
				{
					Kind:   "exactly-one-of",
					Fields: []string{"input.value", "input.insecure-value"},
				},
				{
					Kind:    "predicate",
					When:    "(input.type == 'SecureString')",
					Require: "(input.insecure-value == null)",
					Message: "insecure-value cannot be set when type is SecureString",
				},
				{
					Kind: "predicate",
					When: "true",
					Require: "(input.type == 'String' || " +
						"input.type == 'StringList' || " +
						"input.type == 'SecureString')",
				},
				{
					Kind: "predicate",
					When: "(input.tier != null)",
					Require: "(input.tier == 'Standard' || " +
						"input.tier == 'Advanced' || " +
						"input.tier == 'Intelligent-Tiering')",
					Message: "tier must be Standard, Advanced, or Intelligent-Tiering",
				},
				{
					Kind: "predicate",
					When: "(input.data-type != null)",
					Require: "(input.data-type == 'text' || " +
						"input.data-type == 'aws:ec2:image' || " +
						"input.data-type == 'aws:ssm:integration')",
					Message: "data-type must be text, aws:ec2:image, or aws:ssm:integration",
				},
			},
		},
	}
	for key, want := range resources {
		t.Run("resource/"+key, func(t *testing.T) {
			require.Contains(t, schema.Resources, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.Resources[key])
		})
	}

	dataSources := map[string]*runtime.TypeSchema{
		"parameter": {
			Inputs: map[string]typecheck.Type{
				"name":            typecheck.TString(),
				"with-decryption": typecheck.TOptional(typecheck.TBoolean()),
			},
			Outputs: map[string]typecheck.Type{
				"arn":            typecheck.TString(),
				"insecure-value": typecheck.TOptional(typecheck.TString()),
				"name":           typecheck.TString(),
				"type":           typecheck.TString(),
				"value":          typecheck.TString(),
				"version":        typecheck.TInteger(),
			},
			SensitiveOutputs: []string{"value"},
			Defaults: []lang.DefaultSpec{
				{Field: "input.with-decryption", Value: "true"},
			},
		},
	}
	for key, want := range dataSources {
		t.Run("data-source/"+key, func(t *testing.T) {
			require.Contains(t, schema.DataSources, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.DataSources[key])
		})
	}
}
