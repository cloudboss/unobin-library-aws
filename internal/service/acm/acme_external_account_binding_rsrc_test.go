package acm

import (
	"testing"

	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const bindingID = `{"AcmeExternalAccountBindingArn":"` + bindingARN + `"}`

func TestACMEExternalAccountBinding(t *testing.T) {
	const binding = `{"ExternalAccountBinding":{"AcmeExternalAccountBindingArn":"` + bindingARN + `",
		"AcmeEndpointArn":"` + endpointARN + `","RoleArn":"` + roleARN + `",
		"CreatedAt":1704067200,"ExpiresAt":1704153600}}`
	cfg := acmeServer(t,
		acmeCall{"CreateAcmeExternalAccountBinding", `{"AcmeEndpointArn":"` + endpointARN + `",
			"RoleArn":"` + roleARN + `","Expiration":{"Type":"HOURS","Value":24},
			"Tags":[{"Key":"team","Value":"ops"}]}`, binding},
		acmeCall{"DescribeAcmeExternalAccountBinding", bindingID, binding},
		listTags(bindingARN, `[{"Key":"team","Value":"ops"}]`),
		acmeCall{"UntagResource", `{"ResourceArn":"` + bindingARN + `","TagKeys":["team"]}`, "{}"},
		acmeCall{"DescribeAcmeExternalAccountBinding", bindingID, binding},
		listTags(bindingARN, "[]"),
		acmeCall{"DeleteAcmeExternalAccountBinding", bindingID, "{}"},
		acmeCall{"DescribeAcmeExternalAccountBinding", bindingID, missing},
		acmeCall{"DeleteAcmeExternalAccountBinding", bindingID, missing},
		acmeCall{"DescribeAcmeExternalAccountBinding", bindingID, denied},
	)
	r := ACMEExternalAccountBindingResource{
		ACMEEndpointARN: endpointARN, RoleARN: roleARN,
		Expiration: &ACMEExpiration{Type: "HOURS", Value: 24},
		Tags:       &map[string]string{"team": "ops"},
	}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, bindingARN, out.ARN)
	assert.Equal(t, roleARN, out.RoleARN)
	assert.Equal(t, new("2024-01-01T00:00:00Z"), out.CreatedAt)
	assert.Equal(t, new("2024-01-02T00:00:00Z"), out.ExpiresAt)
	assert.Nil(t, out.LastUsedAt)
	assert.Nil(t, out.RevokedAt)
	prior := acmeExternalAccountBindingPrior{Inputs: r, Outputs: out}
	observed, err := r.Read(t.Context(), cfg, prior)
	require.NoError(t, err)
	assert.Equal(t, out, observed)
	prior.Observed = observed
	r.Tags = nil
	updated, err := r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	assert.Empty(t, updated.Tags)
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	_, err = r.Read(t.Context(), cfg, prior)
	require.ErrorIs(t, err, runtime.ErrNotFound)
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	_, err = r.Read(t.Context(), cfg, prior)
	require.ErrorContains(t, err, "AccessDeniedException")
}

func TestACMEExternalAccountBindingCreateRetriesAccessDenied(t *testing.T) {
	const op = "CreateAcmeExternalAccountBinding"
	const input = `{"AcmeEndpointArn":"` + endpointARN + `","RoleArn":"` + roleARN + `"}`
	cfg := acmeServer(t,
		acmeCall{op, input, denied},
		acmeCall{op, input, `{"ExternalAccountBinding":` + bindingID + `}`},
	)
	r := ACMEExternalAccountBindingResource{ACMEEndpointARN: endpointARN, RoleARN: roleARN}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, bindingARN, out.ARN)
}

func TestACMEExternalAccountBindingCreateDoesNotRetryNotFound(t *testing.T) {
	cfg := acmeServer(t, acmeCall{"CreateAcmeExternalAccountBinding",
		`{"AcmeEndpointArn":"` + endpointARN + `","RoleArn":"` + roleARN + `"}`, missing})
	r := ACMEExternalAccountBindingResource{ACMEEndpointARN: endpointARN, RoleARN: roleARN}
	_, err := r.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "ResourceNotFoundException")
}

func TestACMEExternalAccountBindingMissingARN(t *testing.T) {
	cfg := acmeServer(t, acmeCall{"CreateAcmeExternalAccountBinding",
		`{"AcmeEndpointArn":"` + endpointARN + `","RoleArn":"` + roleARN + `"}`, "{}"})
	r := ACMEExternalAccountBindingResource{ACMEEndpointARN: endpointARN, RoleARN: roleARN}
	_, err := r.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "ARN")
}
