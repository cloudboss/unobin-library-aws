package kinesis_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/kinesis"
	awskinesis "github.com/cloudboss/unobin-library-aws/service/kinesis"
)

func TestLibraryRegistersStreamResource(t *testing.T) {
	library := awskinesis.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-kinesis", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(
		t,
		reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType(),
	)
	require.Len(t, library.Resources, 1)
	require.Contains(t, library.Resources, "stream")
	assert.Equal(
		t,
		reflect.TypeFor[*svc.StreamResourceOutput](),
		library.Resources["stream"].OutputType(),
	)
	assert.Empty(t, library.DataSources)
	assert.Empty(t, library.Actions)
}
