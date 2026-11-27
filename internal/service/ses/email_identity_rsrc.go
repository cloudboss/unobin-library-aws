package ses

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type awsCfg = awscfg.Configuration

// EmailIdentityResource requests SES email verification without waiting for recipient confirmation.
// Email changes require replacement after removal of one trailing period.
type EmailIdentityResource struct {
	Email string `ub:"email"`
}

type EmailIdentityResourceOutput struct {
	Email string `ub:"email"`
	Arn   string `ub:"arn"`
}

type emailIdentityPrior = runtime.Prior[
	EmailIdentityResource, *EmailIdentityResourceOutput, *awsCfg,
]
type emailIdentityDefinition = runtime.ResourceDefinition[
	EmailIdentityResource, *EmailIdentityResourceOutput, *awsCfg,
]

type emailIdentityClient interface {
	VerifyEmailIdentity(context.Context, *ses.VerifyEmailIdentityInput,
		...func(*ses.Options)) (*ses.VerifyEmailIdentityOutput, error)
	GetIdentityVerificationAttributes(context.Context, *ses.GetIdentityVerificationAttributesInput,
		...func(*ses.Options)) (*ses.GetIdentityVerificationAttributesOutput, error)
	DeleteIdentity(context.Context, *ses.DeleteIdentityInput,
		...func(*ses.Options)) (*ses.DeleteIdentityOutput, error)
}

func (r EmailIdentityResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.Email, nil)).Message("email is required"),
	}
}

func (*EmailIdentityResource) ResourceDefinition() emailIdentityDefinition {
	email := runtime.InputField(func(r *EmailIdentityResource) *string { return &r.Email })
	return emailIdentityDefinition{
		SchemaVersion: 1,
		Equality: []runtime.InputEqualityRule[EmailIdentityResource]{
			runtime.EqualBy(email, func(a, b string) bool {
				left := EmailIdentityResource{Email: a}
				right := EmailIdentityResource{Email: b}
				return *left.prepareVerify().EmailAddress == *right.prepareVerify().EmailAddress
			}),
		},
		Replace: runtime.Replacement[
			EmailIdentityResource, *EmailIdentityResourceOutput, *awsCfg,
		]{
			Fields: []runtime.AnyInputField[EmailIdentityResource]{email},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(cfg *awsCfg) **string { return &cfg.Region }),
			},
		},
		StableID: func(_ EmailIdentityResource, out *EmailIdentityResourceOutput) (string, error) {
			if _, err := savedIdentityLocation(out); err != nil {
				return "", err
			}
			return out.Arn, nil
		},
	}
}

func (r EmailIdentityResource) prepareVerify() *ses.VerifyEmailIdentityInput {
	return &ses.VerifyEmailIdentityInput{EmailAddress: aws.String(strings.TrimSuffix(r.Email, "."))}
}

func (r *EmailIdentityResource) Create(ctx context.Context,
	cfg *awsCfg,
) (*EmailIdentityResourceOutput, error) {
	client, identity, err := newIdentityClient(ctx, cfg, *r.prepareVerify().EmailAddress)
	if err != nil {
		return nil, err
	}
	return r.create(ctx, client, identity)
}

func (r *EmailIdentityResource) Read(ctx context.Context, cfg *awsCfg,
	prior emailIdentityPrior,
) (*EmailIdentityResourceOutput, error) {
	client, err := priorIdentityClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return readIdentity(ctx, client, prior.Outputs)
}

func (*EmailIdentityResource) Update(ctx context.Context, cfg *awsCfg,
	prior emailIdentityPrior,
) (*EmailIdentityResourceOutput, error) {
	if prior.Observed != nil {
		return prior.Observed, nil
	}
	return prior.Outputs, nil
}

func (*EmailIdentityResource) Delete(ctx context.Context, cfg *awsCfg,
	prior emailIdentityPrior,
) error {
	client, err := priorIdentityClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	return deleteIdentity(ctx, client, prior.Outputs.Email)
}

func (r EmailIdentityResource) create(ctx context.Context, client emailIdentityClient,
	identity *EmailIdentityResourceOutput,
) (*EmailIdentityResourceOutput, error) {
	if _, err := client.VerifyEmailIdentity(ctx, r.prepareVerify()); err != nil {
		return nil, fmt.Errorf("verify email identity %q: %w", identity.Email, err)
	}
	out, err := readIdentity(ctx, client, identity)
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if cleanupErr := deleteIdentity(cleanupCtx, client, identity.Email); cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("clean up accepted email identity: %w", cleanupErr))
	}
	return nil, err
}

func readIdentity(ctx context.Context, client emailIdentityClient,
	identity *EmailIdentityResourceOutput,
) (*EmailIdentityResourceOutput, error) {
	result, err := client.GetIdentityVerificationAttributes(ctx,
		&ses.GetIdentityVerificationAttributesInput{Identities: []string{identity.Email}})
	if err != nil {
		return nil, fmt.Errorf("get email identity %q verification attributes: %w", identity.Email, err)
	}
	if result != nil {
		if _, exists := result.VerificationAttributes[identity.Email]; exists {
			return &EmailIdentityResourceOutput{Email: identity.Email, Arn: identity.Arn}, nil
		}
	}
	return nil, fmt.Errorf("email identity %q: %w", identity.Email, runtime.ErrNotFound)
}

func deleteIdentity(ctx context.Context, client emailIdentityClient, email string) error {
	_, err := client.DeleteIdentity(ctx, &ses.DeleteIdentityInput{Identity: aws.String(email)})
	if err != nil {
		return fmt.Errorf("delete email identity %q: %w", email, err)
	}
	return nil
}
