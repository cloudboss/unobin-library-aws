package sfn_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/sfn"
	awssfn "github.com/cloudboss/unobin-library-aws/service/sfn"
)

func TestLibraryRegistersStateMachineResource(t *testing.T) {
	library := awssfn.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-sfn", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType())
	require.Len(t, library.Resources, 1)
	require.Contains(t, library.Resources, "state-machine")
	assert.Equal(t, reflect.TypeFor[*svc.StateMachineResourceOutput](),
		library.Resources["state-machine"].OutputType())
	assert.Empty(t, library.DataSources)
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awssfn.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}
