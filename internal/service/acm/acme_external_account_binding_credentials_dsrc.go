package acm

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acm"
	"github.com/cloudboss/unobin/pkg/constraint"
)

// ACMEExternalAccountBindingCredentialsDataSource reads ACME registration credentials.
// Use @persist: false to keep the credentials out of saved plans and state.
type ACMEExternalAccountBindingCredentialsDataSource struct {
	ACMEExternalAccountBindingARN string `ub:"acme-external-account-binding-arn"`
}

type ACMEExternalAccountBindingCredentialsDataSourceOutput struct {
	KeyID  string `ub:"key-id"`
	MACKey string `ub:"mac-key,sensitive"`
}

func (r ACMEExternalAccountBindingCredentialsDataSource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(
			constraint.MaxItems(r.ACMEExternalAccountBindingARN, 200),
			constraint.IsMatch(r.ACMEExternalAccountBindingARN,
				`^arn:aws[a-z-]*:acm:[a-z0-9-]+:[0-9]{12}:acme-endpoint/[a-zA-Z0-9-]+`+
					`/acme-external-account-binding/[a-zA-Z0-9-]+$`),
		).Message("acme-external-account-binding-arn must identify an ACME external account binding"),
	}
}

func (r *ACMEExternalAccountBindingCredentialsDataSource) Read(
	ctx context.Context, cfg *awsCfg,
) (*ACMEExternalAccountBindingCredentialsDataSourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	in := &acm.GetAcmeExternalAccountBindingCredentialsInput{
		AcmeExternalAccountBindingArn: &r.ACMEExternalAccountBindingARN,
	}
	out, err := client.GetAcmeExternalAccountBindingCredentials(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("get ACME external account binding credentials: %w", err)
	}
	if aws.ToString(out.KeyId) == "" || aws.ToString(out.MacKey) == "" {
		return nil, errors.New("ACM returned incomplete external account binding credentials")
	}
	return &ACMEExternalAccountBindingCredentialsDataSourceOutput{
		KeyID: *out.KeyId, MACKey: *out.MacKey,
	}, nil
}
