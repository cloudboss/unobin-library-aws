package eks

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterTuningUpdateSerializesBatch(t *testing.T) {
	r := tunedClusterResource()
	r.ControlPlaneScalingConfig = &ClusterControlPlaneScalingConfig{Tier: aws.String("tier-xl")}
	previous := fullClusterResource()
	client := finalReadClient()
	_, err := r.updateWithClient(context.Background(), client,
		runtime.Prior[ClusterResource, *ClusterResourceOutput, *awsCfg]{
			Inputs: *previous, Outputs: &ClusterResourceOutput{Name: "example"},
		}, newFakeClusterClock())
	require.NoError(t, err)
	assert.Equal(t, []string{"scaling", "wait:scaling", "tuning", "wait:tuning", "describe"},
		client.calls)
	assert.Equal(t, []*eks.UpdateClusterConfigInput{
		{
			Name:                      aws.String("example"),
			ControlPlaneScalingConfig: scalingInput(r.ControlPlaneScalingConfig),
		},
		{
			Name:                        aws.String("example"),
			KubeApiServerConfig:         kubeAPIServerInput(r.KubeAPIServerConfig),
			KubeControllerManagerConfig: kubeControllerManagerInput(r.KubeControllerManagerConfig),
			KubeSchedulerConfig:         kubeSchedulerInput(r.KubeSchedulerConfig),
		},
	}, client.configInputs)
	require.NoError(t, conditionalClusterReplacement(*previous, *r))
}

func TestClusterConfigurationSettingsComparison(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*ClusterResource, *clusterConfigurationPrior)
		calls []string
	}{
		{"old saved outputs", func(_ *ClusterResource, _ *clusterConfigurationPrior) {},
			[]string{"describe"}},
		{"matching observations", func(r *ClusterResource, p *clusterConfigurationPrior) {
			p.Observed = configurationOutput(r)
		}, []string{"describe"}},
		{"observed drift", func(r *ClusterResource, p *clusterConfigurationPrior) {
			drift := cloneClusterResource(t, *r)
			drift.KubeAPIServerConfig.EventTTL = aws.String("1h")
			drift.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(false)
			p.Observed = configurationOutput(&drift)
		}, []string{"auto", "wait:auto", "tuning", "wait:tuning", "describe"}},
		{"saved output drift", func(r *ClusterResource, p *clusterConfigurationPrior) {
			drift := cloneClusterResource(t, *r)
			drift.KubeAPIServerConfig.EventTTL = aws.String("1h")
			drift.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(false)
			p.Outputs = configurationOutput(&drift)
		}, []string{"auto", "wait:auto", "tuning", "wait:tuning", "describe"}},
		{"observed wins", func(r *ClusterResource, p *clusterConfigurationPrior) {
			p.Observed = configurationOutput(r)
			p.Outputs = configurationOutput(r)
			p.Outputs.KubeAPIServerConfig = &ClusterKubeAPIServerConfig{EventTTL: aws.String("1h")}
		}, []string{"describe"}},
		{"removal stops management", func(r *ClusterResource, p *clusterConfigurationPrior) {
			p.Observed = configurationOutput(r)
			r.KubeAPIServerConfig = nil
			r.KubeControllerManagerConfig = nil
			r.KubeSchedulerConfig = nil
			r.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = nil
		}, []string{"describe"}},
		{"partial leaf omission", func(r *ClusterResource, p *clusterConfigurationPrior) {
			p.Observed = &ClusterResourceOutput{
				KubeAPIServerConfig: &ClusterKubeAPIServerConfig{EventTTL: aws.String("1h")},
			}
			r.KubeAPIServerConfig.EventTTL = nil
		}, []string{"describe"}},
		{"zero leaves stop management", func(r *ClusterResource, p *clusterConfigurationPrior) {
			p.Observed = configurationOutput(r)
			r.KubeAPIServerConfig.EventTTL = aws.String("")
			r.KubeAPIServerConfig.ServiceNodePortRange.MinPort = aws.Int32(0)
		}, []string{"describe"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tunedClusterResource()
			r.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(true)
			prior := clusterConfigurationPrior{
				Inputs: cloneClusterResource(t, *r), Outputs: &ClusterResourceOutput{Name: "example"},
			}
			tc.edit(r, &prior)
			client := finalReadClient()
			_, err := r.updateWithClient(context.Background(), client, prior, newFakeClusterClock())
			require.NoError(t, err)
			assert.Equal(t, tc.calls, client.calls)
		})
	}
}

