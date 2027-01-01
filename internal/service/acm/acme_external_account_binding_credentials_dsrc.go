package acm

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acm"
	"github.com/cloudboss/unobin/pkg/constraint"
)

// ACMEExternalAccountBindingCredentialsDataSource reads the key ID and MAC key
// for an ACME external account binding (EAB). Unobin masks the sensitive MAC key
// in command output. Set `@persist: false` to keep both values out of saved plans
// and state. Omit the data source if the factory only provisions the binding.
//
// This example uses an existing [IAM role] and allows new accounts to register
// for seven days. Replace the role ARN and domain name with your own.
//
//	factory: {
//	  imports: {
//	    acm: 'github.com/cloudboss/unobin-library-aws//service/acm'
//	  }
//	  library-configs: { acm: {} }
//
//	  resources: {
//	    directory: acm.acme-endpoint {
//	      contact: 'REQUIRED'
//	    }
//	    domain: acm.acme-domain-validation {
//	      acme-endpoint-arn: resource.directory.arn
//	      domain-name:       'app.example.com'
//	    }
//	    binding: acm.acme-external-account-binding {
//	      acme-endpoint-arn: resource.directory.arn
//	      role-arn:          'arn:aws:iam::111122223333:role/enroll'
//	      expiration:        { type: 'DAYS', value: 7 }
//	    }
//	  }
//	  data-sources: {
//	    registration: acm.acme-external-account-binding-credentials {
//	      @persist:                          false
//	      acme-external-account-binding-arn: resource.binding.arn
//	    }
//	  }
//	}
//
// Register the ACME client with `resource.directory.endpoint-url`, a contact email,
// `data-source.registration.key-id` and `data-source.registration.mac-key`. Pass
// the credentials only to configuration fields that accept nonpersistent values.
//
// Publish the CNAME from `resource.domain.resource-record-name` and
// `resource.domain.resource-record-value`. Wait for `resource.domain.status` to
// reach `VALID` before requesting a certificate.
//
// [IAM role]: https://docs.aws.amazon.com/acm/latest/userguide/acm-acme-eab.html
type ACMEExternalAccountBindingCredentialsDataSource struct {
	// Use the arn output of acme-external-account-binding.
	ACMEExternalAccountBindingARN string `ub:"acme-external-account-binding-arn"`
}

type ACMEExternalAccountBindingCredentialsDataSourceOutput struct {
	// The identifier the ACME client sends during account registration.
	KeyID string `ub:"key-id"`
	// The base64url-encoded secret the client uses to sign the registration binding.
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
