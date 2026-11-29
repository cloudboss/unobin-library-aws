package ses_test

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

	svc "github.com/cloudboss/unobin-library-aws/internal/service/ses"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awsses "github.com/cloudboss/unobin-library-aws/service/ses"
)

func TestLibraryRegistersSESKinds(t *testing.T) {
	lib := awsses.Library()
	require.NotNil(t, lib)
	assert.Equal(t, "aws-ses", lib.Name)
	require.NotNil(t, lib.Configuration)
	assert.Equal(t, reflect.TypeFor[*awscfg.Configuration](), lib.Configuration.ValueType())

	require.Equal(t, []string{"email-identity"}, slices.Sorted(maps.Keys(lib.Resources)))
	assert.Empty(t, lib.DataSources)
	require.Equal(t, []string{"send-email"}, slices.Sorted(maps.Keys(lib.Actions)))

	assert.Equal(t, reflect.TypeFor[*svc.EmailIdentityResourceOutput](),
		lib.Resources["email-identity"].OutputType())
	assert.Equal(t, reflect.TypeFor[*svc.SendEmailActionOutput](),
		lib.Actions["send-email"].OutputType())
}

func TestLibraryConfigurationView(t *testing.T) {
	view, err := cfg.View(awsses.Library().Configuration)
	require.NoError(t, err)
	assert.Equal(t, "github.com/cloudboss/unobin/pkg/awscfg.Configuration", view.Identity)
	assert.NotEmpty(t, view.SchemaDigest)
}

func TestReadSESServiceSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)
	require.Equal(t, []string{"email-identity"}, slices.Sorted(maps.Keys(schema.Resources)))
	assert.Empty(t, schema.DataSources)
	require.Equal(t, []string{"send-email"}, slices.Sorted(maps.Keys(schema.Actions)))

	identity := schema.Resources["email-identity"]
	require.NotNil(t, identity)
	assert.Empty(t, testutil.CheckConstraints(t, identity, map[string]any{
		"email": "user@example.test",
	}))
	errs := testutil.CheckConstraints(t, identity, map[string]any{"email": nil})
	require.Contains(t, strings.Join(errs, "\n"), "email is required")

	sendEmail := schema.Actions["send-email"]
	require.NotNil(t, sendEmail)
	assert.Empty(t, testutil.CheckConstraints(t, sendEmail, map[string]any{
		"source":    "sender@example.test",
		"subject":   "hello",
		"text-body": "",
	}))
	assert.Empty(t, testutil.CheckConstraints(t, sendEmail, map[string]any{
		"source":    "sender@example.test",
		"subject":   "hello",
		"html-body": "<p>hi</p>",
	}))
	errs = testutil.CheckConstraints(t, sendEmail, map[string]any{
		"source":  "sender@example.test",
		"subject": "hello",
	})
	require.Contains(t, strings.Join(errs, "\n"), "at-least-one-of [text-body, html-body]")
	for _, field := range []string{"source", "subject"} {
		inputs := map[string]any{"source": "a", "subject": "b", "text-body": ""}
		inputs[field] = nil
		errs = testutil.CheckConstraints(t, sendEmail, inputs)
		require.Contains(t, strings.Join(errs, "\n"), field+" is required")
	}
}
