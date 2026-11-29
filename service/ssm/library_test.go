package ssm_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ssm"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsssm "github.com/cloudboss/unobin-library-aws/service/ssm"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersSSMLocalKinds(t *testing.T) {
	lib := awsssm.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-ssm", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Contains(t, lib.Resources, "parameter")
	require.Equal(t, []string{
		"parameter",
	}, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"parameter": reflect.TypeFor[*svc.ParameterResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run("resource/"+name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
	dataSourceOutputs := map[string]reflect.Type{
		"parameter": reflect.TypeFor[*svc.ParameterDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run("data-source/"+name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsssm.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadSSMServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Contains(t, schema.Resources, "parameter")
	require.Equal(t, []string{
		"parameter",
	}, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
