package eks

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
)

// ClusterKubeAPIServerConfig configures API server events and NodePort allocation.
// Empty durations and zero numeric inputs are omitted from requests.
type ClusterKubeAPIServerConfig struct {
	EventTTL             *string                      `ub:"event-ttl"`
	ServiceNodePortRange *ClusterServiceNodePortRange `ub:"service-node-port-range"`
}

type ClusterServiceNodePortRange struct {
	MinPort *int32 `ub:"min-port"`
	MaxPort *int32 `ub:"max-port"`
}

// ClusterControllerManagerConfig configures HPA synchronization and pod cleanup.
// Omitted leaves retain their remote settings.
type ClusterControllerManagerConfig struct {
	HPAControllerConfig *ClusterHPAConfig `ub:"horizontal-pod-autoscaler-controller-config"`

	PodGCControllerConfig *ClusterPodGCControllerConfig `ub:"pod-gc-controller-config"`
}

type ClusterHPAConfig struct {
	HorizontalPodAutoscalerSyncPeriod *string `ub:"horizontal-pod-autoscaler-sync-period"`
}

type ClusterPodGCControllerConfig struct {
	TerminatedPodGCThreshold *int32 `ub:"terminated-pod-gc-threshold"`
}

// ClusterKubeSchedulerConfig configures resource scoring with ordered weights.
type ClusterKubeSchedulerConfig struct {
	NodeResourcesFit *ClusterNodeResourcesFit `ub:"node-resources-fit"`
}

type ClusterNodeResourcesFit struct {
	ScoringStrategy *ClusterScoringStrategy `ub:"scoring-strategy"`
}

type ClusterScoringStrategy struct {
	Type     *string                  `ub:"type"`
	Resource *[]ClusterResourceWeight `ub:"resource"`
}

type ClusterResourceWeight struct {
	Name   *string `ub:"name"`
	Weight *int32  `ub:"weight"`
}

func kubeAPIServerInput(config *ClusterKubeAPIServerConfig) *ekstypes.KubeApiServerConfigRequest {
	if config == nil {
		return nil
	}
	input := &ekstypes.KubeApiServerConfigRequest{EventTtl: nonzeroClusterValue(config.EventTTL)}
	if ports := config.ServiceNodePortRange; ports != nil {
		input.ServiceNodePortRange = &ekstypes.ServiceNodePortRange{
			MinPort: aws.ToInt32(ports.MinPort), MaxPort: aws.ToInt32(ports.MaxPort),
		}
	}
	return input
}

func kubeControllerManagerInput(
	config *ClusterControllerManagerConfig,
) *ekstypes.KubeControllerManagerConfigRequest {
	if config == nil {
		return nil
	}
	input := &ekstypes.KubeControllerManagerConfigRequest{}
	if hpa := config.HPAControllerConfig; hpa != nil {
		input.HorizontalPodAutoscalerControllerConfig =
			&ekstypes.HorizontalPodAutoscalerControllerConfigRequest{
				HorizontalPodAutoscalerSyncPeriod: nonzeroClusterValue(hpa.HorizontalPodAutoscalerSyncPeriod),
			}
	}
	if gc := config.PodGCControllerConfig; gc != nil {
		input.PodGcControllerConfig = &ekstypes.PodGcControllerConfigRequest{
			TerminatedPodGcThreshold: nonzeroClusterValue(gc.TerminatedPodGCThreshold),
		}
	}
	return input
}

func kubeSchedulerInput(config *ClusterKubeSchedulerConfig) *ekstypes.KubeSchedulerConfigRequest {
	if config == nil {
		return nil
	}
	input := &ekstypes.KubeSchedulerConfigRequest{}
	if fit := config.NodeResourcesFit; fit != nil {
		input.NodeResourcesFit = &ekstypes.NodeResourcesFitConfig{}
		if scoring := fit.ScoringStrategy; scoring != nil {
			input.NodeResourcesFit.ScoringStrategy = &ekstypes.ScoringStrategy{
				Type: ekstypes.ScoringStrategyType(aws.ToString(scoring.Type)),
			}
			if scoring.Resource != nil && len(*scoring.Resource) > 0 {
				resources := make([]ekstypes.ResourceWeight, 0, len(*scoring.Resource))
				for _, resource := range *scoring.Resource {
					resources = append(resources, ekstypes.ResourceWeight{
						Name: nonzeroClusterValue(resource.Name), Weight: nonzeroClusterValue(resource.Weight),
					})
				}
				input.NodeResourcesFit.ScoringStrategy.Resources = resources
			}
		}
	}
	return input
}

func nonzeroClusterValue[T ~string | ~int32](value *T) *T {
	var zero T
	if value == nil || *value == zero {
		return nil
	}
	return value
}
