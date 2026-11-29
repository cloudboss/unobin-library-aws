package scheduler_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/scheduler"
	awsscheduler "github.com/cloudboss/unobin-library-aws/service/scheduler"
)

func TestLibraryRegistersScheduleResource(t *testing.T) {
	library := awsscheduler.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-scheduler", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType())
	require.Contains(t, library.Resources, "schedule")
	assert.Equal(t, reflect.TypeFor[*svc.ScheduleResourceOutput](),
		library.Resources["schedule"].OutputType())
	assert.Empty(t, library.DataSources)
	assert.Empty(t, library.Actions)
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsscheduler.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}
