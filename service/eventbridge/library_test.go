package eventbridge_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/eventbridge"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awseventbridge "github.com/cloudboss/unobin-library-aws/service/eventbridge"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersEventBridgeLocalKinds(t *testing.T) {
	lib := awseventbridge.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-eventbridge", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.DataSources))

	resourceOutputs := map[string]reflect.Type{
		"event-bus": reflect.TypeFor[*svc.EventBusResourceOutput](),
		"rule":      reflect.TypeFor[*svc.RuleResourceOutput](),
		"target":    reflect.TypeFor[*svc.TargetResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awseventbridge.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadEventBridgeServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.DataSources))
}
