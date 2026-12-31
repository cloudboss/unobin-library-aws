package acm_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/acm"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsacm "github.com/cloudboss/unobin-library-aws/service/acm"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersACMLocalKinds(t *testing.T) {
	lib := awsacm.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-acm", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"acme-domain-validation",
		"acme-endpoint",
		"acme-external-account-binding",
		"certificate",
		"certificate-validation",
	}, sortedKeys(lib.Resources))
	require.Equal(t, []string{
		"acme-external-account-binding-credentials",
		"certificate",
	}, sortedKeys(lib.DataSources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"acme-domain-validation":        reflect.TypeFor[*svc.ACMEDomainValidationResourceOutput](),
		"acme-endpoint":                 reflect.TypeFor[*svc.ACMEEndpointResourceOutput](),
		"acme-external-account-binding": reflect.TypeFor[*svc.ACMEExternalAccountBindingResourceOutput](),
		"certificate":                   reflect.TypeFor[*svc.CertificateResourceOutput](),
		"certificate-validation":        reflect.TypeFor[*svc.CertificateValidationResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}

	credentials := reflect.TypeFor[*svc.ACMEExternalAccountBindingCredentialsDataSourceOutput]()
	dataSourceOutputs := map[string]reflect.Type{
		"acme-external-account-binding-credentials": credentials,
		"certificate": reflect.TypeFor[*svc.CertificateDataSourceOutput](),
	}
	for name, outputType := range dataSourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsacm.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadACMServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"acme-domain-validation",
		"acme-endpoint",
		"acme-external-account-binding",
		"certificate",
		"certificate-validation",
	}, sortedKeys(schema.Resources))
	require.Equal(t, []string{
		"acme-external-account-binding-credentials",
		"certificate",
	}, sortedKeys(schema.DataSources))
	require.Empty(t, sortedKeys(schema.Actions))
}
