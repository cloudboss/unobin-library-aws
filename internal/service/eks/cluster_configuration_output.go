package eks

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
)

func clusterNetworkOutput(
	config *ekstypes.KubernetesNetworkConfigResponse,
) *clusterLookupKubernetesNetwork {
	if config == nil {
		return nil
	}
	output := &clusterLookupKubernetesNetwork{
		IPFamily:        string(config.IpFamily),
		ServiceIPv4CIDR: aws.ToString(config.ServiceIpv4Cidr),
		ServiceIPv6CIDR: aws.ToString(config.ServiceIpv6Cidr),
	}
	if elb := config.ElasticLoadBalancing; elb != nil {
		output.ElasticLoadBalancing = &ClusterElasticLoadBalancingOutput{
			Enabled: aws.ToBool(elb.Enabled),
		}
		if gateway := elb.GatewayApi; gateway != nil {
			observed := &ClusterGatewayAPIOutput{}
			if gateway.Crds != nil {
				observed.CRDs = &ClusterGatewayCRDsOutput{Managed: gateway.Crds.Managed}
			}
			output.ElasticLoadBalancing.GatewayAPI = observed
		}
	}
	return output
}

func kubeAPIServerOutput(config *ekstypes.KubeApiServerConfigResponse) *ClusterKubeAPIServerConfig {
	if config == nil {
		return nil
	}
	output := &ClusterKubeAPIServerConfig{EventTTL: config.EventTtl}
	if ports := config.ServiceNodePortRange; ports != nil {
		output.ServiceNodePortRange = &ClusterServiceNodePortRange{
			MinPort: nonzeroClusterValue(&ports.MinPort),
			MaxPort: nonzeroClusterValue(&ports.MaxPort),
		}
	}
	return output
}

func kubeControllerManagerOutput(
	config *ekstypes.KubeControllerManagerConfigResponse,
) *ClusterControllerManagerConfig {
	if config == nil {
		return nil
	}
	output := &ClusterControllerManagerConfig{}
	if hpa := config.HorizontalPodAutoscalerControllerConfig; hpa != nil {
		output.HPAControllerConfig = &ClusterHPAConfig{
			HorizontalPodAutoscalerSyncPeriod: hpa.HorizontalPodAutoscalerSyncPeriod,
		}
	}
	if gc := config.PodGcControllerConfig; gc != nil {
		output.PodGCControllerConfig = &ClusterPodGCControllerConfig{
			TerminatedPodGCThreshold: gc.TerminatedPodGcThreshold,
		}
	}
	return output
}

func kubeSchedulerOutput(config *ekstypes.KubeSchedulerConfigResponse) *ClusterKubeSchedulerConfig {
	if config == nil {
		return nil
	}
	output := &ClusterKubeSchedulerConfig{}
	if fit := config.NodeResourcesFit; fit != nil {
		output.NodeResourcesFit = &ClusterNodeResourcesFit{}
		if scoring := fit.ScoringStrategy; scoring != nil {
			observed := &ClusterScoringStrategy{
				Type: nonzeroClusterValue(aws.String(string(scoring.Type))),
			}
			if scoring.Resources != nil {
				resources := make([]ClusterResourceWeight, 0, len(scoring.Resources))
				for _, resource := range scoring.Resources {
					resources = append(resources, ClusterResourceWeight{
						Name: resource.Name, Weight: resource.Weight,
					})
				}
				observed.Resource = &resources
			}
			output.NodeResourcesFit.ScoringStrategy = observed
		}
	}
	return output
}
