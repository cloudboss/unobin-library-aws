package eks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterGatewayCreateHTTP(t *testing.T) {
	for _, choice := range []*bool{nil, aws.Bool(true), aws.Bool(false)} {
		t.Run(gatewayChoiceName(choice), func(t *testing.T) {
			r := fullClusterResource()
			if choice != nil {
				r.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(*choice)
			}
			var got map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, "/clusters", req.URL.Path)
				require.NoError(t, json.NewDecoder(req.Body).Decode(&got))
				delete(got, "clientRequestToken")
				_, _ = w.Write([]byte(`{"cluster":{"name":"example"}}`))
			}))
			defer server.Close()
			client := clusterHTTPClient(server.URL)
			_, err := client.CreateCluster(context.Background(), r.createInput())
			require.NoError(t, err)
			want := map[string]any{
				"bootstrapSelfManagedAddons": false,
				"computeConfig": map[string]any{
					"enabled": true, "nodePools": []any{"general-purpose"},
					"nodeRoleArn": "arn:aws:iam::123456789012:role/node",
				},
				"kubernetesNetworkConfig": map[string]any{
					"elasticLoadBalancing": map[string]any{"enabled": true},
					"ipFamily":             "ipv4", "serviceIpv4Cidr": "10.100.0.0/16",
				},
				"name": "example", "roleArn": r.RoleArn,
				"resourcesVpcConfig": map[string]any{
					"subnetIds":             []any{"subnet-a", "subnet-b"},
					"endpointPrivateAccess": false, "endpointPublicAccess": true,
				},
				"storageConfig": map[string]any{"blockStorage": map[string]any{"enabled": true}},
				"tags":          map[string]any{"team": "platform"},
				"accessConfig": map[string]any{
					"authenticationMode": "API", "bootstrapClusterCreatorAdminPermissions": false,
				},
				"logging": map[string]any{"clusterLogging": []any{
					map[string]any{"enabled": true, "types": []any{"api", "audit"}},
					map[string]any{"enabled": false, "types": []any{
						"authenticator", "controllerManager", "scheduler",
					}},
				}},
			}
			if choice != nil {
				network := want["kubernetesNetworkConfig"].(map[string]any)
				network["elasticLoadBalancing"].(map[string]any)["gatewayApi"] = map[string]any{
					"crds": map[string]any{"managed": *choice},
				}
			}
			assert.Equal(t, want, got)
		})
	}
}

func TestClusterGatewayOwnershipUpdate(t *testing.T) {
	for _, managed := range []bool{true, false} {
		r := fullClusterResource()
		r.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(managed)
		previous := cloneClusterResource(t, *r)
		previous.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(!managed)
		client := finalReadClient()
		_, err := r.updateWithClient(context.Background(), client,
			runtime.Prior[ClusterResource, *ClusterResourceOutput, *awsCfg]{
				Inputs: previous, Outputs: &ClusterResourceOutput{Name: "example"},
			}, newFakeClusterClock())
		require.NoError(t, err)
		assert.Equal(t, []string{"auto", "wait:auto", "describe"}, client.calls)
		require.NotEmpty(t, client.configInputs)
		compute, network, storage := r.autoModeInput()
		assert.Equal(t, []*eks.UpdateClusterConfigInput{{
			Name: aws.String("example"), ComputeConfig: compute,
			KubernetesNetworkConfig: network, StorageConfig: storage,
		}}, client.configInputs)
		require.NotNil(t, network.ElasticLoadBalancing.GatewayApi)
		assert.Equal(t, aws.Bool(managed), network.ElasticLoadBalancing.GatewayApi.Crds.Managed)
		require.NoError(t, conditionalClusterReplacement(previous, *r))
	}
}

func TestClusterGatewayUpdateHTTP(t *testing.T) {
	for _, managed := range []*bool{nil, aws.Bool(true), aws.Bool(false)} {
		t.Run(gatewayChoiceName(managed), func(t *testing.T) {
			r := fullClusterResource()
			if managed != nil {
				r.KubernetesNetworkConfig.ElasticLoadBalancing.GatewayAPI = gatewayConfig(*managed)
			}
			var payload map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, "/clusters/example/update-config", req.URL.Path)
				require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
				delete(payload, "clientRequestToken")
				_, _ = w.Write([]byte(`{"update":{"id":"gateway"}}`))
			}))
			defer server.Close()
			compute, network, storage := r.autoModeInput()
			_, err := clusterHTTPClient(server.URL).UpdateClusterConfig(context.Background(),
				&eks.UpdateClusterConfigInput{
					Name: aws.String("example"), ComputeConfig: compute,
					KubernetesNetworkConfig: network, StorageConfig: storage,
				})
			require.NoError(t, err)
			elb := map[string]any{"enabled": true}
			if managed != nil {
				elb["gatewayApi"] = map[string]any{"crds": map[string]any{"managed": *managed}}
			}
			assert.Equal(t, map[string]any{
				"computeConfig": map[string]any{
					"enabled": true, "nodePools": []any{"general-purpose"},
					"nodeRoleArn": "arn:aws:iam::123456789012:role/node",
				},
				"kubernetesNetworkConfig": map[string]any{
					"elasticLoadBalancing": elb,
					"ipFamily":             "ipv4", "serviceIpv4Cidr": "10.100.0.0/16",
				},
				"storageConfig": map[string]any{"blockStorage": map[string]any{"enabled": true}},
			}, payload)
		})
	}
}

func clusterHTTPClient(endpoint string) *eks.Client {
	return eks.NewFromConfig(aws.Config{
		Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	}, func(options *eks.Options) {
		options.BaseEndpoint = aws.String(endpoint)
	})
}

func gatewayConfig(managed bool) *ClusterGatewayAPI {
	return &ClusterGatewayAPI{CRDs: ClusterGatewayCRDs{Managed: managed}}
}

func gatewayChoiceName(choice *bool) string {
	if choice == nil {
		return "omitted"
	}
	if *choice {
		return "AWS ownership"
	}
	return "user ownership"
}
