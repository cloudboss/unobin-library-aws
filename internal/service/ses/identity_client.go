package ses

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/cloudboss/unobin/pkg/awscfg"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
)

func newIdentityClient(ctx context.Context, cfg *awsCfg, email string,
) (*ses.Client, *EmailIdentityResourceOutput, error) {
	loaded, err := awscfg.Load(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	account, err := identityAccount(ctx, cfg, loaded)
	if err != nil {
		return nil, nil, err
	}
	if loaded.Region == "" {
		return nil, nil, errors.New("email identity requires an AWS region")
	}
	identity := arn.ARN{Partition: partition.Of(loaded.Region), Service: "ses",
		Region: loaded.Region, AccountID: account, Resource: "identity/" + email}
	return ses.NewFromConfig(loaded), &EmailIdentityResourceOutput{
		Email: email, Arn: identity.String(),
	}, nil
}

func identityAccount(ctx context.Context, cfg *awsCfg, loaded aws.Config) (string, error) {
	if loaded.Credentials != nil {
		credentials, err := loaded.Credentials.Retrieve(ctx)
		if err == nil && credentials.AccountID != "" {
			return credentials.AccountID, nil
		}
	}
	client := sts.NewFromConfig(loaded, func(options *sts.Options) {
		if cfg != nil && cfg.STSEndpoint() != "" {
			options.BaseEndpoint = aws.String(cfg.STSEndpoint())
		}
	})
	result, err := client.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", fmt.Errorf("get email identity caller account: %w", err)
	}
	if result == nil || aws.ToString(result.Account) == "" {
		return "", errors.New("get email identity caller account returned no account")
	}
	return *result.Account, nil
}

func savedIdentityLocation(out *EmailIdentityResourceOutput) (arn.ARN, error) {
	if out == nil {
		return arn.ARN{}, errors.New("email identity requires saved outputs")
	}
	parsed, err := arn.Parse(out.Arn)
	if err != nil || parsed.Service != "ses" || parsed.Partition == "" ||
		parsed.Region == "" || parsed.AccountID == "" || parsed.Resource != "identity/"+out.Email {
		return arn.ARN{}, fmt.Errorf("invalid saved email identity ARN %q", out.Arn)
	}
	return parsed, nil
}

func priorIdentityClient(ctx context.Context, cfg *awsCfg, prior emailIdentityPrior,
) (*ses.Client, error) {
	location, err := savedIdentityLocation(prior.Outputs)
	if err != nil {
		return nil, err
	}
	if prior.Configuration != nil {
		cfg = prior.Configuration
	}
	regional := awsCfg{}
	if cfg != nil {
		regional = *cfg
	}
	regional.Region = aws.String(location.Region)
	loaded, err := awscfg.Load(ctx, &regional)
	if err != nil {
		return nil, err
	}
	return ses.NewFromConfig(loaded), nil
}