func TestClusterTuningRepairsEachObservedLeaf(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*ClusterResource)
	}{
		{"min port", func(r *ClusterResource) {
			r.KubeAPIServerConfig.ServiceNodePortRange.MinPort = aws.Int32(30000)
		}},
		{"max port", func(r *ClusterResource) {
			r.KubeAPIServerConfig.ServiceNodePortRange.MaxPort = aws.Int32(32767)
		}},
		{"HPA sync", func(r *ClusterResource) {
			hpa := r.KubeControllerManagerConfig.HPAControllerConfig
			hpa.HorizontalPodAutoscalerSyncPeriod = aws.String("15s")
		}},
		{"pod GC", func(r *ClusterResource) {
			r.KubeControllerManagerConfig.PodGCControllerConfig.TerminatedPodGCThreshold = aws.Int32(12500)
		}},
		{"scoring type", func(r *ClusterResource) {
			r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Type = aws.String("LeastAllocated")
		}},
		{"resource name", func(r *ClusterResource) {
			resources := r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resource
			(*resources)[0].Name = aws.String("cpu")
		}},
		{"resource weight", func(r *ClusterResource) {
			resources := r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resource
			(*resources)[0].Weight = aws.Int32(1)
		}},
		{"resource order", func(r *ClusterResource) {
			resources := r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resource
			(*resources)[0], (*resources)[1] = (*resources)[1], (*resources)[0]
		}},
		{"resource count", func(r *ClusterResource) {
			resources := r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resource
			*resources = (*resources)[:1]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tunedClusterResource()
			observed := cloneClusterResource(t, *r)
			tc.edit(&observed)
			client := finalReadClient()
			_, err := r.updateWithClient(context.Background(), client, clusterConfigurationPrior{
				Inputs: *r, Outputs: configurationOutput(r), Observed: configurationOutput(&observed),
			}, newFakeClusterClock())
			require.NoError(t, err)
			assert.Equal(t, []string{"tuning", "wait:tuning", "describe"}, client.calls)
			assert.Equal(t, []*eks.UpdateClusterConfigInput{{
				Name: aws.String("example"), KubeApiServerConfig: kubeAPIServerInput(r.KubeAPIServerConfig),
				KubeControllerManagerConfig: kubeControllerManagerInput(r.KubeControllerManagerConfig),
				KubeSchedulerConfig:         kubeSchedulerInput(r.KubeSchedulerConfig),
			}}, client.configInputs)
		})
	}
}

func TestClusterTuningUpdateOmitsUnmanagedObjects(t *testing.T) {
	r := fullClusterResource()
	previous := cloneClusterResource(t, *r)
	r.KubeAPIServerConfig = &ClusterKubeAPIServerConfig{EventTTL: aws.String("2h")}
	client := finalReadClient()
	_, err := r.updateWithClient(context.Background(), client, clusterConfigurationPrior{
		Inputs: previous, Outputs: configurationOutput(&previous),
	}, newFakeClusterClock())
	require.NoError(t, err)
	assert.Equal(t, []string{"tuning", "wait:tuning", "describe"}, client.calls)
	assert.Equal(t, []*eks.UpdateClusterConfigInput{{
		Name: aws.String("example"), KubeApiServerConfig: &ekstypes.KubeApiServerConfigRequest{
			EventTtl: aws.String("2h"),
		},
	}}, client.configInputs)
}

