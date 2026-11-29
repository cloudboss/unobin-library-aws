package ec2_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ec2"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsec2 "github.com/cloudboss/unobin-library-aws/service/ec2"
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestLibraryRegistersEC2LocalKinds(t *testing.T) {
	lib := awsec2.Library()
	require.NotNil(t, lib)
	require.Equal(t, "aws-ec2", lib.Name)
	require.NotNil(t, lib.Configuration)
	require.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{
		"ami",
		"availability-zones",
		"security-group",
		"subnet",
		"subnets",
		"vpc",
	}, sortedKeys(lib.DataSources))

	resourcesOutputs := map[string]reflect.Type{
		"vpc":                         reflect.TypeFor[*svc.VpcResourceOutput](),
		"security-group":              reflect.TypeFor[*svc.SecurityGroupResourceOutput](),
		"security-group-ingress-rule": reflect.TypeFor[*svc.SecurityGroupIngressRuleResourceOutput](),
		"security-group-egress-rule":  reflect.TypeFor[*svc.SecurityGroupEgressRuleResourceOutput](),
		"subnet":                      reflect.TypeFor[*svc.SubnetResourceOutput](),
		"volume":                      reflect.TypeFor[*svc.VolumeResourceOutput](),
		"launch-template":             reflect.TypeFor[*svc.LaunchTemplateResourceOutput](),
		"internet-gateway":            reflect.TypeFor[*svc.InternetGatewayResourceOutput](),
		"route-table":                 reflect.TypeFor[*svc.RouteTableResourceOutput](),
		"route":                       reflect.TypeFor[*svc.RouteResourceOutput](),
		"route-table-association":     reflect.TypeFor[*svc.RouteTableAssociationResourceOutput](),
		"eip":                         reflect.TypeFor[*svc.EipResourceOutput](),
		"nat-gateway":                 reflect.TypeFor[*svc.NatGatewayResourceOutput](),
		"vpc-endpoint":                reflect.TypeFor[*svc.VpcEndpointResourceOutput](),
		"key-pair":                    reflect.TypeFor[*svc.KeyPairResourceOutput](),
		"instance":                    reflect.TypeFor[*svc.InstanceResourceOutput](),
	}
	for name, outputType := range resourcesOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.Resources[name].OutputType())
		})
	}
	dataSourcesOutputs := map[string]reflect.Type{
		"ami":                reflect.TypeFor[*svc.AMIDataSourceOutput](),
		"availability-zones": reflect.TypeFor[*svc.AvailabilityZonesDataSourceOutput](),
		"subnets":            reflect.TypeFor[*svc.SubnetsDataSourceOutput](),
		"subnet":             reflect.TypeFor[*svc.SubnetDataSourceOutput](),
		"security-group":     reflect.TypeFor[*svc.SecurityGroupDataSourceOutput](),
		"vpc":                reflect.TypeFor[*svc.VpcDataSourceOutput](),
	}
	for name, outputType := range dataSourcesOutputs {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, outputType, lib.DataSources[name].OutputType())
		})
	}

}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsec2.Library().Configuration)
	require.NoError(t, err)
	require.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	require.NotEmpty(t, view.SchemaDigest)
}

func TestReadEC2ServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	require.Equal(t, []string{
		"ami",
		"availability-zones",
		"security-group",
		"subnet",
		"subnets",
		"vpc",
	}, sortedKeys(schema.DataSources))
}
