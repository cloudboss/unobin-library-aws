package acm

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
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

// ACMEEndpointResource creates an ACME directory for public certificate issuance.
// Give the client the complete `endpoint-url`. Use `acme-domain-validation` to
// approve DNS names and `acme-external-account-binding` to register the client.
type ACMEEndpointResource struct {
	AuthorizationBehavior string `ub:"authorization-behavior"`
	// With REQUIRED, clients must provide a contact email during account registration.
	Contact string `ub:"contact"`
	// Restricts the public key algorithms the endpoint accepts in certificate requests.
	AllowedKeyAlgorithms *[]string `ub:"allowed-key-algorithms"`
	// Tags for issued certificates. Changing these replaces the endpoint and its directory URL.
	CertificateTags *map[string]string `ub:"certificate-tags"`
	// Tags for the endpoint itself. You can update these in place.
	Tags *map[string]string `ub:"tags"`
}

type ACMEEndpointResourceOutput struct {
	ARN                   string            `ub:"arn"`
	EndpointURL           string            `ub:"endpoint-url"`
	Status                string            `ub:"status"`
	FailureReason         *string           `ub:"failure-reason"`
	AuthorizationBehavior string            `ub:"authorization-behavior"`
	Contact               string            `ub:"contact"`
	AllowedKeyAlgorithms  []string          `ub:"allowed-key-algorithms"`
	CertificateTags       map[string]string `ub:"certificate-tags"`
	Tags                  map[string]string `ub:"tags"`
}

type acmeEndpointPrior = runtime.Prior[
	ACMEEndpointResource, *ACMEEndpointResourceOutput, *awsCfg,
]

func (r ACMEEndpointResource) Defaults() []defaults.Default {
	return []defaults.Default{
		defaults.Value(r.AuthorizationBehavior, "PRE_APPROVED"),
		defaults.Value(r.Contact, "NOT_REQUIRED"),
	}
}

func (r ACMEEndpointResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Equals(r.AuthorizationBehavior, "PRE_APPROVED")).
			Message("authorization-behavior must be PRE_APPROVED"),
		constraint.Must(constraint.OneOf(r.Contact, "REQUIRED", "NOT_REQUIRED")).
			Message("contact must be REQUIRED or NOT_REQUIRED"),
		constraint.ForEach(r.AllowedKeyAlgorithms, func(algorithm string) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.OneOf(algorithm,
					"RSA_2048", "EC_prime256v1", "EC_secp384r1")).
					Message("allowed-key-algorithms contains an unsupported public key algorithm"),
			}
		}),
		constraint.Must(constraint.MaxItems(r.CertificateTags, 50)).
			Message("certificate-tags accepts at most 50 entries"),
		constraint.Must(constraint.MaxItems(r.Tags, 50)).Message("tags accepts at most 50 entries"),
	}
}

func (*ACMEEndpointResource) ResourceDefinition() runtime.ResourceDefinition[
	ACMEEndpointResource, *ACMEEndpointResourceOutput, *awsCfg,
] {
	type input = ACMEEndpointResource
	type output = *ACMEEndpointResourceOutput
	return runtime.ResourceDefinition[input, output, *awsCfg]{
		SchemaVersion: 1,
		Equality: []runtime.InputEqualityRule[input]{
			runtime.EqualBy(
				runtime.InputField(func(r *input) **map[string]string { return &r.CertificateTags }),
				func(a, b *map[string]string) bool { return maps.Equal(ptr.Value(a), ptr.Value(b)) },
			),
		},
		Replace: runtime.Replacement[input, output, *awsCfg]{
			Fields: []runtime.AnyInputField[input]{
				runtime.InputField(func(r *input) **map[string]string { return &r.CertificateTags }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(c *awsCfg) **string { return &c.Region }),
			},
		},
	}
}

func (r *ACMEEndpointResource) authority() types.CertificateAuthority {
	ca := &types.CertificateAuthorityMemberPublicCertificateAuthority{}
	for _, algorithm := range ptr.Value(r.AllowedKeyAlgorithms) {
		ca.Value.AllowedKeyAlgorithms = append(ca.Value.AllowedKeyAlgorithms,
			types.PublicKeyAlgorithm(algorithm))
	}
	return ca
}

