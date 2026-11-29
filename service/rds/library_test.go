package rds_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/rds"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsrds "github.com/cloudboss/unobin-library-aws/service/rds"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersRDSLocalKinds(t *testing.T) {
	lib := awsrds.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-rds", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"cluster",
		"cluster-instance",
		"cluster-parameter-group",
		"instance",
		"parameter-group",
		"subnet-group",
	}, sortedKeys(lib.Resources))
	require.Empty(t, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"subnet-group":            reflect.TypeFor[*svc.SubnetGroupResourceOutput](),
		"parameter-group":         reflect.TypeFor[*svc.ParameterGroupResourceOutput](),
		"cluster-parameter-group": reflect.TypeFor[*svc.ClusterParameterGroupResourceOutput](),
		"cluster":                 reflect.TypeFor[*svc.ClusterResourceOutput](),
		"cluster-instance":        reflect.TypeFor[*svc.ClusterInstanceResourceOutput](),
		"instance":                reflect.TypeFor[*svc.InstanceResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsrds.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadRDSServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"cluster",
		"cluster-instance",
		"cluster-parameter-group",
		"instance",
		"parameter-group",
		"subnet-group",
	}, sortedKeys(schema.Resources))
	require.Empty(t, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
