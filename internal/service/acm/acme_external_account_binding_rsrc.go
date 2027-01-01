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
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/retry"
)

// ACMEExternalAccountBindingResource creates an external account binding (EAB)
// for an ACME endpoint. ACM assumes the specified IAM role when a registered
// account requests a certificate.
//
// Use the `acme-external-account-binding-credentials` data source with `@persist: false`
// to read the key ID and MAC key as shown in the
// [registration example](../data-sources/acme-external-account-binding-credentials.md).
//
// Expiration, revocation and deletion of the binding prevent new registrations.
// Existing accounts can still request and renew certificates with their ACME
// account keys while the domain validation and IAM permissions allow issuance.
type ACMEExternalAccountBindingResource struct {
	ACMEEndpointARN string `ub:"acme-endpoint-arn"`
	// The role must trust acm-acme.amazonaws.com and allow acm:RequestCertificate
	// for the domains the client can request.
	RoleARN string `ub:"role-arn"`
	// How long clients can use the binding to register accounts. If omitted,
	// the binding remains valid until you revoke or delete it.
	Expiration *ACMEExpiration    `ub:"expiration"`
	Tags       *map[string]string `ub:"tags"`
}

type ACMEExpiration struct {
	Type  string `ub:"type"`
	Value int64  `ub:"value"`
}

type ACMEExternalAccountBindingResourceOutput struct {
	ARN             string            `ub:"arn"`
	ACMEEndpointARN string            `ub:"acme-endpoint-arn"`
	RoleARN         string            `ub:"role-arn"`
	CreatedAt       *string           `ub:"created-at"`
	ExpiresAt       *string           `ub:"expires-at"`
	LastUsedAt      *string           `ub:"last-used-at"`
	RevokedAt       *string           `ub:"revoked-at"`
	Tags            map[string]string `ub:"tags"`
}

type acmeExternalAccountBindingPrior = runtime.Prior[
	ACMEExternalAccountBindingResource, *ACMEExternalAccountBindingResourceOutput, *awsCfg,
]

func (r ACMEExternalAccountBindingResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(
			constraint.MaxItems(r.ACMEEndpointARN, 200),
			constraint.IsMatch(r.ACMEEndpointARN,
				`^arn:aws[a-z-]*:acm:[a-z0-9-]+:[0-9]{12}:acme-endpoint/[a-zA-Z0-9-]+$`),
		).Message("acme-endpoint-arn must identify an ACME endpoint"),
		constraint.Must(
			constraint.MaxItems(r.RoleARN, 2048),
			constraint.IsMatch(r.RoleARN, `^arn:aws[a-z-]*:iam::[0-9]{12}:role/.+$`),
		).Message("role-arn must identify an IAM role"),
		constraint.When(constraint.Present(r.Expiration)).
			Require(constraint.OneOf(r.Expiration.Type, "MINUTES", "HOURS", "DAYS")).
			Message("expiration type must be MINUTES, HOURS or DAYS"),
		constraint.When(constraint.Present(r.Expiration)).
			Require(constraint.AtLeast(r.Expiration.Value, 1)).
			Message("expiration value must be positive"),
		constraint.Must(constraint.MaxItems(r.Tags, 50)).Message("tags accepts at most 50 entries"),
	}
}

func (*ACMEExternalAccountBindingResource) ResourceDefinition() runtime.ResourceDefinition[
	ACMEExternalAccountBindingResource, *ACMEExternalAccountBindingResourceOutput, *awsCfg,
] {
	type input = ACMEExternalAccountBindingResource
	type output = *ACMEExternalAccountBindingResourceOutput
	return runtime.ResourceDefinition[input, output, *awsCfg]{
		SchemaVersion: 1,
		Replace: runtime.Replacement[input, output, *awsCfg]{
			Fields: []runtime.AnyInputField[input]{
				runtime.InputField(func(r *input) *string { return &r.ACMEEndpointARN }),
				runtime.InputField(func(r *input) *string { return &r.RoleARN }),
				runtime.InputField(func(r *input) **ACMEExpiration { return &r.Expiration }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(c *awsCfg) **string { return &c.Region }),
			},
		},
	}
}

