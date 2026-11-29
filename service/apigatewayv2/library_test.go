package apigatewayv2_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/apigatewayv2"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsapigatewayv2 "github.com/cloudboss/unobin-library-aws/service/apigatewayv2"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersAPIGatewayV2LocalKinds(t *testing.T) {
	lib := awsapigatewayv2.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-apigatewayv2", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"api":         reflect.TypeFor[*svc.ApiResourceOutput](),
		"integration": reflect.TypeFor[*svc.IntegrationResourceOutput](),
		"authorizer":  reflect.TypeFor[*svc.AuthorizerResourceOutput](),
		"route":       reflect.TypeFor[*svc.RouteResourceOutput](),
		"stage":       reflect.TypeFor[*svc.StageResourceOutput](),
		"domain-name": reflect.TypeFor[*svc.DomainNameResourceOutput](),
		"api-mapping": reflect.TypeFor[*svc.ApiMappingResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsapigatewayv2.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadAPIGatewayV2ServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
