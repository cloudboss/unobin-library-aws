package applicationautoscaling_test

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/applicationautoscaling"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsas "github.com/cloudboss/unobin-library-aws/service/applicationautoscaling"
)

func TestLibraryRegistersApplicationAutoScalingResources(t *testing.T) {
	lib := awsas.Library()
	require.NotNil(t, lib)
	assert.Equal(t, "aws-applicationautoscaling", lib.Name)
	require.NotNil(t, lib.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{"scalable-target", "scaling-policy"},
		slices.Sorted(maps.Keys(lib.Resources)))
	assert.Empty(t, lib.DataSources)
	assert.Empty(t, lib.Actions)

	assert.Equal(t, reflect.TypeFor[*svc.ScalableTargetResourceOutput](),
		lib.Resources["scalable-target"].OutputType())
	assert.Equal(t, reflect.TypeFor[*svc.ScalingPolicyResourceOutput](),
		lib.Resources["scaling-policy"].OutputType())
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsas.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}

func TestReadApplicationAutoScalingServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)
	require.Equal(t, []string{"scalable-target", "scaling-policy"},
		slices.Sorted(maps.Keys(schema.Resources)))
	assert.Empty(t, schema.DataSources)
	assert.Empty(t, schema.Actions)

	target := schema.Resources["scalable-target"]
	require.NotNil(t, target)
	validTarget := map[string]any{
		"resource-id":        "service/cluster/svc",
		"service-namespace":  "ecs",
		"scalable-dimension": "ecs:service:DesiredCount",
		"min-capacity":       int64(1),
		"max-capacity":       int64(4),
	}
	assert.Empty(t, testutil.CheckConstraints(t, target, validTarget))
	for _, field := range []string{
		"resource-id", "service-namespace", "scalable-dimension", "min-capacity", "max-capacity",
	} {
		invalid := maps.Clone(validTarget)
		invalid[field] = nil
		errs := testutil.CheckConstraints(t, target, invalid)
		require.Contains(t, strings.Join(errs, "\n"), field+" must be non-null")
	}

	policy := schema.Resources["scaling-policy"]
	require.NotNil(t, policy)
	validPolicy := map[string]any{
		"name":               "scale-cpu",
		"resource-id":        "service/cluster/svc",
		"service-namespace":  "ecs",
		"scalable-dimension": "ecs:service:DesiredCount",
		"policy-type":        "TargetTrackingScaling",
	}
	assert.Empty(t, testutil.CheckConstraints(t, policy, validPolicy))

	badPolicyType := maps.Clone(validPolicy)
	badPolicyType["policy-type"] = "Invalid"
	errs := testutil.CheckConstraints(t, policy, badPolicyType)
	require.Contains(t, strings.Join(errs, "\n"), "PolicyType is invalid")

	longName := maps.Clone(validPolicy)
	longName["name"] = strings.Repeat("a", 256)
	errs = testutil.CheckConstraints(t, policy, longName)
	require.Contains(t, strings.Join(errs, "\n"), "name must be at most 255 bytes")
}
