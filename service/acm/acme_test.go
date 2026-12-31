package acm

import (
	"maps"
	"strings"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestACMERegistration(t *testing.T) {
	lib := Library()
	schema := testutil.ReadLibrarySchema(t)
	for name, want := range map[string][]string{
		"acme-endpoint":                 {"certificate-tags", "region"},
		"acme-domain-validation":        {"acme-endpoint-arn", "domain-name", "region"},
		"acme-external-account-binding": {"acme-endpoint-arn", "expiration", "region", "role-arn"},
	} {
		entry := schema.Resources[name]
		require.NotNil(t, entry)
		assert.Equal(t, typecheck.TString(), entry.Outputs["arn"])
		pending := map[string][]string{}
		for key := range entry.Inputs {
			pending[key] = []string{"pending"}
		}
		assert.Equal(t, want, lib.Resources[name].PendingReplacementReasons(pending, true))
	}
	endpoint := schema.Resources["acme-endpoint"]
	assert.Equal(t, typecheck.TString(), endpoint.Outputs["endpoint-url"])
	assert.ElementsMatch(t, []lang.DefaultSpec{
		{Field: "input.authorization-behavior", Value: "'PRE_APPROVED'"},
		{Field: "input.contact", Value: "'NOT_REQUIRED'"},
	}, endpoint.Defaults)
	domain := schema.Resources["acme-domain-validation"]
	for _, key := range []string{"resource-record-name", "resource-record-type",
		"resource-record-value", "status"} {
		assert.Equal(t, typecheck.TString(), domain.Outputs[key])
	}
	creds := schema.DataSources["acme-external-account-binding-credentials"]
	require.NotNil(t, creds)
	assert.Equal(t, []string{"mac-key"}, creds.SensitiveOutputs)
	assert.Equal(t, map[string]typecheck.Type{
		"key-id": typecheck.TString(), "mac-key": typecheck.TString(),
	}, creds.Outputs)
}

func TestACMEConstraints(t *testing.T) {
	const endpoint = "arn:aws:acm:us-east-1:111122223333:acme-endpoint/abc-123"
	const role = "arn:aws:iam::111122223333:role/team/enroll"
	const binding = endpoint + "/acme-external-account-binding/xyz"
	schema := testutil.ReadLibrarySchema(t)
	check := func(kind string, base map[string]any, invalid map[string]any) {
		t.Helper()
		entry := schema.Resources[kind]
		if entry == nil {
			entry = schema.DataSources[kind]
		}
		require.NotNil(t, entry)
		require.Empty(t, testutil.CheckConstraints(t, entry, base), kind)
		for key, value := range invalid {
			inputs := maps.Clone(base)
			inputs[key] = value
			assert.NotEmpty(t, testutil.CheckConstraints(t, entry, inputs), "%s %s", kind, key)
		}
	}
	check("acme-endpoint", map[string]any{
		"authorization-behavior": "PRE_APPROVED", "contact": "REQUIRED",
		"allowed-key-algorithms": []any{"RSA_2048", "EC_secp384r1"},
	}, map[string]any{
		"authorization-behavior": "AUTO", "contact": "OPTIONAL",
		"allowed-key-algorithms": []any{"RSA_4096"},
	})
	check("acme-domain-validation", map[string]any{
		"acme-endpoint-arn": endpoint, "domain-name": "apps.example.com", "hosted-zone-id": "Z123",
		"domain-scope": map[string]any{
			"exact-domain": "DISABLED", "subdomains": "ENABLED", "wildcards": "DISABLED",
		},
	}, map[string]any{
		"acme-endpoint-arn": binding, "domain-name": "*.example.com", "hosted-zone-id": "bad",
		"domain-scope": map[string]any{
			"exact-domain": "ENABLED", "subdomains": "ENABLED", "wildcards": "bad",
		},
	})
	check("acme-domain-validation", map[string]any{
		"acme-endpoint-arn": endpoint, "domain-name": "example.com",
	}, map[string]any{"domain-name": strings.Repeat("x", 254)})
	check("acme-external-account-binding", map[string]any{
		"acme-endpoint-arn": endpoint, "role-arn": role,
		"expiration": map[string]any{"type": "DAYS", "value": int64(1)},
	}, map[string]any{
		"acme-endpoint-arn": role, "role-arn": endpoint,
		"expiration": map[string]any{"type": "SECONDS", "value": int64(1)},
	})
	check("acme-external-account-binding", map[string]any{
		"acme-endpoint-arn": endpoint, "role-arn": role,
	}, map[string]any{"expiration": map[string]any{"type": "HOURS", "value": int64(0)}})
	check("acme-external-account-binding-credentials",
		map[string]any{"acme-external-account-binding-arn": binding},
		map[string]any{"acme-external-account-binding-arn": endpoint})
}
