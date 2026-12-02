package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/state/local"
)

const clusterName = "unobin-it-eks-auto-mode"

type tagClient interface {
	ListTagsForResource(context.Context, *eks.ListTagsForResourceInput,
		...func(*eks.Options)) (*eks.ListTagsForResourceOutput, error)
}

func verifyTags(ctx context.Context, client tagClient, arn string, updated bool) error {
	output, err := client.ListTagsForResource(ctx, &eks.ListTagsForResourceInput{
		ResourceArn: aws.String(arn),
	})
	if err != nil {
		return fmt.Errorf("list EKS cluster tags: %w", err)
	}
	var tags map[string]string
	if output != nil {
		tags = maps.Clone(output.Tags)
	}
	for key := range tags {
		if strings.HasPrefix(key, "aws:") {
			delete(tags, key)
		}
	}
	if !maps.Equal(tags, expectedTags(updated)) {
		return fmt.Errorf("cluster tags are %v, want %v", tags, expectedTags(updated))
	}
	return nil
}

type clusterIdentity struct {
	ARN       string `json:"arn"`
	CreatedAt string `json:"created-at"`
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	phase := os.Getenv("VERIFY_PHASE")
	if phase != "applied" && phase != "updated" && phase != "destroyed" {
		return fmt.Errorf("invalid verification phase %q", phase)
	}
	client := eks.NewFromConfig(cfg)
	output, err := client.DescribeCluster(ctx, &eks.DescribeClusterInput{
		Name: aws.String(clusterName),
	})
	if phase == "destroyed" {
		var notFound *ekstypes.ResourceNotFoundException
		if errors.As(err, &notFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.New("auto mode cluster still exists")
	}
	if err != nil {
		return err
	}
	if output == nil {
		return errors.New("DescribeCluster returned no response")
	}
	updated := phase == "updated"
	root := os.Getenv("VERIFY_BUILD_DIR")
	if err := verifyState(root, output.Cluster, updated); err != nil {
		return err
	}
	if err := verifyTags(ctx, client, aws.ToString(output.Cluster.Arn), updated); err != nil {
		return err
	}
	identity := clusterIdentity{
		ARN:       aws.ToString(output.Cluster.Arn),
		CreatedAt: output.Cluster.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
	path := filepath.Join(root, "cluster-identity.json")
	if !updated {
		data, err := json.Marshal(identity)
		if err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o600)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var previous clusterIdentity
	if err := json.Unmarshal(data, &previous); err != nil {
		return err
	}
	if previous != identity {
		return fmt.Errorf("cluster identity changed: got %+v, want %+v", identity, previous)
	}
	return nil
}

func verifyCloud(cluster *ekstypes.Cluster, updated, latestFeatures bool) error {
	if cluster == nil || aws.ToString(cluster.Name) != clusterName ||
		aws.ToString(cluster.Arn) == "" || cluster.CreatedAt == nil ||
		cluster.CreatedAt.IsZero() || cluster.Status != ekstypes.ClusterStatusActive {
		return errors.New("cluster identity or ACTIVE status is missing")
	}
	if cluster.ComputeConfig == nil || !aws.ToBool(cluster.ComputeConfig.Enabled) ||
		len(cluster.ComputeConfig.NodePools) != 0 || cluster.StorageConfig == nil ||
		cluster.StorageConfig.BlockStorage == nil ||
		!aws.ToBool(cluster.StorageConfig.BlockStorage.Enabled) {
		return errors.New("auto mode capabilities or empty built-in node pools differ")
	}
	network := cluster.KubernetesNetworkConfig
	if network == nil || network.ElasticLoadBalancing == nil ||
		!aws.ToBool(network.ElasticLoadBalancing.Enabled) {
		return errors.New("auto mode load balancing is disabled")
	}
	if !latestFeatures {
		return nil
	}
	gateway := network.ElasticLoadBalancing.GatewayApi
	if gateway == nil || gateway.Crds == nil || gateway.Crds.Managed == nil ||
		*gateway.Crds.Managed != !updated {
		return errors.New("gateway API CRD ownership differs")
	}
	ttl, syncPeriod, scoring := "1h", "15s", ekstypes.ScoringStrategyTypeLeastAllocated
	minPort, maxPort, threshold, cpuWeight := int32(30000), int32(32767), int32(12500), int32(1)
	if updated {
		ttl, syncPeriod, scoring = "2h", "30s", ekstypes.ScoringStrategyTypeMostAllocated
		minPort, maxPort, threshold, cpuWeight = 31000, 32000, 1000, 2
	}
	api := &ekstypes.KubeApiServerConfigResponse{
		EventTtl: aws.String(ttl), ServiceNodePortRange: &ekstypes.ServiceNodePortRange{
			MinPort: minPort, MaxPort: maxPort,
		},
	}
	if !reflect.DeepEqual(api, cluster.KubeApiServerConfig) {
		return fmt.Errorf("API server tuning differs: got %+v, want %+v",
			cluster.KubeApiServerConfig, api)
	}
	hpa := &ekstypes.HorizontalPodAutoscalerControllerConfigResponse{
		HorizontalPodAutoscalerSyncPeriod: aws.String(syncPeriod),
	}
	controller := &ekstypes.KubeControllerManagerConfigResponse{
		HorizontalPodAutoscalerControllerConfig: hpa,
		PodGcControllerConfig: &ekstypes.PodGcControllerConfigResponse{
			TerminatedPodGcThreshold: aws.Int32(threshold),
		},
	}
	if !reflect.DeepEqual(controller, cluster.KubeControllerManagerConfig) {
		return errors.New("controller manager tuning differs")
	}
	scheduler := &ekstypes.KubeSchedulerConfigResponse{
		NodeResourcesFit: &ekstypes.NodeResourcesFitConfig{ScoringStrategy: &ekstypes.ScoringStrategy{
			Type: scoring, Resources: []ekstypes.ResourceWeight{
				{Name: aws.String("cpu"), Weight: aws.Int32(cpuWeight)},
				{Name: aws.String("memory"), Weight: aws.Int32(1)},
			},
		}},
	}
	if !reflect.DeepEqual(scheduler, cluster.KubeSchedulerConfig) {
		return errors.New("scheduler tuning or ordered resource weights differ")
	}
	return nil
}

func verifyState(root string, cluster *ekstypes.Cluster, updated bool) error {
	stateRoot := filepath.Join(root, ".unobin", "state")
	store, err := local.NewStore(stateRoot, "eks-auto-mode", "config", encrypters.Noop{})
	if err != nil {
		return err
	}
	snapshot, err := store.Current()
	if err != nil {
		return err
	}
	latestFeatures, ok := snapshot.Outputs["latest-features"].(bool)
	if !ok {
		return errors.New("state has no latest-features output")
	}
	if err := verifyCloud(cluster, updated, latestFeatures); err != nil {
		return err
	}
	for _, address := range []string{"resource.cluster", "data-source.cluster-lookup"} {
		instance := snapshot.Find(address)
		if instance == nil {
			return fmt.Errorf("state has no %s", address)
		}
		settings := map[string]any{}
		if latestFeatures {
			settings = expectedSettings(updated)
		}
		if address == "data-source.cluster-lookup" {
			tags := maps.Clone(cluster.Tags)
			for key := range tags {
				if strings.HasPrefix(key, "aws:") {
					delete(tags, key)
				}
			}
			if len(tags) == 0 {
				tags = nil
			}
			settings["tags"] = tags
		}
		for field, want := range settings {
			gotJSON, err := json.Marshal(instance.Outputs[field])
			if err != nil {
				return err
			}
			wantJSON, err := json.Marshal(want)
			if err != nil {
				return err
			}
			if string(gotJSON) != string(wantJSON) {
				return fmt.Errorf("%s %s is %s, want %s", address, field, gotJSON, wantJSON)
			}
		}
		if instance.Outputs["arn"] != aws.ToString(cluster.Arn) {
			return fmt.Errorf("%s ARN differs from DescribeCluster", address)
		}
		network, _ := instance.Outputs["kubernetes-network-config"].(map[string]any)
		elb, _ := network["elastic-load-balancing"].(map[string]any)
		gateway, _ := elb["gateway-api"].(map[string]any)
		crds, _ := gateway["crds"].(map[string]any)
		if elb["enabled"] != true || (latestFeatures && crds["managed"] != !updated) {
			return fmt.Errorf("%s Gateway API ownership differs", address)
		}
		if address == "resource.cluster" {
			configured := instance.Inputs["kube-api-server-config"] != nil
			if configured != latestFeatures {
				return errors.New("latest-features output differs from configured API server inputs")
			}
		}
	}
	return nil
}

func expectedTags(updated bool) map[string]string {
	phase := "initial"
	if updated {
		phase = "updated"
	}
	return map[string]string{"phase": phase}
}

func expectedSettings(updated bool) map[string]any {
	ttl, syncPeriod, scoring := "1h", "15s", "LeastAllocated"
	minPort, maxPort, threshold, cpuWeight := 30000, 32767, 12500, 1
	if updated {
		ttl, syncPeriod, scoring = "2h", "30s", "MostAllocated"
		minPort, maxPort, threshold, cpuWeight = 31000, 32000, 1000, 2
	}
	return map[string]any{
		"kube-api-server-config": map[string]any{
			"event-ttl":               ttl,
			"service-node-port-range": map[string]any{"min-port": minPort, "max-port": maxPort},
		},
		"kube-controller-manager-config": map[string]any{
			"horizontal-pod-autoscaler-controller-config": map[string]any{
				"horizontal-pod-autoscaler-sync-period": syncPeriod,
			},
			"pod-gc-controller-config": map[string]any{"terminated-pod-gc-threshold": threshold},
		},
		"kube-scheduler-config": map[string]any{
			"node-resources-fit": map[string]any{
				"scoring-strategy": map[string]any{
					"type": scoring,
					"resource": []any{
						map[string]any{"name": "cpu", "weight": cpuWeight},
						map[string]any{"name": "memory", "weight": 1},
					},
				},
			},
		},
	}
}
