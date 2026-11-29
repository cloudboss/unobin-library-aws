package opensearch_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/opensearch"
	awsopensearch "github.com/cloudboss/unobin-library-aws/service/opensearch"
)

func TestLibraryRegistersDomainResource(t *testing.T) {
	library := awsopensearch.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-opensearch", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType())
	require.Len(t, library.Resources, 1)
	require.Contains(t, library.Resources, "domain")
	assert.Equal(t, reflect.TypeFor[*svc.DomainResourceOutput](),
		library.Resources["domain"].OutputType())
	assert.Empty(t, library.DataSources)
	assert.Empty(t, library.Actions)
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsopensearch.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}
