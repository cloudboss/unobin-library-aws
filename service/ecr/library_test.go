package ecr_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ecr"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsecr "github.com/cloudboss/unobin-library-aws/service/ecr"
)

func TestLibraryRegistersECRLocalKinds(t *testing.T) {
	lib := awsecr.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-ecr", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, lib.Actions)

	resourceOutputs := map[string]reflect.Type{
		"repository": reflect.TypeFor[*svc.RepositoryResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}

	dataSourceOutputs := map[string]reflect.Type{
		"image": reflect.TypeFor[*svc.ImageDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsecr.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadECRServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, schema.Actions)
}
