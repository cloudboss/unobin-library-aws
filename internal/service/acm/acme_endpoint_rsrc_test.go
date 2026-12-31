package acm

import (
	"testing"

	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const endpointID = `{"AcmeEndpointArn":"` + endpointARN + `"}`

func TestACMEEndpoint(t *testing.T) {
	const tags = `[{"Key":"team","Value":"ops"}]`
	const ca = `{"PublicCertificateAuthority":{"AllowedKeyAlgorithms":["RSA_2048"]}}`
	const active = `{"AcmeEndpoint":{"AcmeEndpointArn":"` + endpointARN + `",
		"EndpointUrl":"https://acme.example.com/directory","Status":"ACTIVE",
		"AuthorizationBehavior":"PRE_APPROVED","Contact":"REQUIRED",
		"CertificateAuthority":` + ca + `,"CertificateTags":` + tags + `}}`
	cfg := acmeServer(t,
		acmeCall{"CreateAcmeEndpoint", `{"AuthorizationBehavior":"PRE_APPROVED",
			"CertificateAuthority":` + ca + `,"Contact":"REQUIRED","CertificateTags":` + tags + `,
			"Tags":[{"Key":"old","Value":"v"}]}`, endpointID},
		acmeCall{"DescribeAcmeEndpoint", endpointID, active},
		listTags(endpointARN, `[{"Key":"old","Value":"v"},{"Key":"aws:managed","Value":"1"}]`),
		acmeCall{"UpdateAcmeEndpoint", `{"AcmeEndpointArn":"` + endpointARN + `",
			"Contact":"NOT_REQUIRED","CertificateAuthority":{"PublicCertificateAuthority":{}}}`, "{}"},
		acmeCall{"UntagResource", `{"ResourceArn":"` + endpointARN + `","TagKeys":["old"]}`, "{}"},
		acmeCall{"TagResource", `{"ResourceArn":"` + endpointARN + `","Tags":` + tags + `}`, "{}"},
		acmeCall{"DescribeAcmeEndpoint", endpointID, `{"AcmeEndpoint":{
			"AcmeEndpointArn":"` + endpointARN + `","EndpointUrl":"https://acme.example.com/directory",
			"Status":"ACTIVE","AuthorizationBehavior":"PRE_APPROVED","Contact":"NOT_REQUIRED",
			"CertificateAuthority":{"PublicCertificateAuthority":{}}}}`},
		listTags(endpointARN, tags),
		acmeCall{"DeleteAcmeEndpoint", endpointID, "{}"},
		acmeCall{"DescribeAcmeEndpoint", endpointID, missing},
		acmeCall{"DescribeAcmeEndpoint", endpointID, missing},
		acmeCall{"DeleteAcmeEndpoint", endpointID, missing},
	)
	r := ACMEEndpointResource{
		AuthorizationBehavior: "PRE_APPROVED", Contact: "REQUIRED",
		AllowedKeyAlgorithms: &[]string{"RSA_2048"},
		Tags:                 &map[string]string{"old": "v"},
		CertificateTags:      &map[string]string{"team": "ops"},
	}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, endpointARN, out.ARN)
	assert.Equal(t, "https://acme.example.com/directory", out.EndpointURL)
	assert.Equal(t, "ACTIVE", out.Status)
	assert.Equal(t, *r.AllowedKeyAlgorithms, out.AllowedKeyAlgorithms)
	assert.Equal(t, *r.Tags, out.Tags)
	assert.Equal(t, *r.CertificateTags, out.CertificateTags)

	prior := acmeEndpointPrior{Inputs: r, Outputs: out, Observed: out, Configuration: cfg}
	r.Contact = "NOT_REQUIRED"
	r.AllowedKeyAlgorithms = nil
	r.Tags = r.CertificateTags
	updated, err := r.Update(t.Context(), nil, prior)
	require.NoError(t, err)
	assert.Equal(t, "NOT_REQUIRED", updated.Contact)
	assert.Empty(t, updated.AllowedKeyAlgorithms)
	assert.Equal(t, *r.Tags, updated.Tags)
	require.NoError(t, r.Delete(t.Context(), nil, prior))
	_, err = r.Read(t.Context(), nil, prior)
	require.ErrorIs(t, err, runtime.ErrNotFound)
	require.NoError(t, r.Delete(t.Context(), nil, prior))
}

func TestACMEEndpointFailure(t *testing.T) {
	cfg := acmeServer(t,
		acmeCall{"CreateAcmeEndpoint", `{"AuthorizationBehavior":"PRE_APPROVED",
			"CertificateAuthority":{"PublicCertificateAuthority":{}},"Contact":"NOT_REQUIRED"}`,
			endpointID},
		acmeCall{"DescribeAcmeEndpoint", endpointID,
			`{"AcmeEndpoint":{"Status":"FAILED","FailureReason":"creation failed"}}`},
	)
	r := ACMEEndpointResource{AuthorizationBehavior: "PRE_APPROVED", Contact: "NOT_REQUIRED"}
	_, err := r.Create(t.Context(), cfg)
	require.ErrorContains(t, err, "creation failed")
}

func TestACMEEndpointObservedChanges(t *testing.T) {
	cfg := acmeServer(t,
		acmeCall{"UpdateAcmeEndpoint",
			`{"AcmeEndpointArn":"` + endpointARN + `","Contact":"REQUIRED"}`, "{}"},
		acmeCall{"DescribeAcmeEndpoint", endpointID, `{"AcmeEndpoint":{"Status":"ACTIVE",
			"Contact":"REQUIRED","AuthorizationBehavior":"PRE_APPROVED"}}`},
		listTags(endpointARN, `[{"Key":"external","Value":"v"}]`),
	)
	r := ACMEEndpointResource{AuthorizationBehavior: "PRE_APPROVED", Contact: "REQUIRED"}
	previous := &ACMEEndpointResourceOutput{
		ARN: endpointARN, Contact: r.Contact, AuthorizationBehavior: r.AuthorizationBehavior,
	}
	observed := *previous
	observed.Contact = "NOT_REQUIRED"
	observed.Tags = map[string]string{"external": "v"}
	out, err := r.Update(t.Context(), cfg, acmeEndpointPrior{
		Inputs: r, Outputs: previous, Observed: &observed,
	})
	require.NoError(t, err)
	assert.Equal(t, r.Contact, out.Contact)
	assert.Equal(t, observed.Tags, out.Tags)
}
