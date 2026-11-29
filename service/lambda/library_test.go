package lambda_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/lambda"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awslambda "github.com/cloudboss/unobin-library-aws/service/lambda"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersLambdaLocalKinds(t *testing.T) {
	lib := awslambda.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-lambda", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"invoke",
	}, sortedKeys(lib.Actions))

	resourcesOutputs := map[string]reflect.Type{
		"function":             reflect.TypeFor[*svc.FunctionResourceOutput](),
		"alias":                reflect.TypeFor[*svc.AliasResourceOutput](),
		"permission":           reflect.TypeFor[*svc.PermissionResourceOutput](),
		"event-source-mapping": reflect.TypeFor[*svc.EventSourceMappingResourceOutput](),
		"function-url":         reflect.TypeFor[*svc.FunctionUrlResourceOutput](),
	}
	for name, outputType := range resourcesOutputs {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, lib.Resources, name)
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}

	actionsOutputs := map[string]reflect.Type{
		"invoke": reflect.TypeFor[*svc.InvokeActionOutput](),
	}
	for name, outputType := range actionsOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Actions[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awslambda.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadLambdaServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	for _, name := range []string{
		"alias", "event-source-mapping", "function", "function-url", "permission",
	} {
		require.Contains(t, schema.Resources, name)
	}
	require.Equal(t, []string{
		"invoke",
	}, sortedKeys(schema.Actions))
}
