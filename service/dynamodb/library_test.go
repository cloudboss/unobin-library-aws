package dynamodb_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/dynamodb"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsdynamodb "github.com/cloudboss/unobin-library-aws/service/dynamodb"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersDynamoDBLocalKinds(t *testing.T) {
	lib := awsdynamodb.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-dynamodb", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"table",
	}, sortedKeys(lib.Resources))

	resourceOutputs := map[string]reflect.Type{
		"table": reflect.TypeFor[*svc.TableResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsdynamodb.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadDynamoDBServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"table",
	}, sortedKeys(schema.Resources))
}
