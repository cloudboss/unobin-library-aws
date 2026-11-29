package secretsmanager_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/secretsmanager"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awssecretsmanager "github.com/cloudboss/unobin-library-aws/service/secretsmanager"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersSecretsManagerLocalKinds(t *testing.T) {
	lib := awssecretsmanager.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-secretsmanager", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"secret-version",
	}, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"secret":         reflect.TypeFor[*svc.SecretResourceOutput](),
		"secret-version": reflect.TypeFor[*svc.SecretVersionResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run("resource/"+name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
	dataSourceOutputs := map[string]reflect.Type{
		"secret-version": reflect.TypeFor[*svc.SecretVersionDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run("data-source/"+name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awssecretsmanager.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadSecretsManagerServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"secret-version",
	}, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
