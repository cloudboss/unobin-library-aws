package cognitoidp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	idp "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type IdentityProviderResource struct {
	UserPoolID       string             `ub:"user-pool-id"`
	ProviderName     string             `ub:"provider-name"`
	ProviderType     string             `ub:"provider-type"`
	ProviderDetails  map[string]string  `ub:"provider-details,sensitive"`
	AttributeMapping *map[string]string `ub:"attribute-mapping"`
	IDPIdentifiers   *[]string          `ub:"idp-identifiers"`

	clientFor func(context.Context, *awsCfg) (identityProviderAPI, error) `ub:"-"`
}

type IdentityProviderResourceOutput struct {
	UserPoolID       string            `ub:"user-pool-id"`
	ProviderName     string            `ub:"provider-name"`
	ProviderType     string            `ub:"provider-type"`
	ProviderDetails  map[string]string `ub:"provider-details,sensitive"`
	AttributeMapping map[string]string `ub:"attribute-mapping"`
	IDPIdentifiers   []string          `ub:"idp-identifiers"`
	Region           string            `ub:"region"`
}

type identityProviderPrior = runtime.Prior[
	IdentityProviderResource, *IdentityProviderResourceOutput, *awsCfg,
]

type identityProviderAPI interface {
	CreateIdentityProvider(
		context.Context, *idp.CreateIdentityProviderInput, ...func(*idp.Options),
	) (*idp.CreateIdentityProviderOutput, error)
	DescribeIdentityProvider(
		context.Context, *idp.DescribeIdentityProviderInput, ...func(*idp.Options),
	) (*idp.DescribeIdentityProviderOutput, error)
	UpdateIdentityProvider(
		context.Context, *idp.UpdateIdentityProviderInput, ...func(*idp.Options),
	) (*idp.UpdateIdentityProviderOutput, error)
	DeleteIdentityProvider(
		context.Context, *idp.DeleteIdentityProviderInput, ...func(*idp.Options),
	) (*idp.DeleteIdentityProviderOutput, error)
	Options() idp.Options
}

func (r IdentityProviderResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(
			constraint.MinItems(r.ProviderName, 1), constraint.MaxItems(r.ProviderName, 32),
		).Message("provider-name must contain 1 to 32 characters"),
		constraint.Must(constraint.IsMatch(r.ProviderName, `[\p{L}\p{M}\p{S}\p{N}\p{P}\s]+`)).
			Message("provider-name contains no matching character"),
		constraint.Must(constraint.OneOf(
			r.ProviderType, "SAML", "Facebook", "Google", "LoginWithAmazon", "SignInWithApple", "OIDC",
		)).Message("provider-type is invalid"),
		constraint.Must(constraint.MaxItems(r.IDPIdentifiers, 50)).
			Message("idp-identifiers holds at most 50 entries"),
		constraint.ForEach(r.IDPIdentifiers, func(id string) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.MinItems(id, 1), constraint.MaxItems(id, 40)).
					Message("idp-identifiers entries must contain 1 to 40 characters"),
				constraint.Must(constraint.IsMatch(id, `^[\w\s+=.@-]+$`)).
					Message("idp-identifiers contains invalid characters"),
			}
		}),
	}
}

func (*IdentityProviderResource) ResourceDefinition() runtime.ResourceDefinition[
	IdentityProviderResource, *IdentityProviderResourceOutput, *awsCfg,
] {
	type input = IdentityProviderResource
	type output = *IdentityProviderResourceOutput
	return runtime.ResourceDefinition[input, output, *awsCfg]{
		SchemaVersion: 1,
		Replace: runtime.Replacement[input, output, *awsCfg]{
			Fields: []runtime.AnyInputField[input]{
				runtime.InputField(func(r *input) *string { return &r.UserPoolID }),
				runtime.InputField(func(r *input) *string { return &r.ProviderName }),
				runtime.InputField(func(r *input) *string { return &r.ProviderType }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(c *awsCfg) **string { return &c.Region }),
			},
		},
	}
}

func (r *IdentityProviderResource) Create(
	ctx context.Context, cfg *awsCfg,
) (*IdentityProviderResourceOutput, error) {
	client, err := r.client(ctx, cfg)
	if err != nil {
		return nil, err
	}
	input := &idp.CreateIdentityProviderInput{
		UserPoolId: new(r.UserPoolID), ProviderName: new(r.ProviderName),
		ProviderType:     types.IdentityProviderTypeType(r.ProviderType),
		ProviderDetails:  nonEmptyStringMap(&r.ProviderDetails),
		AttributeMapping: nonEmptyStringMap(r.AttributeMapping),
	}
	if r.IDPIdentifiers != nil && len(*r.IDPIdentifiers) > 0 {
		input.IdpIdentifiers = slices.Clone(*r.IDPIdentifiers)
	}
	if _, err := client.CreateIdentityProvider(ctx, input); err != nil {
		return nil, fmt.Errorf("create identity provider %s/%s: %w", r.UserPoolID, r.ProviderName, err)
	}
	return describeIdentityProvider(ctx, client, r.UserPoolID, r.ProviderName, true)
}

