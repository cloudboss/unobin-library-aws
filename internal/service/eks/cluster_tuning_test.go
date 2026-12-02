package eks

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterTuningRequests(t *testing.T) {
	r := tunedClusterResource()
	assert.Equal(t, &ekstypes.KubeApiServerConfigRequest{
		EventTtl:             aws.String("2h"),
		ServiceNodePortRange: &ekstypes.ServiceNodePortRange{MinPort: 31000, MaxPort: 32000},
	}, kubeAPIServerInput(r.KubeAPIServerConfig))
	assert.Equal(t, &ekstypes.KubeControllerManagerConfigRequest{
		HorizontalPodAutoscalerControllerConfig: &ekstypes.HorizontalPodAutoscalerControllerConfigRequest{
			HorizontalPodAutoscalerSyncPeriod: aws.String("30s"),
		},
		PodGcControllerConfig: &ekstypes.PodGcControllerConfigRequest{
			TerminatedPodGcThreshold: aws.Int32(1000),
		},
	}, kubeControllerManagerInput(r.KubeControllerManagerConfig))
	assert.Equal(t, &ekstypes.KubeSchedulerConfigRequest{
		NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{
			ScoringStrategy: &ekstypes.ScoringStrategy{
				Type: ekstypes.ScoringStrategyTypeMostAllocated,
				Resources: []ekstypes.ResourceWeight{
					{Name: aws.String("memory"), Weight: aws.Int32(2)},
					{Name: aws.String("cpu"), Weight: aws.Int32(1)},
				},
			},
		},
	}, kubeSchedulerInput(r.KubeSchedulerConfig))
}

func TestClusterTuningRequestsPreserveOmission(t *testing.T) {
	assert.Nil(t, kubeAPIServerInput(nil))
	assert.Nil(t, kubeControllerManagerInput(nil))
	assert.Nil(t, kubeSchedulerInput(nil))
	assert.Equal(t, &ekstypes.KubeApiServerConfigRequest{
		ServiceNodePortRange: &ekstypes.ServiceNodePortRange{},
	}, kubeAPIServerInput(&ClusterKubeAPIServerConfig{
		EventTTL: aws.String(""),
		ServiceNodePortRange: &ClusterServiceNodePortRange{
			MinPort: aws.Int32(0), MaxPort: aws.Int32(0),
		},
	}))
	hpa := &ekstypes.HorizontalPodAutoscalerControllerConfigRequest{}
	assert.Equal(t, &ekstypes.KubeControllerManagerConfigRequest{
		HorizontalPodAutoscalerControllerConfig: hpa,
		PodGcControllerConfig:                   &ekstypes.PodGcControllerConfigRequest{},
	}, kubeControllerManagerInput(&ClusterControllerManagerConfig{
		HPAControllerConfig:   &ClusterHPAConfig{HorizontalPodAutoscalerSyncPeriod: aws.String("")},
		PodGCControllerConfig: &ClusterPodGCControllerConfig{TerminatedPodGCThreshold: aws.Int32(0)},
	}))
	assert.Equal(t, &ekstypes.KubeSchedulerConfigRequest{
		NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{
			ScoringStrategy: &ekstypes.ScoringStrategy{Resources: []ekstypes.ResourceWeight{{}, {}}},
		},
	}, kubeSchedulerInput(&ClusterKubeSchedulerConfig{
		NodeResourcesFit: &ClusterNodeResourcesFit{ScoringStrategy: &ClusterScoringStrategy{
			Resource: &[]ClusterResourceWeight{{}, {Name: aws.String(""), Weight: aws.Int32(0)}},
		}},
	}))
}

func TestClusterTuningIntegerInputs(t *testing.T) {
	for _, value := range []int64{math.MinInt32, math.MaxInt32, math.MinInt32 - 1, math.MaxInt32 + 1} {
		var r ClusterResource
		err := runtime.Decode(&r, map[string]any{
			"kube-api-server-config": map[string]any{
				"service-node-port-range": map[string]any{"min-port": value},
			},
		})
		if value < math.MinInt32 || value > math.MaxInt32 {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		assert.Equal(t, int32(value), kubeAPIServerInput(r.KubeAPIServerConfig).
			ServiceNodePortRange.MinPort)
	}
}

func TestClusterTuningEmptyResourcesCreate(t *testing.T) {
	r := tunedClusterResource()
	r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resource = &[]ClusterResourceWeight{}
	assert.Nil(t, r.createInput().KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resources)
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/clusters", req.URL.Path)
		require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
		_, _ = w.Write([]byte(`{"cluster":{"name":"example"}}`))
	}))
	defer server.Close()
	_, err := clusterHTTPClient(server.URL).CreateCluster(context.Background(), r.createInput())
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"nodeResourcesFit": map[string]any{
			"scoringStrategy": map[string]any{"type": "MostAllocated"},
		},
	}, payload["kubeSchedulerConfig"])
}

