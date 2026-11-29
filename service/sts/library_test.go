package sts_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/sts"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awssts "github.com/cloudboss/unobin-library-aws/service/sts"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersSTSLocalKinds(t *testing.T) {
	lib := awssts.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-sts", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.Resources))
	require.Equal(t, []string{
		"caller-identity",
	}, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	dataSourceOutputs := map[string]reflect.Type{
		"caller-identity": reflect.TypeFor[*svc.CallerIdentityDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awssts.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadSTSServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.Resources))
	require.Equal(t, []string{
		"caller-identity",
	}, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
