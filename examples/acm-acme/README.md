# ACME certificate issuance with AWS Certificate Manager

This example sets up an ACME directory, a DNS validation, and an external
account binding (EAB). It creates an IAM role with an inline policy that
allows ACME certificate requests for one exact DNS name. The ACME client
registers the account, generates the private key, and requests the certificate.

## Configure the stack

Edit [dev.ub](dev.ub) before applying.

- Set `aws-config.region` and, if needed, `aws-config.profile`.
- Replace `app.example.com` with a lowercase DNS name you control.
- Choose an unused IAM `role-name` in your account.
- For automatic DNS setup, add `hosted-zone-id` under `factory.inputs` with
  the ID of the public Route 53 zone. Otherwise, publish the CNAME yourself.

The caller needs permission to manage the role and its inline policy, pass
the role to ACM, manage the ACME resources, and list their tags. See
[IAM for ACME certificate automation](https://docs.aws.amazon.com/acm/latest/userguide/security-iam-acme.html).

## Create the resources

Run these commands from this directory. The stack uses local state and
unencrypted plans. Keep the plans and state private.

```sh
unobin compile -o ./build --build
./build/acm-acme pin -c dev.ub
./build/acm-acme plan -c dev.ub -o plan.json
./build/acm-acme apply --allow-unencrypted-plan plan.json
./build/acm-acme output -c dev.ub
```

## Validate the domain

The first apply can finish with `validation-status` set to `VALIDATING`.
For manual DNS, create a CNAME with `cname-name` as its name and `cname-value`
as its target. Keep the record in place while you use the endpoint.

Check the current status in ACM or run the following command with the AWS CLI
and `jq`. Use the same AWS profile and Region as the stack.

```sh
arn=$(./build/acm-acme output -c dev.ub --format json validation-arn | jq -r .value)
aws acm describe-acme-domain-validation \
    --acme-domain-validation-arn "${arn}" \
    --query 'AcmeDomainValidation.[Status,FailureDetails]'
```

Wait for `VALID` before requesting a certificate. To permit subdomains or
wildcards, change both the validation scope and the IAM policy in
[factory.ub](factory.ub).

## Register the client

Use `endpoint-url` as the ACME directory URL. Supply a contact email and the
key ID and MAC key for `binding-arn`. Retrieve them with
[`GetAcmeExternalAccountBindingCredentials`](https://docs.aws.amazon.com/acm/latest/userguide/acm-acme-eab.html)
and give them only to the intended client. The binding expires after seven
days. Expiration does not deactivate accounts that already registered.

Changing `certificate-tags` replaces the endpoint and changes its directory
URL. Use `tags` to update the endpoint's own tags in place.

The example leaves credential retrieval to the client operator. If another
library in the factory accepts nonpersistent credentials, add this block
inside `factory` to read them without saving them in plans or state.

```ub
data-sources: {
  registration: acm.acme-external-account-binding-credentials {
    @persist:                          false
    acme-external-account-binding-arn: resource.binding.arn
  }
}
```

Use `data-source.registration.key-id` and `data-source.registration.mac-key`
only in configuration fields that accept nonpersistent values. The MAC key
is sensitive.

## Clean up

Retire any ACME client using the endpoint before destroying the stack.

```sh
./build/acm-acme plan -c dev.ub --destroy -o destroy-plan.json
./build/acm-acme apply --allow-unencrypted-plan destroy-plan.json
```

Remove any CNAME you published manually. The stack does not manage
certificates issued to the client.
