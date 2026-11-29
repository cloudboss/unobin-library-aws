package codebuild_test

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

	svc "github.com/cloudboss/unobin-library-aws/internal/service/codebuild"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awscodebuild "github.com/cloudboss/unobin-library-aws/service/codebuild"
)

func TestLibraryRegistersCodeBuildKinds(t *testing.T) {
	lib := awscodebuild.Library()
	require.NotNil(t, lib)
	assert.Equal(t, "aws-codebuild", lib.Name)
	require.NotNil(t, lib.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{"project", "webhook"}, slices.Sorted(maps.Keys(lib.Resources)))
	assert.Empty(t, lib.DataSources)
	require.Equal(t, []string{"start-build"}, slices.Sorted(maps.Keys(lib.Actions)))

	assert.Equal(t, reflect.TypeFor[*svc.ProjectResourceOutput](),
		lib.Resources["project"].OutputType())
	assert.Equal(t, reflect.TypeFor[*svc.WebhookResourceOutput](),
		lib.Resources["webhook"].OutputType())
	assert.Equal(t, reflect.TypeFor[*svc.StartBuildActionOutput](),
		lib.Actions["start-build"].OutputType())
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awscodebuild.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}

func TestReadCodeBuildServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)
	require.Equal(t, []string{"project", "webhook"}, slices.Sorted(maps.Keys(schema.Resources)))
	assert.Empty(t, schema.DataSources)
	require.Equal(t, []string{"start-build"}, slices.Sorted(maps.Keys(schema.Actions)))

	project := schema.Resources["project"]
	require.NotNil(t, project)
	assert.NotEmpty(t, project.Defaults)

	webhook := schema.Resources["webhook"]
	require.NotNil(t, webhook)
	assert.Equal(t, []string{"secret"}, webhook.SensitiveOutputs)
	assert.Empty(t, testutil.CheckConstraints(t, webhook, map[string]any{
		"project-name": "example",
		"build-type":   "BUILD",
	}))
	errs := testutil.CheckConstraints(t, webhook, map[string]any{"project-name": nil})
	require.Contains(t, strings.Join(errs, "\n"), "project-name is required")
	errs = testutil.CheckConstraints(t, webhook, map[string]any{
		"project-name": "example",
		"build-type":   "INVALID",
	})
	require.Contains(t, strings.Join(errs, "\n"), "build-type must be a supported webhook build type")
	errs = testutil.CheckConstraints(t, webhook, map[string]any{
		"project-name":  "example",
		"branch-filter": "^main$",
		"filter-groups": []any{},
	})
	require.Contains(t, strings.Join(errs, "\n"), "at-most-one-of [branch-filter, filter-groups]")

	startBuild := schema.Actions["start-build"]
	require.NotNil(t, startBuild)
	assert.Empty(t, testutil.CheckConstraints(t, startBuild, map[string]any{
		"project-name": "example",
	}))
	errs = testutil.CheckConstraints(t, startBuild, map[string]any{"project-name": nil})
	require.Contains(t, strings.Join(errs, "\n"), "project-name is required")
	errs = testutil.CheckConstraints(t, startBuild, map[string]any{
		"project-name": "example",
		"environment-variables-override": []any{
			map[string]any{"name": nil, "value": "x"},
		},
	})
	require.Contains(t, strings.Join(errs, "\n"), "environment variable name is required")
}
