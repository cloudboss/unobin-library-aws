package cloudfront_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/cloudfront"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awscloudfront "github.com/cloudboss/unobin-library-aws/service/cloudfront"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersCloudFrontLocalKinds(t *testing.T) {
	lib := awscloudfront.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-cloudfront", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"cache-policy",
		"origin-request-policy",
	}, sortedKeys(lib.DataSources))
	require.Equal(t, []string{
		"create-invalidation",
	}, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"origin-access-control":   reflect.TypeFor[*svc.OriginAccessControlResourceOutput](),
		"function":                reflect.TypeFor[*svc.FunctionResourceOutput](),
		"response-headers-policy": reflect.TypeFor[*svc.ResponseHeadersPolicyResourceOutput](),
		"distribution":            reflect.TypeFor[*svc.DistributionResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}

	dataSourceOutputs := map[string]reflect.Type{
		"cache-policy":          reflect.TypeFor[*svc.CachePolicyDataSourceOutput](),
		"origin-request-policy": reflect.TypeFor[*svc.OriginRequestPolicyDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}

	actionOutputs := map[string]reflect.Type{
		"create-invalidation": reflect.TypeFor[*svc.CreateInvalidationActionOutput](),
	}
	for name, outputType := range actionOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Actions[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awscloudfront.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadCloudFrontServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"cache-policy",
		"origin-request-policy",
	}, sortedKeys(schema.DataSources))
	require.Equal(t, []string{
		"create-invalidation",
	}, sortedKeys(schema.Actions))
}
