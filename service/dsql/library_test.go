package dsql_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/dsql"
	awsdsql "github.com/cloudboss/unobin-library-aws/service/dsql"
)

func TestLibraryRegistersDSQLResources(t *testing.T) {
	library := awsdsql.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-dsql", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType())
	require.Len(t, library.Resources, 2)
	require.Contains(t, library.Resources, "cluster")
	require.Contains(t, library.Resources, "cluster-peering")
	assert.Equal(t, reflect.TypeFor[*svc.ClusterResourceOutput](),
		library.Resources["cluster"].OutputType())
	assert.Equal(t, reflect.TypeFor[*svc.ClusterPeeringResourceOutput](),
		library.Resources["cluster-peering"].OutputType())
	assert.Empty(t, library.DataSources)
	assert.Empty(t, library.Actions)
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsdsql.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}
