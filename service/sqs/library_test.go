package sqs_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/sqs"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awssqs "github.com/cloudboss/unobin-library-aws/service/sqs"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersSQSLocalResources(t *testing.T) {
	lib := awssqs.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-sqs", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"queue",
		"queue-policy",
	}, sortedKeys(lib.Resources))
	require.Empty(t, lib.Actions)

	outputs := map[string]reflect.Type{
		"queue":        reflect.TypeFor[*svc.QueueResourceOutput](),
		"queue-policy": reflect.TypeFor[*svc.QueuePolicyResourceOutput](),
	}
	for name, outputType := range outputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awssqs.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadSQSServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"queue",
		"queue-policy",
	}, sortedKeys(schema.Resources))
	require.Empty(t, schema.Actions)
}
