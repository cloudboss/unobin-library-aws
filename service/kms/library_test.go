package kms_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/kms"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awskms "github.com/cloudboss/unobin-library-aws/service/kms"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersKMSLocalKinds(t *testing.T) {
	lib := awskms.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-kms", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"key":   reflect.TypeFor[*svc.KeyResourceOutput](),
		"alias": reflect.TypeFor[*svc.AliasResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awskms.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadKMSServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.Actions))
}