func (r *ACMEExternalAccountBindingResource) Create(
	ctx context.Context, cfg *awsCfg,
) (*ACMEExternalAccountBindingResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	in := &acm.CreateAcmeExternalAccountBindingInput{
		AcmeEndpointArn: &r.ACMEEndpointARN,
		RoleArn:         &r.RoleARN,
		Tags:            certificateTags(ptr.Value(r.Tags)),
	}
	if r.Expiration != nil {
		in.Expiration = &types.Expiration{
			Type: types.TimeType(r.Expiration.Type), Value: &r.Expiration.Value,
		}
	}
	// ACM can deny iam:PassRole until a new issuer role has propagated.
	var resp *acm.CreateAcmeExternalAccountBindingOutput
	err = retry.OnError(ctx, isAccessDenied, func(ctx context.Context) error {
		var err error
		resp, err = client.CreateAcmeExternalAccountBinding(ctx, in)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("create ACME external account binding: %w", err)
	}
	binding := resp.ExternalAccountBinding
	if binding == nil || aws.ToString(binding.AcmeExternalAccountBindingArn) == "" {
		return nil, errors.New("ACM returned no external account binding ARN")
	}
	return bindingOutput(binding, acmeTags(in.Tags)), nil
}

func isAccessDenied(err error) bool {
	var denied *types.AccessDeniedException
	return errors.As(err, &denied)
}

func (r *ACMEExternalAccountBindingResource) Read(
	ctx context.Context, cfg *awsCfg, prior acmeExternalAccountBindingPrior,
) (*ACMEExternalAccountBindingResourceOutput, error) {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return nil, err
	}
	return describeBinding(ctx, client, prior.Outputs.ARN)
}

func describeBinding(
	ctx context.Context, client *acm.Client, arn string,
) (*ACMEExternalAccountBindingResourceOutput, error) {
	resp, err := client.DescribeAcmeExternalAccountBinding(ctx,
		&acm.DescribeAcmeExternalAccountBindingInput{AcmeExternalAccountBindingArn: &arn})
	if isNotFound(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe ACME external account binding %s: %w", arn, err)
	}
	if resp.ExternalAccountBinding == nil {
		return nil, runtime.ErrNotFound
	}
	tags, err := readACMETags(ctx, client, arn)
	if err != nil {
		return nil, err
	}
	return bindingOutput(resp.ExternalAccountBinding, tags), nil
}

func (r *ACMEExternalAccountBindingResource) Update(
	ctx context.Context, cfg *awsCfg, prior acmeExternalAccountBindingPrior,
) (*ACMEExternalAccountBindingResourceOutput, error) {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return nil, err
	}
	current := cmp.Or(prior.Observed, prior.Outputs)
	arn := prior.Outputs.ARN
	if err := syncACMETags(ctx, client, arn, current.Tags, prior.Inputs.Tags, r.Tags); err != nil {
		return nil, err
	}
	return describeBinding(ctx, client, arn)
}

func (r *ACMEExternalAccountBindingResource) Delete(
	ctx context.Context, cfg *awsCfg, prior acmeExternalAccountBindingPrior,
) error {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return err
	}
	arn := prior.Outputs.ARN
	_, err = client.DeleteAcmeExternalAccountBinding(ctx,
		&acm.DeleteAcmeExternalAccountBindingInput{AcmeExternalAccountBindingArn: &arn})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("delete ACME external account binding %s: %w", arn, err)
	}
	return nil
}

func bindingOutput(
	binding *types.AcmeExternalAccountBinding, tags map[string]string,
) *ACMEExternalAccountBindingResourceOutput {
	return &ACMEExternalAccountBindingResourceOutput{
		ARN:             aws.ToString(binding.AcmeExternalAccountBindingArn),
		ACMEEndpointARN: aws.ToString(binding.AcmeEndpointArn),
		RoleARN:         aws.ToString(binding.RoleArn),
		CreatedAt:       bindingTime(binding.CreatedAt),
		ExpiresAt:       bindingTime(binding.ExpiresAt),
		LastUsedAt:      bindingTime(binding.LastUsedAt),
		RevokedAt:       bindingTime(binding.RevokedAt),
		Tags:            tags,
	}
}

func bindingTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	return new(t.UTC().Format(time.RFC3339))
}
