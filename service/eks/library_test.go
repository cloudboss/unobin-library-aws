package eks_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/eks"
	awseks "github.com/cloudboss/unobin-library-aws/service/eks"
)

func TestLibraryRegistersResources(t *testing.T) {
	library := awseks.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-eks", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType())
	require.Contains(t, library.Resources, "addon")
	assert.Equal(t, reflect.TypeFor[*svc.AddonResourceOutput](),
		library.Resources["addon"].OutputType())
	require.Contains(t, library.Resources, "cluster")
	assert.Equal(t, reflect.TypeFor[*svc.ClusterResourceOutput](),
		library.Resources["cluster"].OutputType())
	require.Contains(t, library.Resources, "fargate-profile")
	assert.Equal(t, reflect.TypeFor[*svc.FargateProfileResourceOutput](),
		library.Resources["fargate-profile"].OutputType())
	require.Contains(t, library.Resources, "node-group")
	assert.Equal(t, reflect.TypeFor[*svc.NodeGroupResourceOutput](),
		library.Resources["node-group"].OutputType())
	assert.NotContains(t, library.Actions, "cluster-auth")
	require.Contains(t, library.DataSources, "cluster-auth")
	assert.Equal(t, reflect.TypeFor[*svc.ClusterAuthDataSourceOutput](),
		library.DataSources["cluster-auth"].OutputType())
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awseks.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}
