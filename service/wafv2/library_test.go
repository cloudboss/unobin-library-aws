package wafv2_test

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/wafv2"
	awswafv2 "github.com/cloudboss/unobin-library-aws/service/wafv2"
)

func TestLibraryRegistersResources(t *testing.T) {
	library := awswafv2.Library()
	require.NotNil(t, library)
	assert.Equal(t, "aws-wafv2", library.Name)
	require.NotNil(t, library.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](),
		library.Configuration.ValueType())
	tests := map[string]struct {
		receiver reflect.Type
		output   reflect.Type
	}{
		"web-acl": {
			receiver: reflect.TypeFor[*svc.WebACLResource](),
			output:   reflect.TypeFor[*svc.WebACLResourceOutput](),
		},
		"web-acl-association": {
			receiver: reflect.TypeFor[*svc.WebACLAssociationResource](),
			output:   reflect.TypeFor[*svc.WebACLAssociationResourceOutput](),
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			registration := library.Resources[name]
			assert.Equal(t, tt.receiver, reflect.TypeOf(registration.NewReceiver()))
			assert.Equal(t, tt.output, registration.OutputType())
		})
	}
	assert.Empty(t, library.DataSources)
	assert.Empty(t, library.Actions)
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awswafv2.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}
