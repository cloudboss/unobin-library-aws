package elbv2_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/elbv2"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awselbv2 "github.com/cloudboss/unobin-library-aws/service/elbv2"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersELBv2LocalKinds(t *testing.T) {
	lib := awselbv2.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-elbv2", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"listener",
		"listener-certificate",
		"listener-rule",
		"load-balancer",
		"target-group",
		"target-group-attachment",
	}, sortedKeys(lib.Resources))
	require.Empty(t, sortedKeys(lib.Actions))

	resourceOutputs := map[string]reflect.Type{
		"load-balancer":           reflect.TypeFor[*svc.LoadBalancerResourceOutput](),
		"target-group":            reflect.TypeFor[*svc.TargetGroupResourceOutput](),
		"target-group-attachment": reflect.TypeFor[*svc.TargetGroupAttachmentResourceOutput](),
		"listener":                reflect.TypeFor[*svc.ListenerResourceOutput](),
		"listener-rule":           reflect.TypeFor[*svc.ListenerRuleResourceOutput](),
		"listener-certificate":    reflect.TypeFor[*svc.ListenerCertificateResourceOutput](),
	}
	for name, outputType := range resourceOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awselbv2.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadELBv2ServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"listener",
		"listener-certificate",
		"listener-rule",
		"load-balancer",
		"target-group",
		"target-group-attachment",
	}, sortedKeys(schema.Resources))
	require.Empty(t, sortedKeys(schema.Actions))
}
