package cloudwatchlogs_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/cloudwatchlogs"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awscloudwatchlogs "github.com/cloudboss/unobin-library-aws/service/cloudwatchlogs"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersCloudWatchLogsLocalKinds(t *testing.T) {
	lib := awscloudwatchlogs.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-cloudwatchlogs", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"log-group":           reflect.TypeFor[*svc.LogGroupResourceOutput](),
		"subscription-filter": reflect.TypeFor[*svc.SubscriptionFilterResourceOutput](),
		"metric-filter":       reflect.TypeFor[*svc.MetricFilterResourceOutput](),
		"resource-policy":     reflect.TypeFor[*svc.ResourcePolicyResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awscloudwatchlogs.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadCloudWatchLogsServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
