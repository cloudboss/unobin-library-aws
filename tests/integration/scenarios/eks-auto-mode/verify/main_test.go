package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyTags(t *testing.T) {
	apiError := errors.New("tag API unavailable")
	for _, tc := range []struct {
		name   string
		output *eks.ListTagsForResourceOutput
		err    error
		want   string
	}{
		{name: "current tags", output: &eks.ListTagsForResourceOutput{
			Tags: map[string]string{"phase": "updated", "aws:system": "value"},
		}},
		{name: "empty response", want: "tags"},
		{name: "empty tags", output: &eks.ListTagsForResourceOutput{}, want: "tags"},
		{name: "stale tags", output: &eks.ListTagsForResourceOutput{
			Tags: expectedTags(false),
		}, want: "tags"},
		{name: "extra tag", output: &eks.ListTagsForResourceOutput{
			Tags: map[string]string{"phase": "updated", "extra": "value"},
		}, want: "tags"},
		{name: "API error", err: apiError, want: "list EKS cluster tags"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeTagClient{output: tc.output, err: tc.err}
			err := verifyTags(context.Background(), client, "arn:cluster", true)
			assert.Equal(t, &eks.ListTagsForResourceInput{
				ResourceArn: aws.String("arn:cluster"),
			}, client.input)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
			if tc.err != nil {
				assert.ErrorIs(t, err, tc.err)
			}
		})
	}
}

type fakeTagClient struct {
	input  *eks.ListTagsForResourceInput
	output *eks.ListTagsForResourceOutput
	err    error
}

func (c *fakeTagClient) ListTagsForResource(
	_ context.Context, input *eks.ListTagsForResourceInput, _ ...func(*eks.Options),
) (*eks.ListTagsForResourceOutput, error) {
	c.input = input
	return c.output, c.err
}

func TestVerifyCloudAcceptsStaleDescribeTags(t *testing.T) {
	cluster := scenarioCluster(true)
	cluster.Tags = expectedTags(false)
	require.NoError(t, verifyCloud(cluster, true, false))
	client := &fakeTagClient{output: &eks.ListTagsForResourceOutput{Tags: expectedTags(true)}}
	require.NoError(t, verifyTags(context.Background(), client, aws.ToString(cluster.Arn), true))
}

func TestVerifyCloudConfiguration(t *testing.T) {
	for _, updated := range []bool{false, true} {
		cluster := scenarioCluster(updated)
		require.NoError(t, verifyCloud(cluster, updated, true))
		cluster.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayApi.Crds.Managed = nil
		assert.ErrorContains(t, verifyCloud(cluster, updated, true), "ownership")
		cluster = scenarioCluster(updated)
		resources := cluster.KubeSchedulerConfig.NodeResourcesFit.ScoringStrategy.Resources
		resources[0].Name = aws.String("memory")
		assert.ErrorContains(t, verifyCloud(cluster, updated, true), "scheduler")
		cluster = scenarioCluster(updated)
		cluster.KubeApiServerConfig.EventTtl = aws.String("wrong")
		assert.ErrorContains(t, verifyCloud(cluster, updated, true), "API server")
		cluster = scenarioCluster(updated)
		cluster.KubeControllerManagerConfig = nil
		assert.ErrorContains(t, verifyCloud(cluster, updated, true), "controller manager")
	}
}

func TestVerifyCloudSupportedEmulatorConfiguration(t *testing.T) {
	for _, updated := range []bool{false, true} {
		cluster := scenarioCluster(updated)
		cluster.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayApi = nil
		cluster.KubeApiServerConfig = nil
		cluster.KubeControllerManagerConfig = nil
		cluster.KubeSchedulerConfig = nil
		require.NoError(t, verifyCloud(cluster, updated, false))
		assert.ErrorContains(t, verifyCloud(cluster, updated, true), "ownership")
	}
}

