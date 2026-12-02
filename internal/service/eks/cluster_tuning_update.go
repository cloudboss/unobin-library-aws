package eks

import "github.com/cloudboss/unobin/pkg/runtime"

type clusterTuningValues struct {
	eventTTL       *string
	minPort        *int32
	maxPort        *int32
	hpaSyncPeriod  *string
	podGCThreshold *int32
	scoringType    *string
	resources      *[]ClusterResourceWeight
}

func tuningValues(
	api *ClusterKubeAPIServerConfig,
	controller *ClusterControllerManagerConfig,
	scheduler *ClusterKubeSchedulerConfig,
) clusterTuningValues {
	var values clusterTuningValues
	if api != nil {
		values.eventTTL = nonzeroClusterValue(api.EventTTL)
		if ports := api.ServiceNodePortRange; ports != nil {
			values.minPort = nonzeroClusterValue(ports.MinPort)
			values.maxPort = nonzeroClusterValue(ports.MaxPort)
		}
	}
	if controller != nil {
		if hpa := controller.HPAControllerConfig; hpa != nil {
			values.hpaSyncPeriod = nonzeroClusterValue(hpa.HorizontalPodAutoscalerSyncPeriod)
		}
		if gc := controller.PodGCControllerConfig; gc != nil {
			values.podGCThreshold = nonzeroClusterValue(gc.TerminatedPodGCThreshold)
		}
	}
	if scheduler != nil && scheduler.NodeResourcesFit != nil {
		if scoring := scheduler.NodeResourcesFit.ScoringStrategy; scoring != nil {
			values.scoringType = scoring.Type
			values.resources = scoring.Resource
		}
	}
	return values
}

func outputTuningValues(output *ClusterResourceOutput) clusterTuningValues {
	if output == nil {
		return clusterTuningValues{}
	}
	return tuningValues(output.KubeAPIServerConfig,
		output.KubeControllerManagerConfig, output.KubeSchedulerConfig)
}

func clusterTuningChanged(
	desired ClusterResource,
	prior runtime.Prior[ClusterResource, *ClusterResourceOutput, *awsCfg],
) bool {
	current := tuningValues(desired.KubeAPIServerConfig,
		desired.KubeControllerManagerConfig, desired.KubeSchedulerConfig)
	observed := outputTuningValues(prior.Observed)
	saved := outputTuningValues(prior.Outputs)
	previous := tuningValues(prior.Inputs.KubeAPIServerConfig,
		prior.Inputs.KubeControllerManagerConfig, prior.Inputs.KubeSchedulerConfig)
	return managedClusterValueChanged(current.eventTTL,
		observed.eventTTL, saved.eventTTL, previous.eventTTL) ||
		managedClusterValueChanged(current.minPort,
			observed.minPort, saved.minPort, previous.minPort) ||
		managedClusterValueChanged(current.maxPort,
			observed.maxPort, saved.maxPort, previous.maxPort) ||
		managedClusterValueChanged(current.hpaSyncPeriod,
			observed.hpaSyncPeriod, saved.hpaSyncPeriod, previous.hpaSyncPeriod) ||
		managedClusterValueChanged(current.podGCThreshold,
			observed.podGCThreshold, saved.podGCThreshold, previous.podGCThreshold) ||
		managedClusterValueChanged(current.scoringType,
			observed.scoringType, saved.scoringType, previous.scoringType) ||
		managedClusterResourcesChanged(current.resources,
			observed.resources, saved.resources, previous.resources)
}

func managedClusterValueChanged[T comparable](desired *T, candidates ...*T) bool {
	if desired == nil {
		return false
	}
	for _, candidate := range candidates {
		if candidate != nil {
			return *desired != *candidate
		}
	}
	return true
}

func managedClusterResourcesChanged(
	desired *[]ClusterResourceWeight, candidates ...*[]ClusterResourceWeight,
) bool {
	if desired == nil || len(*desired) == 0 {
		return false
	}
	for _, candidate := range candidates {
		if candidate != nil {
			if len(*desired) != len(*candidate) {
				return true
			}
			break
		}
	}
	for i, resource := range *desired {
		var names []*string
		var weights []*int32
		for _, candidate := range candidates {
			if candidate != nil && i < len(*candidate) {
				names = append(names, nonzeroClusterValue((*candidate)[i].Name))
				weights = append(weights, nonzeroClusterValue((*candidate)[i].Weight))
			}
		}
		if managedClusterValueChanged(nonzeroClusterValue(resource.Name), names...) ||
			managedClusterValueChanged(nonzeroClusterValue(resource.Weight), weights...) {
			return true
		}
	}
	return false
}

func clusterGatewayChanged(
	desired ClusterResource,
	prior runtime.Prior[ClusterResource, *ClusterResourceOutput, *awsCfg],
) bool {
	return managedClusterValueChanged(gatewayOwnership(desired.KubernetesNetworkConfig),
		outputGatewayOwnership(prior.Observed), outputGatewayOwnership(prior.Outputs),
		gatewayOwnership(prior.Inputs.KubernetesNetworkConfig))
}

func gatewayOwnership(network *ClusterKubernetesNetworkConfig) *bool {
	if network == nil || network.ElasticLoadBalancing == nil ||
		network.ElasticLoadBalancing.GatewayAPI == nil {
		return nil
	}
	return &network.ElasticLoadBalancing.GatewayAPI.CRDs.Managed
}

func outputGatewayOwnership(output *ClusterResourceOutput) *bool {
	if output == nil || output.KubernetesNetworkConfig == nil ||
		output.KubernetesNetworkConfig.ElasticLoadBalancing == nil {
		return nil
	}
	gateway := output.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI
	if gateway == nil || gateway.CRDs == nil {
		return nil
	}
	return gateway.CRDs.Managed
}
