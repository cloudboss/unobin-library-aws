package acm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acm"
	"github.com/aws/aws-sdk-go-v2/service/acm/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/wait"
)

// ACMEDomainValidationResource pre-approves a domain for an ACME endpoint.
// Set `hosted-zone-id` for automatic CNAME creation in Route 53. Otherwise,
// publish the CNAME using `resource-record-name` and `resource-record-value`.
// These outputs are available while validation is pending.
//
// Wait for `status` to reach `VALID` before requesting a certificate. Keep the CNAME
// in place for new orders and renewals. Each endpoint needs its own CNAME.
type ACMEDomainValidationResource struct {
	ACMEEndpointARN string `ub:"acme-endpoint-arn"`
	DomainName      string `ub:"domain-name"`
	// By default, only the exact domain is approved. Set subdomains or wildcards
	// to ENABLED to extend the scope. The IAM role must also allow those names.
	DomainScope *ACMEDomainScope `ub:"domain-scope"`
	// The public Route 53 hosted zone where ACM creates the validation CNAME.
	HostedZoneID *string            `ub:"hosted-zone-id"`
	Tags         *map[string]string `ub:"tags"`
}

type ACMEDomainScope struct {
	ExactDomain string `ub:"exact-domain"`
	Subdomains  string `ub:"subdomains"`
	Wildcards   string `ub:"wildcards"`
}

type ACMEDomainValidationResourceOutput struct {
	ARN                 string            `ub:"arn"`
	ACMEEndpointARN     string            `ub:"acme-endpoint-arn"`
	DomainName          string            `ub:"domain-name"`
	Status              string            `ub:"status"`
	FailureReason       *string           `ub:"failure-reason"`
	FailureMessage      *string           `ub:"failure-message"`
	DomainScope         *ACMEDomainScope  `ub:"domain-scope"`
	HostedZoneID        *string           `ub:"hosted-zone-id"`
	ResourceRecordName  string            `ub:"resource-record-name"`
	ResourceRecordType  string            `ub:"resource-record-type"`
	ResourceRecordValue string            `ub:"resource-record-value"`
	Tags                map[string]string `ub:"tags"`
}

type acmeDomainValidationPrior = runtime.Prior[
	ACMEDomainValidationResource, *ACMEDomainValidationResourceOutput, *awsCfg,
]

func (r ACMEDomainValidationResource) Defaults() []defaults.Default {
	return []defaults.Default{
		defaults.Value(r.DomainScope.ExactDomain, "ENABLED"),
		defaults.Value(r.DomainScope.Subdomains, "DISABLED"),
		defaults.Value(r.DomainScope.Wildcards, "DISABLED"),
	}
}

func (r ACMEDomainValidationResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(
			constraint.MaxItems(r.ACMEEndpointARN, 200),
			constraint.IsMatch(r.ACMEEndpointARN,
				`^arn:aws[a-z-]*:acm:[a-z0-9-]+:[0-9]{12}:acme-endpoint/[a-zA-Z0-9-]+$`),
		).Message("acme-endpoint-arn must identify an ACME endpoint"),
		constraint.Must(
			constraint.MaxItems(r.DomainName, 253),
			constraint.IsMatch(r.DomainName,
				`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]*[a-z0-9])?$`),
		).Message("domain-name must be a lowercase DNS name without a wildcard or trailing dot"),
		constraint.When(constraint.Present(r.HostedZoneID)).
			Require(constraint.MaxItems(r.HostedZoneID, 32),
				constraint.IsMatch(r.HostedZoneID, `^Z[A-Z0-9]+$`)).
			Message("hosted-zone-id must identify a Route 53 hosted zone"),
		constraint.When(constraint.Present(r.DomainScope)).Require(
			constraint.OneOf(r.DomainScope.ExactDomain, "ENABLED", "DISABLED"),
			constraint.OneOf(r.DomainScope.Subdomains, "ENABLED", "DISABLED"),
			constraint.OneOf(r.DomainScope.Wildcards, "ENABLED", "DISABLED"),
		).Message("domain-scope fields must be ENABLED or DISABLED"),
		constraint.Must(constraint.MaxItems(r.Tags, 50)).Message("tags accepts at most 50 entries"),
	}
}

func (*ACMEDomainValidationResource) ResourceDefinition() runtime.ResourceDefinition[
	ACMEDomainValidationResource, *ACMEDomainValidationResourceOutput, *awsCfg,
] {
	type input = ACMEDomainValidationResource
	type output = *ACMEDomainValidationResourceOutput
	return runtime.ResourceDefinition[input, output, *awsCfg]{
		SchemaVersion: 1,
		Replace: runtime.Replacement[input, output, *awsCfg]{
			Fields: []runtime.AnyInputField[input]{
				runtime.InputField(func(r *input) *string { return &r.ACMEEndpointARN }),
				runtime.InputField(func(r *input) *string { return &r.DomainName }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(c *awsCfg) **string { return &c.Region }),
			},
		},
	}
}

func (r *ACMEDomainValidationResource) scope() ACMEDomainScope {
	if r.DomainScope != nil {
		return *r.DomainScope
	}
	return ACMEDomainScope{ExactDomain: "ENABLED", Subdomains: "DISABLED", Wildcards: "DISABLED"}
}

func (r *ACMEDomainValidationResource) prevalidation() types.PrevalidationOptions {
	scope := r.scope()
	return &types.PrevalidationOptionsMemberDnsPrevalidation{
		Value: types.DnsPrevalidationOptions{
			HostedZoneId: r.HostedZoneID,
			DomainScope: &types.DomainScope{
				ExactDomain: types.DomainScopeOption(scope.ExactDomain),
				Subdomains:  types.DomainScopeOption(scope.Subdomains),
				Wildcards:   types.DomainScopeOption(scope.Wildcards),
			},
		},
	}
}

