package meta_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/meta"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsmeta "github.com/cloudboss/unobin-library-aws/meta"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersMetaKinds(t *testing.T) {
	lib := awsmeta.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-meta", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.Resources))
	require.Equal(t, []string{
		"arn",
		"ip-ranges",
		"partition",
		"region",
		"regions",
		"service",
		"service-principal",
	}, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	dataSourceOutputs := map[string]reflect.Type{
		"arn":               reflect.TypeFor[*svc.ARNDataSourceOutput](),
		"ip-ranges":         reflect.TypeFor[*svc.IPRangesDataSourceOutput](),
		"partition":         reflect.TypeFor[*svc.PartitionDataSourceOutput](),
		"region":            reflect.TypeFor[*svc.RegionDataSourceOutput](),
		"regions":           reflect.TypeFor[*svc.RegionsDataSourceOutput](),
		"service":           reflect.TypeFor[*svc.ServiceDataSourceOutput](),
		"service-principal": reflect.TypeFor[*svc.ServicePrincipalDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsmeta.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadMetaSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.Resources))
	require.Equal(t, []string{
		"arn",
		"ip-ranges",
		"partition",
		"region",
		"regions",
		"service",
		"service-principal",
	}, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
