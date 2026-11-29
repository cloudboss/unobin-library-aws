package sns_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/sns"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awssns "github.com/cloudboss/unobin-library-aws/service/sns"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersSNSLocalKinds(t *testing.T) {
	lib := awssns.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-sns", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"topic",
		"topic-policy",
		"topic-subscription",
	}, sortedKeys(lib.Resources))
	require.Empty(t, sortedKeys(lib.DataSources))

	resourceOutputs := map[string]reflect.Type{
		"topic":              reflect.TypeFor[*svc.TopicResourceOutput](),
		"topic-policy":       reflect.TypeFor[*svc.TopicPolicyResourceOutput](),
		"topic-subscription": reflect.TypeFor[*svc.TopicSubscriptionResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awssns.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadSNSServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"topic",
		"topic-policy",
		"topic-subscription",
	}, sortedKeys(schema.Resources))
	require.Empty(t, sortedKeys(schema.DataSources))
}
