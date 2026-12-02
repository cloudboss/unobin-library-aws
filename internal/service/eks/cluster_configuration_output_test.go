package eks

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterConfigurationOutputAbsence(t *testing.T) {
	assert.Nil(t, clusterNetworkOutput(nil))
	assert.Nil(t, kubeAPIServerOutput(nil))
	assert.Nil(t, kubeControllerManagerOutput(nil))
	assert.Nil(t, kubeSchedulerOutput(nil))
	assert.Equal(t, &ClusterKubeAPIServerConfig{},
		kubeAPIServerOutput(&ekstypes.KubeApiServerConfigResponse{}))
	assert.Equal(t, &ClusterControllerManagerConfig{},
		kubeControllerManagerOutput(&ekstypes.KubeControllerManagerConfigResponse{}))
	assert.Equal(t, &ClusterKubeSchedulerConfig{NodeResourcesFit: &ClusterNodeResourcesFit{}},
		kubeSchedulerOutput(&ekstypes.KubeSchedulerConfigResponse{
			NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{},
		}))
	for _, gateway := range []*ekstypes.GatewayApiConfiguration{
		nil, {}, {Crds: &ekstypes.CrdManagementConfiguration{}},
	} {
		output := clusterNetworkOutput(&ekstypes.KubernetesNetworkConfigResponse{
			ElasticLoadBalancing: &ekstypes.ElasticLoadBalancing{GatewayApi: gateway},
		})
		require.NotNil(t, output.ElasticLoadBalancing)
		if gateway == nil {
			assert.Nil(t, output.ElasticLoadBalancing.GatewayAPI)
		} else if gateway.Crds == nil {
			assert.Equal(t, &ClusterGatewayAPIOutput{}, output.ElasticLoadBalancing.GatewayAPI)
		} else {
			assert.Equal(t, &ClusterGatewayAPIOutput{CRDs: &ClusterGatewayCRDsOutput{}},
				output.ElasticLoadBalancing.GatewayAPI)
		}
	}
}

func TestClusterConfigurationResourceAndLookupOutputs(t *testing.T) {
	for _, managed := range []bool{true, false} {
		cluster := configurationSDKCluster(managed)
		resource := clusterOutput(cluster)
		lookup := clusterLookupOutput(cluster)
		want := tunedClusterResource()
		assert.Equal(t, want.KubeAPIServerConfig, resource.KubeAPIServerConfig)
		assert.Equal(t, want.KubeControllerManagerConfig, resource.KubeControllerManagerConfig)
		assert.Equal(t, want.KubeSchedulerConfig, resource.KubeSchedulerConfig)
		assert.Equal(t, &clusterLookupKubernetesNetwork{
			IPFamily: "ipv4", ServiceIPv4CIDR: "10.100.0.0/16",
			ElasticLoadBalancing: &ClusterElasticLoadBalancingOutput{
				Enabled: true,
				GatewayAPI: &ClusterGatewayAPIOutput{
					CRDs: &ClusterGatewayCRDsOutput{Managed: aws.Bool(managed)},
				},
			},
		}, resource.KubernetesNetworkConfig)
		assert.Equal(t, resource.KubernetesNetworkConfig, lookup.KubernetesNetworkConfig)
		assert.Equal(t, resource.KubeAPIServerConfig, lookup.KubeAPIServerConfig)
		assert.Equal(t, resource.KubeControllerManagerConfig, lookup.KubeControllerManagerConfig)
		assert.Equal(t, resource.KubeSchedulerConfig, lookup.KubeSchedulerConfig)
	}
}

func TestClusterOldSavedOutputsDecode(t *testing.T) {
	var output ClusterResourceOutput
	require.NoError(t, runtime.Decode(&output, map[string]any{
		"name": "example", "arn": "cluster-arn", "version": "1.35",
		"certificate-authority-data": "Y2E=", "endpoint": "https://eks.example",
	}))
	assert.Equal(t, ClusterResourceOutput{
		Name: "example", Arn: "cluster-arn", Version: "1.35",
		CertificateAuthorityData: "Y2E=", Endpoint: "https://eks.example",
	}, output)
}

func configurationSDKCluster(managed bool) *ekstypes.Cluster {
	hpa := &ekstypes.HorizontalPodAutoscalerControllerConfigResponse{
		HorizontalPodAutoscalerSyncPeriod: aws.String("30s"),
	}
	return &ekstypes.Cluster{
		Name: aws.String("example"), CreatedAt: aws.Time(time.Unix(0, 0)),
		KubernetesNetworkConfig: &ekstypes.KubernetesNetworkConfigResponse{
			IpFamily: ekstypes.IpFamilyIpv4, ServiceIpv4Cidr: aws.String("10.100.0.0/16"),
			ElasticLoadBalancing: &ekstypes.ElasticLoadBalancing{
				Enabled: aws.Bool(true), GatewayApi: &ekstypes.GatewayApiConfiguration{
					Crds: &ekstypes.CrdManagementConfiguration{Managed: aws.Bool(managed)},
				},
			},
		},
		KubeApiServerConfig: &ekstypes.KubeApiServerConfigResponse{
			EventTtl:             aws.String("2h"),
			ServiceNodePortRange: &ekstypes.ServiceNodePortRange{MinPort: 31000, MaxPort: 32000},
		},
		KubeControllerManagerConfig: &ekstypes.KubeControllerManagerConfigResponse{
			HorizontalPodAutoscalerControllerConfig: hpa,
			PodGcControllerConfig: &ekstypes.PodGcControllerConfigResponse{
				TerminatedPodGcThreshold: aws.Int32(1000),
			},
		},
		KubeSchedulerConfig: &ekstypes.KubeSchedulerConfigResponse{
			NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{
				ScoringStrategy: &ekstypes.ScoringStrategy{
					Type: ekstypes.ScoringStrategyTypeMostAllocated,
					Resources: []ekstypes.ResourceWeight{
						{Name: aws.String("memory"), Weight: aws.Int32(2)},
						{Name: aws.String("cpu"), Weight: aws.Int32(1)},
					},
				},
			},
		},
	}
}
