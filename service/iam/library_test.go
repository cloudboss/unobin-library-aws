package iam_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/iam"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsiam "github.com/cloudboss/unobin-library-aws/service/iam"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersIAMLocalKinds(t *testing.T) {
	lib := awsiam.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-iam", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Empty(t, sortedKeys(lib.Actions))

	resourcesOutputs := map[string]reflect.Type{
		"role":                    reflect.TypeFor[*svc.RoleResourceOutput](),
		"group":                   reflect.TypeFor[*svc.GroupResourceOutput](),
		"user":                    reflect.TypeFor[*svc.UserResourceOutput](),
		"access-key":              reflect.TypeFor[*svc.AccessKeyResourceOutput](),
		"policy":                  reflect.TypeFor[*svc.PolicyResourceOutput](),
		"instance-profile":        reflect.TypeFor[*svc.InstanceProfileResourceOutput](),
		"openid-connect-provider": reflect.TypeFor[*svc.OpenIDConnectProviderResourceOutput](),
		"role-policy-attachment":  reflect.TypeFor[*svc.RolePolicyAttachmentResourceOutput](),
		"group-policy-attachment": reflect.TypeFor[*svc.GroupPolicyAttachmentResourceOutput](),
		"user-policy-attachment":  reflect.TypeFor[*svc.UserPolicyAttachmentResourceOutput](),
		"role-policy":             reflect.TypeFor[*svc.RolePolicyResourceOutput](),
		"group-policy":            reflect.TypeFor[*svc.GroupPolicyResourceOutput](),
		"user-policy":             reflect.TypeFor[*svc.UserPolicyResourceOutput](),
	}
	for name, outputType := range resourcesOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
	dataSourcesOutputs := map[string]reflect.Type{
		"openid-connect-provider": reflect.TypeFor[*svc.OpenIDConnectProviderDataSourceOutput](),
	}
	for name, outputType := range dataSourcesOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}

}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsiam.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadIAMServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Empty(t, sortedKeys(schema.Actions))
}
