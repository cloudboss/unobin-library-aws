package eks_test

import (
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestClusterConfigurationSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)
	cluster := schema.Resources["cluster"]
	for _, field := range []string{
		"kube-api-server-config", "kube-controller-manager-config", "kube-scheduler-config",
	} {
		typ := cluster.Inputs[field]
		require.Equal(t, typecheck.TOptional(typecheck.TObject(typ.Elem.Fields)), typ)
		assert.Equal(t, typ, cluster.Outputs[field])
		assert.Equal(t, typ, schema.DataSources["cluster"].Outputs[field])
	}
	gateway := schemaField(t, cluster.Inputs["kubernetes-network-config"],
		"elastic-load-balancing", "gateway-api")
	assert.Equal(t, typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{{
		Name: "crds", Type: typecheck.TObject([]typecheck.ObjectField{{
			Name: "managed", Type: typecheck.TBoolean(),
		}}),
	}})), gateway)
	assert.Equal(t, typecheck.TBoolean(), schemaField(t, gateway, "crds", "managed"))
	assert.Equal(t, typecheck.TOptional(typecheck.TBoolean()), schemaField(t,
		cluster.Outputs["kubernetes-network-config"],
		"elastic-load-balancing", "gateway-api", "crds", "managed"))
	assert.Equal(t, cluster.Outputs["kubernetes-network-config"],
		schema.DataSources["cluster"].Outputs["kubernetes-network-config"])
	assert.Empty(t, cluster.SensitiveInputs)
	assert.Empty(t, cluster.SensitiveOutputs)
	assert.ElementsMatch(t, []lang.DefaultSpec{
		{Field: "input.bootstrap-self-managed-addons", Value: "true"},
		{Field: "input.vpc-config.endpoint-private-access", Value: "false"},
		{Field: "input.vpc-config.endpoint-public-access", Value: "true"},
	}, cluster.Defaults)
	for _, field := range []struct {
		path []string
		typ  typecheck.Type
	}{
		{[]string{"kube-api-server-config", "event-ttl"}, typecheck.TString()},
		{[]string{"kube-api-server-config", "service-node-port-range", "min-port"},
			typecheck.TInteger()},
		{[]string{"kube-api-server-config", "service-node-port-range", "max-port"},
			typecheck.TInteger()},
		{[]string{"kube-controller-manager-config", "horizontal-pod-autoscaler-controller-config",
			"horizontal-pod-autoscaler-sync-period"}, typecheck.TString()},
		{[]string{"kube-controller-manager-config", "pod-gc-controller-config",
			"terminated-pod-gc-threshold"}, typecheck.TInteger()},
		{[]string{"kube-scheduler-config", "node-resources-fit", "scoring-strategy", "type"},
			typecheck.TString()},
	} {
		assert.Equal(t, typecheck.TOptional(field.typ),
			schemaField(t, cluster.Inputs[field.path[0]], field.path[1:]...))
	}
	resources := schemaField(t, cluster.Inputs["kube-scheduler-config"],
		"node-resources-fit", "scoring-strategy", "resource")
	require.NotNil(t, resources.Elem)
	assert.Equal(t, typecheck.TOptional(typecheck.TString()),
		schemaField(t, *resources.Elem.Elem, "name"))
	assert.Equal(t, typecheck.TOptional(typecheck.TInteger()),
		schemaField(t, *resources.Elem.Elem, "weight"))
}

func TestClusterConfigurationConstraints(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t).Resources["cluster"]
	for _, tc := range []struct {
		name    string
		gateway any
		enabled bool
		invalid bool
	}{
		{"omitted", nil, true, false},
		{"AWS ownership", map[string]any{"crds": map[string]any{"managed": true}}, true, false},
		{"user ownership", map[string]any{"crds": map[string]any{"managed": false}}, true, false},
		{"missing CRDs", map[string]any{}, true, true},
		{"null CRDs", map[string]any{"crds": nil}, true, true},
		{"missing ownership", map[string]any{"crds": map[string]any{}}, true, true},
		{"null ownership", map[string]any{"crds": map[string]any{"managed": nil}}, true, true},
		{"disabled load balancing", map[string]any{
			"crds": map[string]any{"managed": false},
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := map[string]any{
				"bootstrap-self-managed-addons": false,
				"compute-config":                map[string]any{"enabled": tc.enabled},
				"storage-config": map[string]any{
					"block-storage": map[string]any{"enabled": tc.enabled},
				},
				"kubernetes-network-config": map[string]any{
					"elastic-load-balancing": map[string]any{
						"enabled": tc.enabled, "gateway-api": tc.gateway,
					},
				},
			}
			errs := testutil.CheckConstraints(t, schema, inputs)
			if tc.invalid {
				assert.Contains(t, strings.Join(errs, "\n"),
					"Gateway API requires explicit CRD ownership and enabled Auto Mode load balancing")
			} else {
				assert.Empty(t, errs)
			}
		})
	}
	for _, scoring := range []any{nil, "LeastAllocated", "MostAllocated", "", "Balanced"} {
		errs := testutil.CheckConstraints(t, schema, map[string]any{
			"kube-scheduler-config": map[string]any{
				"node-resources-fit": map[string]any{
					"scoring-strategy": map[string]any{"type": scoring},
				},
			},
		})
		if scoring == "" || scoring == "Balanced" {
			assert.NotEmpty(t, errs)
		} else {
			assert.Empty(t, errs)
		}
	}
}

func schemaField(t *testing.T, typ typecheck.Type, names ...string) typecheck.Type {
	t.Helper()
	for _, name := range names {
		if typ.Elem != nil {
			typ = *typ.Elem
		}
		found := false
		for _, field := range typ.Fields {
			if field.Name == name {
				typ = field.Type
				if field.Optional {
					typ = typecheck.TOptional(typ)
				}
				found = true
				break
			}
		}
		require.True(t, found, "missing field %s", name)
	}
	return typ
}