func TestVerifyStateUsesConfiguredStateRootBesideBinary(t *testing.T) {
	for _, tc := range []struct{ updated, latest bool }{
		{false, false}, {true, false}, {false, true}, {true, true},
	} {
		updated := tc.updated
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "eks-auto-mode"), nil, 0o700))
		store, err := local.NewStore(filepath.Join(root, ".unobin", "state"),
			"eks-auto-mode", "config", encrypters.Noop{})
		require.NoError(t, err)
		cluster := scenarioCluster(updated)
		cluster.Tags = expectedTags(false)
		snapshot := state.NewSnapshot(state.FactoryInfo{Name: "eks-auto-mode"}, "config")
		snapshot.Outputs = map[string]any{"latest-features": tc.latest}
		if !tc.latest {
			cluster.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayApi = nil
			cluster.KubeApiServerConfig = nil
			cluster.KubeControllerManagerConfig = nil
			cluster.KubeSchedulerConfig = nil
		}
		for _, category := range []string{"resource", "data-source"} {
			address := "resource.cluster"
			if category == "data-source" {
				address = "data-source.cluster-lookup"
			}
			outputs := map[string]any{}
			inputs := map[string]any{}
			elb := map[string]any{"enabled": true}
			if tc.latest {
				outputs = expectedSettings(updated)
				inputs["kube-api-server-config"] = map[string]any{"event-ttl": "1h"}
				elb["gateway-api"] = map[string]any{"crds": map[string]any{"managed": !updated}}
			}
			outputs["arn"] = aws.ToString(cluster.Arn)
			outputs["tags"] = cluster.Tags
			outputs["kubernetes-network-config"] = map[string]any{
				"elastic-load-balancing": elb,
			}
			snapshot.Entries = append(snapshot.Entries, &state.Entry{
				Address: address, Category: category, Outputs: outputs,
				Binding: &state.Binding{Alias: "eks", Export: "cluster"},
				Inputs:  inputs,
			})
		}
		revision, err := store.Write(snapshot)
		require.NoError(t, err)
		require.NoError(t, store.SetCurrent(revision))
		require.NoError(t, verifyState(root, cluster, updated))
		snapshot.Find("data-source.cluster-lookup").Outputs["tags"] =
			map[string]string{"phase": "wrong"}
		revision, err = store.Write(snapshot)
		require.NoError(t, err)
		require.NoError(t, store.SetCurrent(revision))
		assert.ErrorContains(t, verifyState(root, cluster, updated), "tags")
	}
}

func scenarioCluster(updated bool) *ekstypes.Cluster {
	ttl, sync, scoring := "1h", "15s", ekstypes.ScoringStrategyTypeLeastAllocated
	minPort, maxPort, threshold, cpuWeight := int32(30000), int32(32767), int32(12500), int32(1)
	if updated {
		ttl, sync, scoring = "2h", "30s", ekstypes.ScoringStrategyTypeMostAllocated
		minPort, maxPort, threshold, cpuWeight = 31000, 32000, 1000, 2
	}
	hpa := &ekstypes.HorizontalPodAutoscalerControllerConfigResponse{
		HorizontalPodAutoscalerSyncPeriod: aws.String(sync),
	}
	return &ekstypes.Cluster{
		Name: aws.String(clusterName), Arn: aws.String("arn:cluster"),
		CreatedAt: aws.Time(time.Unix(12345, 0)), Status: ekstypes.ClusterStatusActive,
		Tags:          expectedTags(updated),
		ComputeConfig: &ekstypes.ComputeConfigResponse{Enabled: aws.Bool(true), NodePools: []string{}},
		StorageConfig: &ekstypes.StorageConfigResponse{
			BlockStorage: &ekstypes.BlockStorage{Enabled: aws.Bool(true)},
		},
		KubernetesNetworkConfig: &ekstypes.KubernetesNetworkConfigResponse{
			ElasticLoadBalancing: &ekstypes.ElasticLoadBalancing{
				Enabled: aws.Bool(true), GatewayApi: &ekstypes.GatewayApiConfiguration{
					Crds: &ekstypes.CrdManagementConfiguration{Managed: aws.Bool(!updated)},
				},
			},
		},
		KubeApiServerConfig: &ekstypes.KubeApiServerConfigResponse{
			EventTtl: aws.String(ttl), ServiceNodePortRange: &ekstypes.ServiceNodePortRange{
				MinPort: minPort, MaxPort: maxPort,
			},
		},
		KubeControllerManagerConfig: &ekstypes.KubeControllerManagerConfigResponse{
			HorizontalPodAutoscalerControllerConfig: hpa,
			PodGcControllerConfig: &ekstypes.PodGcControllerConfigResponse{
				TerminatedPodGcThreshold: aws.Int32(threshold),
			},
		},
		KubeSchedulerConfig: &ekstypes.KubeSchedulerConfigResponse{
			NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{ScoringStrategy: &ekstypes.ScoringStrategy{
				Type: scoring, Resources: []ekstypes.ResourceWeight{
					{Name: aws.String("cpu"), Weight: aws.Int32(cpuWeight)},
					{Name: aws.String("memory"), Weight: aws.Int32(1)},
				},
			}},
		},
	}
}
