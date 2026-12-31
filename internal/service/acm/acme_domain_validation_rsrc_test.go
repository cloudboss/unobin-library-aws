package acm

import (
	"context"
	"testing"
	"time"

	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const domainID = `{"AcmeDomainValidationArn":"` + domainARN + `"}`

func TestACMEDomainValidation(t *testing.T) {
	const exact = `{"ExactDomain":"ENABLED","Subdomains":"DISABLED","Wildcards":"DISABLED"}`
	const broader = `{"ExactDomain":"ENABLED","Subdomains":"ENABLED","Wildcards":"DISABLED"}`
	const record = `{"Name":"_c.example.com.","Type":"CNAME","Value":"_v.acm-validations.aws."}`
	const domain = `{"AcmeDomainValidation":{"AcmeDomainValidationArn":"` + domainARN + `",
		"AcmeEndpointArn":"` + endpointARN + `","DomainName":"example.com",`
	cfg := acmeServer(t,
		acmeCall{"CreateAcmeDomainValidation", `{"AcmeEndpointArn":"` + endpointARN + `",
			"DomainName":"example.com",
			"PrevalidationOptions":{"DnsPrevalidation":{"DomainScope":` + exact + `}}}`, domainID},
		acmeCall{"DescribeAcmeDomainValidation", domainID, domain + `"Status":"VALIDATING",
			"PrevalidationDetails":{"DnsPrevalidation":{"DomainScope":` + exact + `,
				"ResourceRecord":` + record + `}}}}`},
		listTags(domainARN, "[]"),
		acmeCall{"UpdateAcmeDomainValidation", `{"AcmeDomainValidationArn":"` + domainARN + `",
			"PrevalidationOptions":{"DnsPrevalidation":{"DomainScope":` + broader + `,
			"HostedZoneId":"Z123"}}}`, "{}"},
		acmeCall{"DescribeAcmeDomainValidation", domainID, domain + `"Status":"VALID",
			"PrevalidationDetails":{"DnsPrevalidation":{"DomainScope":` + broader + `,
			"HostedZoneId":"Z123","ResourceRecord":` + record + `}}}}`},
		listTags(domainARN, "[]"),
		acmeCall{"DescribeAcmeDomainValidation", domainID, domain + `"Status":"INVALID",
			"FailureDetails":{"Reason":"TIMED_OUT","Message":"no record"}}}`},
		listTags(domainARN, "[]"),
		acmeCall{"DeleteAcmeDomainValidation", domainID, "{}"},
		acmeCall{"DescribeAcmeDomainValidation", domainID, missing},
		acmeCall{"DescribeAcmeDomainValidation", domainID, missing},
		acmeCall{"DeleteAcmeDomainValidation", domainID, missing},
	)
	r := ACMEDomainValidationResource{ACMEEndpointARN: endpointARN, DomainName: "example.com"}
	out, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, domainARN, out.ARN)
	assert.Equal(t, "VALIDATING", out.Status)
	assert.Equal(t, "_c.example.com.", out.ResourceRecordName)
	assert.Equal(t, "CNAME", out.ResourceRecordType)
	assert.Equal(t, "_v.acm-validations.aws.", out.ResourceRecordValue)
	prior := acmeDomainValidationPrior{Inputs: r, Outputs: out}
	r.DomainScope = &ACMEDomainScope{
		ExactDomain: "ENABLED", Subdomains: "ENABLED", Wildcards: "DISABLED",
	}
	r.HostedZoneID = new("Z123")
	updated, err := r.Update(t.Context(), cfg, prior)
	require.NoError(t, err)
	assert.Equal(t, "VALID", updated.Status)
	assert.Equal(t, r.DomainScope, updated.DomainScope)
	assert.Equal(t, r.HostedZoneID, updated.HostedZoneID)
	failed, err := r.Read(t.Context(), cfg, prior)
	require.NoError(t, err)
	assert.Equal(t, new("TIMED_OUT"), failed.FailureReason)
	assert.Equal(t, new("no record"), failed.FailureMessage)
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
	_, err = r.Read(t.Context(), cfg, prior)
	require.ErrorIs(t, err, runtime.ErrNotFound)
	require.NoError(t, r.Delete(t.Context(), cfg, prior))
}

func TestACMEDomainValidationAutomaticDNS(t *testing.T) {
	cfg := acmeServer(t,
		acmeCall{"CreateAcmeDomainValidation", `{"AcmeEndpointArn":"` + endpointARN + `",
			"DomainName":"example.com","PrevalidationOptions":{"DnsPrevalidation":{
			"HostedZoneId":"Z123","DomainScope":{"ExactDomain":"ENABLED",
			"Subdomains":"DISABLED","Wildcards":"DISABLED"}}}}`, domainID},
		acmeCall{"DescribeAcmeDomainValidation", domainID, `{"AcmeDomainValidation":{
			"DomainName":"example.com","Status":"VALID",
			"PrevalidationDetails":{"DnsPrevalidation":{"HostedZoneId":"Z123"}}}}`},
		listTags(domainARN, "[]"),
	)
	r := ACMEDomainValidationResource{
		ACMEEndpointARN: endpointARN, DomainName: "example.com", HostedZoneID: new("Z123"),
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	out, err := r.Create(ctx, cfg)
	require.NoError(t, err)
	assert.Equal(t, "VALID", out.Status)
	assert.Equal(t, r.HostedZoneID, out.HostedZoneID)
}