func (r *IdentityProviderResource) Read(
	ctx context.Context, cfg *awsCfg, prior identityProviderPrior,
) (*IdentityProviderResourceOutput, error) {
	client, err := r.priorClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	out := prior.Outputs
	return describeIdentityProvider(ctx, client, out.UserPoolID, out.ProviderName, false)
}

func (r *IdentityProviderResource) Update(
	ctx context.Context, cfg *awsCfg, prior identityProviderPrior,
) (*IdentityProviderResourceOutput, error) {
	client, err := r.priorClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	current := prior.Observed
	if current == nil {
		current = prior.Outputs
	}
	input := r.patch(prior, current)
	if input == nil {
		return current, nil
	}
	out := prior.Outputs
	if _, err := client.UpdateIdentityProvider(ctx, input); err != nil {
		return nil, fmt.Errorf("update identity provider %s/%s: %w",
			out.UserPoolID, out.ProviderName, err)
	}
	return describeIdentityProvider(ctx, client, out.UserPoolID, out.ProviderName, false)
}

func (r *IdentityProviderResource) Delete(
	ctx context.Context, cfg *awsCfg, prior identityProviderPrior,
) error {
	client, err := r.priorClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	out := prior.Outputs
	_, err = client.DeleteIdentityProvider(ctx, &idp.DeleteIdentityProviderInput{
		UserPoolId: new(out.UserPoolID), ProviderName: new(out.ProviderName),
	})
	if err != nil && !isUserPoolNotFound(err) {
		return fmt.Errorf("delete identity provider %s/%s: %w", out.UserPoolID, out.ProviderName, err)
	}
	return nil
}

func (r *IdentityProviderResource) client(
	ctx context.Context, cfg *awsCfg,
) (identityProviderAPI, error) {
	if r.clientFor != nil {
		return r.clientFor(ctx, cfg)
	}
	return newClient(ctx, cfg)
}

func (r *IdentityProviderResource) priorClient(
	ctx context.Context, cfg *awsCfg, prior identityProviderPrior,
) (identityProviderAPI, error) {
	out := prior.Outputs
	if out == nil || out.UserPoolID == "" || out.ProviderName == "" {
		return nil, errors.New("missing prior identity provider pool or name")
	}
	if prior.Configuration != nil {
		cfg = prior.Configuration
	}
	var regional awsCfg
	if cfg != nil {
		regional = *cfg
	}
	if out.Region != "" {
		regional.Region = new(out.Region)
	}
	return r.client(ctx, &regional)
}

func describeIdentityProvider(
	ctx context.Context, client identityProviderAPI, pool, name string, created bool,
) (*IdentityProviderResourceOutput, error) {
	result, err := client.DescribeIdentityProvider(ctx, &idp.DescribeIdentityProviderInput{
		UserPoolId: new(pool), ProviderName: new(name),
	})
	if err == nil && (result == nil || result.IdentityProvider == nil) {
		if !created {
			return nil, runtime.ErrNotFound
		}
		err = errors.New("empty response")
	}
	if err != nil {
		if !created && isUserPoolNotFound(err) {
			return nil, runtime.ErrNotFound
		}
		return nil, fmt.Errorf("describe identity provider %s/%s: %w", pool, name, err)
	}
	p := result.IdentityProvider
	out := &IdentityProviderResourceOutput{
		UserPoolID: aws.ToString(p.UserPoolId), ProviderName: aws.ToString(p.ProviderName),
		ProviderType: string(p.ProviderType), Region: client.Options().Region,
		AttributeMapping: make(map[string]string, len(p.AttributeMapping)),
		ProviderDetails:  make(map[string]string, len(p.ProviderDetails)),
		IDPIdentifiers:   append([]string{}, p.IdpIdentifiers...),
	}
	maps.Copy(out.AttributeMapping, p.AttributeMapping)
	maps.Copy(out.ProviderDetails, p.ProviderDetails)
	return out, nil
}

func (r *IdentityProviderResource) patch(
	prior identityProviderPrior, current *IdentityProviderResourceOutput,
) *idp.UpdateIdentityProviderInput {
	input := &idp.UpdateIdentityProviderInput{
		UserPoolId: new(prior.Outputs.UserPoolID), ProviderName: new(prior.Outputs.ProviderName),
	}
	if r.AttributeMapping != nil && !maps.Equal(*r.AttributeMapping, current.AttributeMapping) {
		input.AttributeMapping = maps.Clone(*r.AttributeMapping)
	}
	var ids []string
	if r.IDPIdentifiers != nil {
		ids = *r.IDPIdentifiers
	}
	if !slices.Equal(ids, current.IDPIdentifiers) {
		input.IdpIdentifiers = append([]string{}, ids...)
	}
	// Cognito can add details on read. A change to another field must leave those alone.
	if !maps.Equal(r.ProviderDetails, current.ProviderDetails) &&
		(!maps.Equal(r.ProviderDetails, prior.Inputs.ProviderDetails) ||
			!maps.Equal(current.ProviderDetails, prior.Outputs.ProviderDetails)) {
		input.ProviderDetails = maps.Clone(r.ProviderDetails)
		delete(input.ProviderDetails, "ActiveEncryptionCertificate")
	}
	if input.AttributeMapping == nil && input.IdpIdentifiers == nil && input.ProviderDetails == nil {
		return nil
	}
	return input
}