func (r *ACMEEndpointResource) Create(
	ctx context.Context, cfg *awsCfg,
) (*ACMEEndpointResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	resp, err := client.CreateAcmeEndpoint(ctx, &acm.CreateAcmeEndpointInput{
		AuthorizationBehavior: types.AcmeAuthorizationBehavior(r.AuthorizationBehavior),
		CertificateAuthority:  r.authority(),
		Contact:               types.AcmeContact(r.Contact),
		CertificateTags:       certificateTags(ptr.Value(r.CertificateTags)),
		Tags:                  certificateTags(ptr.Value(r.Tags)),
	})
	if err != nil {
		return nil, fmt.Errorf("create ACME endpoint: %w", err)
	}
	arn := aws.ToString(resp.AcmeEndpointArn)
	if arn == "" {
		return nil, errors.New("ACM returned no endpoint ARN")
	}
	var out *ACMEEndpointResourceOutput
	err = wait.Until(ctx, "ACME endpoint "+arn, func(ctx context.Context) (bool, error) {
		out, err = describeEndpoint(ctx, client, arn)
		if errors.Is(err, runtime.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		switch types.AcmeEndpointStatus(out.Status) {
		case types.AcmeEndpointStatusFailed:
			return false, fmt.Errorf("ACME endpoint %s failed: %s", arn, aws.ToString(out.FailureReason))
		case types.AcmeEndpointStatusActive:
			return out.EndpointURL != "", nil
		default:
			return false, nil
		}
	}, wait.WithTimeout(5*time.Minute))
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *ACMEEndpointResource) Read(
	ctx context.Context, cfg *awsCfg, prior acmeEndpointPrior,
) (*ACMEEndpointResourceOutput, error) {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return nil, err
	}
	return describeEndpoint(ctx, client, prior.Outputs.ARN)
}

func (r *ACMEEndpointResource) Update(
	ctx context.Context, cfg *awsCfg, prior acmeEndpointPrior,
) (*ACMEEndpointResourceOutput, error) {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return nil, err
	}
	arn := prior.Outputs.ARN
	current := cmp.Or(prior.Observed, prior.Outputs)
	in := &acm.UpdateAcmeEndpointInput{AcmeEndpointArn: &arn}
	if r.AuthorizationBehavior != current.AuthorizationBehavior {
		in.AuthorizationBehavior = types.AcmeAuthorizationBehavior(r.AuthorizationBehavior)
	}
	if r.Contact != current.Contact {
		in.Contact = types.AcmeContact(r.Contact)
	}
	if !slices.Equal(sortedAlgorithms(r.AllowedKeyAlgorithms), current.AllowedKeyAlgorithms) {
		in.CertificateAuthority = r.authority()
	}
	if in.AuthorizationBehavior != "" || in.Contact != "" || in.CertificateAuthority != nil {
		if _, err := client.UpdateAcmeEndpoint(ctx, in); err != nil {
			return nil, fmt.Errorf("update ACME endpoint %s: %w", arn, err)
		}
	}
	if err := syncACMETags(ctx, client, arn, current.Tags, prior.Inputs.Tags, r.Tags); err != nil {
		return nil, err
	}
	return describeEndpoint(ctx, client, arn)
}

func sortedAlgorithms(algorithms *[]string) []string {
	out := slices.Clone(ptr.Value(algorithms))
	slices.Sort(out)
	return out
}

func (r *ACMEEndpointResource) Delete(
	ctx context.Context, cfg *awsCfg, prior acmeEndpointPrior,
) error {
	client, err := newClient(ctx, cmp.Or(prior.Configuration, cfg))
	if err != nil {
		return err
	}
	arn := prior.Outputs.ARN
	_, err = client.DeleteAcmeEndpoint(ctx, &acm.DeleteAcmeEndpointInput{AcmeEndpointArn: &arn})
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete ACME endpoint %s: %w", arn, err)
	}
	return acm.NewAcmeEndpointDeletedWaiter(client).Wait(ctx,
		&acm.DescribeAcmeEndpointInput{AcmeEndpointArn: &arn}, 5*time.Minute)
}

func describeEndpoint(
	ctx context.Context, client *acm.Client, arn string,
) (*ACMEEndpointResourceOutput, error) {
	resp, err := client.DescribeAcmeEndpoint(ctx, &acm.DescribeAcmeEndpointInput{
		AcmeEndpointArn: &arn,
	})
	if isNotFound(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe ACME endpoint %s: %w", arn, err)
	}
	detail := resp.AcmeEndpoint
	if detail == nil {
		return nil, runtime.ErrNotFound
	}
	out := &ACMEEndpointResourceOutput{
		ARN: arn, EndpointURL: aws.ToString(detail.EndpointUrl),
		Status: string(detail.Status), FailureReason: detail.FailureReason,
		AuthorizationBehavior: string(detail.AuthorizationBehavior),
		Contact:               string(detail.Contact),
		CertificateTags:       acmeTags(detail.CertificateTags),
		AllowedKeyAlgorithms:  []string{},
	}
	ca, ok := detail.CertificateAuthority.(*types.CertificateAuthorityMemberPublicCertificateAuthority)
	if ok {
		for _, algorithm := range ca.Value.AllowedKeyAlgorithms {
			out.AllowedKeyAlgorithms = append(out.AllowedKeyAlgorithms, string(algorithm))
		}
		slices.Sort(out.AllowedKeyAlgorithms)
	}
	if detail.Status == types.AcmeEndpointStatusActive {
		out.Tags, err = readACMETags(ctx, client, arn)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