func (r *ACMEDomainValidationResource) Create(
	ctx context.Context, cfg *awsCfg,
) (*ACMEDomainValidationResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	resp, err := client.CreateAcmeDomainValidation(ctx, &acm.CreateAcmeDomainValidationInput{
		AcmeEndpointArn:      &r.ACMEEndpointARN,
		DomainName:           &r.DomainName,
		PrevalidationOptions: r.prevalidation(),
		Tags:                 certificateTags(ptr.Value(r.Tags)),
	})
	if err != nil {
		return nil, fmt.Errorf("create ACME domain validation for %s: %w", r.DomainName, err)
	}
	arn := aws.ToString(resp.AcmeDomainValidationArn)
	if arn == "" {
		return nil, errors.New("ACM returned no domain validation ARN")
	}
	// DNS resources need the CNAME before ACM can complete validation.
	var out *ACMEDomainValidationResourceOutput
	err = wait.Until(ctx, "ACME DNS record for "+arn, func(ctx context.Context) (bool, error) {
		out, err = describeDomainValidation(ctx, client, arn)
		if errors.Is(err, runtime.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		switch types.AcmeDomainValidationStatus(out.Status) {
		case types.AcmeDomainValidationStatusInvalid:
			return false, fmt.Errorf("ACME validation for %s failed: %s %s", r.DomainName,
				aws.ToString(out.FailureReason), aws.ToString(out.FailureMessage))
		case types.AcmeDomainValidationStatusValid:
			if r.HostedZoneID != nil {
				return true, nil
			}
		}
		return out.ResourceRecordName != "" && out.ResourceRecordType != "" &&
			out.ResourceRecordValue != "", nil
	}, wait.WithTimeout(5*time.Minute))
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *ACMEDomainValidationResource) Read(
	ctx context.Context, cfg *awsCfg, prior acmeDomainValidationPrior,
) (*ACMEDomainValidationResourceOutput, error) {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return nil, err
	}
	return describeDomainValidation(ctx, client, prior.Outputs.ARN)
}

func (r *ACMEDomainValidationResource) Update(
	ctx context.Context, cfg *awsCfg, prior acmeDomainValidationPrior,
) (*ACMEDomainValidationResourceOutput, error) {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return nil, err
	}
	arn := prior.Outputs.ARN
	current := cmp.Or(prior.Observed, prior.Outputs)
	if r.scope() != ptr.Value(current.DomainScope) ||
		runtime.Changed(r.HostedZoneID, current.HostedZoneID) {
		_, err := client.UpdateAcmeDomainValidation(ctx, &acm.UpdateAcmeDomainValidationInput{
			AcmeDomainValidationArn: &arn, PrevalidationOptions: r.prevalidation(),
		})
		if err != nil {
			return nil, fmt.Errorf("update ACME domain validation %s: %w", arn, err)
		}
	}
	if err := syncACMETags(ctx, client, arn, current.Tags, prior.Inputs.Tags, r.Tags); err != nil {
		return nil, err
	}
	return describeDomainValidation(ctx, client, arn)
}

func (r *ACMEDomainValidationResource) Delete(
	ctx context.Context, cfg *awsCfg, prior acmeDomainValidationPrior,
) error {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return err
	}
	arn := prior.Outputs.ARN
	_, err = client.DeleteAcmeDomainValidation(ctx, &acm.DeleteAcmeDomainValidationInput{
		AcmeDomainValidationArn: &arn,
	})
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete ACME domain validation %s: %w", arn, err)
	}
	return acm.NewAcmeDomainValidationDeletedWaiter(client).Wait(ctx,
		&acm.DescribeAcmeDomainValidationInput{AcmeDomainValidationArn: &arn}, 5*time.Minute)
}

func describeDomainValidation(
	ctx context.Context, client *acm.Client, arn string,
) (*ACMEDomainValidationResourceOutput, error) {
	resp, err := client.DescribeAcmeDomainValidation(ctx, &acm.DescribeAcmeDomainValidationInput{
		AcmeDomainValidationArn: &arn,
	})
	if isNotFound(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe ACME domain validation %s: %w", arn, err)
	}
	detail := resp.AcmeDomainValidation
	if detail == nil {
		return nil, runtime.ErrNotFound
	}
	out := &ACMEDomainValidationResourceOutput{
		ARN: arn, ACMEEndpointARN: aws.ToString(detail.AcmeEndpointArn),
		DomainName: aws.ToString(detail.DomainName), Status: string(detail.Status),
	}
	if failure := detail.FailureDetails; failure != nil {
		out.FailureReason = new(string(failure.Reason))
		out.FailureMessage = failure.Message
	}
	if dns, ok := detail.PrevalidationDetails.(*types.PrevalidationDetailsMemberDnsPrevalidation); ok {
		out.HostedZoneID = dns.Value.HostedZoneId
		if scope := dns.Value.DomainScope; scope != nil {
			out.DomainScope = &ACMEDomainScope{
				ExactDomain: string(scope.ExactDomain),
				Subdomains:  string(scope.Subdomains),
				Wildcards:   string(scope.Wildcards),
			}
		}
		if rr := dns.Value.ResourceRecord; rr != nil {
			out.ResourceRecordName = aws.ToString(rr.Name)
			out.ResourceRecordType = string(rr.Type)
			out.ResourceRecordValue = aws.ToString(rr.Value)
		}
	}
	out.Tags, err = readACMETags(ctx, client, arn)
	if err != nil {
		return nil, err
	}
	return out, nil
}