func TestClusterTuningEmptyResourcesUpdate(t *testing.T) {
	for _, unrelated := range []bool{false, true} {
		t.Run(map[bool]string{false: "removal only", true: "unrelated tuning"}[unrelated],
			func(t *testing.T) {
				r := tunedClusterResource()
				previous := cloneClusterResource(t, *r)
				r.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resource =
					&[]ClusterResourceWeight{}
				if unrelated {
					r.KubeAPIServerConfig.EventTTL = aws.String("3h")
				}
				client := finalReadClient()
				client.describeResults[0].cluster.KubeSchedulerConfig =
					&ekstypes.KubeSchedulerConfigResponse{
						NodeResourcesFit: kubeSchedulerInput(previous.KubeSchedulerConfig).NodeResourcesFit,
					}
				output, err := r.updateWithClient(context.Background(), client, clusterConfigurationPrior{
					Inputs: previous, Outputs: configurationOutput(&previous),
					Observed: configurationOutput(&previous),
				}, newFakeClusterClock())
				require.NoError(t, err)
				assert.Equal(t, previous.KubeSchedulerConfig, output.KubeSchedulerConfig)
				if !unrelated {
					assert.Equal(t, []string{"describe"}, client.calls)
					assert.Empty(t, client.configInputs)
					return
				}
				assert.Equal(t, []string{"tuning", "wait:tuning", "describe"}, client.calls)
				assert.Equal(t, []*eks.UpdateClusterConfigInput{{
					Name:                        aws.String("example"),
					KubeApiServerConfig:         kubeAPIServerInput(r.KubeAPIServerConfig),
					KubeControllerManagerConfig: kubeControllerManagerInput(r.KubeControllerManagerConfig),
					KubeSchedulerConfig: &ekstypes.KubeSchedulerConfigRequest{
						NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{
							ScoringStrategy: &ekstypes.ScoringStrategy{
								Type: ekstypes.ScoringStrategyTypeMostAllocated,
							},
						},
					},
				}}, client.configInputs)
			})
	}
}

func TestClusterTuningUpdateHTTP(t *testing.T) {
	r := tunedClusterResource()
	var payload map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/clusters/example/update-config", req.URL.Path)
		require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
		delete(payload, "clientRequestToken")
		_, _ = w.Write([]byte(`{"update":{"id":"tuning"}}`))
	}))
	defer server.Close()
	_, err := clusterHTTPClient(server.URL).UpdateClusterConfig(context.Background(),
		&eks.UpdateClusterConfigInput{
			Name: aws.String("example"), KubeApiServerConfig: kubeAPIServerInput(r.KubeAPIServerConfig),
			KubeControllerManagerConfig: kubeControllerManagerInput(r.KubeControllerManagerConfig),
			KubeSchedulerConfig:         kubeSchedulerInput(r.KubeSchedulerConfig),
		})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"kubeApiServerConfig": map[string]any{
			"eventTtl":             "2h",
			"serviceNodePortRange": map[string]any{"minPort": float64(31000), "maxPort": float64(32000)},
		},
		"kubeControllerManagerConfig": map[string]any{
			"horizontalPodAutoscalerControllerConfig": map[string]any{
				"horizontalPodAutoscalerSyncPeriod": "30s",
			},
			"podGcControllerConfig": map[string]any{"terminatedPodGcThreshold": float64(1000)},
		},
		"kubeSchedulerConfig": map[string]any{
			"nodeResourcesFit": map[string]any{"scoringStrategy": map[string]any{
				"type": "MostAllocated",
				"resources": []any{
					map[string]any{"name": "memory", "weight": float64(2)},
					map[string]any{"name": "cpu", "weight": float64(1)},
				},
			}},
		},
	}, payload)
}

func tunedClusterResource() *ClusterResource {
	r := fullClusterResource()
	r.KubeAPIServerConfig = &ClusterKubeAPIServerConfig{
		EventTTL: aws.String("2h"),
		ServiceNodePortRange: &ClusterServiceNodePortRange{
			MinPort: aws.Int32(31000), MaxPort: aws.Int32(32000),
		},
	}
	r.KubeControllerManagerConfig = &ClusterControllerManagerConfig{
		HPAControllerConfig:   &ClusterHPAConfig{HorizontalPodAutoscalerSyncPeriod: aws.String("30s")},
		PodGCControllerConfig: &ClusterPodGCControllerConfig{TerminatedPodGCThreshold: aws.Int32(1000)},
	}
	r.KubeSchedulerConfig = &ClusterKubeSchedulerConfig{
		NodeResourcesFit: &ClusterNodeResourcesFit{ScoringStrategy: &ClusterScoringStrategy{
			Type: aws.String("MostAllocated"),
			Resource: &[]ClusterResourceWeight{
				{Name: aws.String("memory"), Weight: aws.Int32(2)},
				{Name: aws.String("cpu"), Weight: aws.Int32(1)},
			},
		}},
	}
	return r
}