func TestClusterConfigurationUpdateFailuresStopMutations(t *testing.T) {
	for _, kind := range []string{"auto", "tuning"} {
		for _, failure := range []string{"missing ID", "request", "failed", "cancelled", "context"} {
			t.Run(kind+"/"+failure, func(t *testing.T) {
				r := tunedClusterResource()
				r.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(true)
				previous := cloneClusterResource(t, *r)
				if kind == "auto" {
					previous.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(false)
				} else {
					previous.KubeAPIServerConfig.EventTTL = aws.String("1h")
				}
				r.DeletionProtection = aws.Bool(true)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				client := &configurationFailureClient{
					fakeEKSClient: &fakeEKSClient{}, failure: failure, cancel: cancel,
				}
				if failure == "missing ID" {
					client.malformedUpdateKind = kind
				}
				output, err := r.updateWithClient(ctx, client, clusterConfigurationPrior{
					Inputs: previous, Outputs: &ClusterResourceOutput{Name: "example"},
				}, newFakeClusterClock())
				require.Error(t, err)
				assert.Nil(t, output)
				wantCalls := []string{kind}
				switch failure {
				case "missing ID":
					assert.ErrorContains(t, err, "response has no update ID")
				case "request":
					assert.ErrorIs(t, err, errConfigurationRequest)
				default:
					wantCalls = append(wantCalls, "wait:"+kind)
					if failure == "context" {
						assert.ErrorIs(t, err, context.Canceled)
					} else {
						assert.ErrorContains(t, err, "subnet-a: SubnetNotFound: subnet unavailable")
					}
				}
				assert.Equal(t, wantCalls, client.calls)
			})
		}
	}
}

var errConfigurationRequest = errors.New("configuration request failed")

type configurationFailureClient struct {
	*fakeEKSClient
	failure string
	cancel  context.CancelFunc
}

func (c *configurationFailureClient) UpdateClusterConfig(
	ctx context.Context, input *eks.UpdateClusterConfigInput, options ...func(*eks.Options),
) (*eks.UpdateClusterConfigOutput, error) {
	output, err := c.fakeEKSClient.UpdateClusterConfig(ctx, input, options...)
	if c.failure == "request" {
		return nil, errConfigurationRequest
	}
	return output, err
}

func (c *configurationFailureClient) DescribeUpdate(
	_ context.Context, input *eks.DescribeUpdateInput, _ ...func(*eks.Options),
) (*eks.DescribeUpdateOutput, error) {
	c.calls = append(c.calls, "wait:"+aws.ToString(input.UpdateId))
	status := ekstypes.UpdateStatusFailed
	if c.failure == "cancelled" {
		status = ekstypes.UpdateStatusCancelled
	}
	if c.failure == "context" {
		c.cancel()
		status = ekstypes.UpdateStatusInProgress
	}
	return &eks.DescribeUpdateOutput{Update: &ekstypes.Update{
		Id: input.UpdateId, Status: status,
		Errors: []ekstypes.ErrorDetail{{
			ErrorCode: ekstypes.ErrorCodeSubnetNotFound, ErrorMessage: aws.String("subnet unavailable"),
			ResourceIds: []string{"subnet-a"},
		}},
	}}, nil
}

type clusterConfigurationPrior = runtime.Prior[ClusterResource, *ClusterResourceOutput, *awsCfg]

func configurationOutput(r *ClusterResource) *ClusterResourceOutput {
	var network *clusterLookupKubernetesNetwork
	if r.KubernetesNetworkConfig != nil && r.KubernetesNetworkConfig.ElasticLoadBalancing != nil {
		elb := r.KubernetesNetworkConfig.ElasticLoadBalancing
		network = &clusterLookupKubernetesNetwork{
			ElasticLoadBalancing: &ClusterElasticLoadBalancingOutput{Enabled: elb.Enabled},
		}
		if elb.GatewayAPI != nil {
			network.ElasticLoadBalancing.GatewayAPI = &ClusterGatewayAPIOutput{
				CRDs: &ClusterGatewayCRDsOutput{Managed: aws.Bool(elb.GatewayAPI.CRDs.Managed)},
			}
		}
	}
	return &ClusterResourceOutput{
		Name: "example", KubernetesNetworkConfig: network,
		KubeAPIServerConfig:         r.KubeAPIServerConfig,
		KubeControllerManagerConfig: r.KubeControllerManagerConfig,
		KubeSchedulerConfig:         r.KubeSchedulerConfig,
	}
}
