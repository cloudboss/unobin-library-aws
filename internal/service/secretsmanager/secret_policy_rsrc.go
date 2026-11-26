package secretsmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
	awspolicy "github.com/hashicorp/awspolicyequivalence"
)

const secretPolicyARN = `^(?:|arn:aws(?:-[a-z]+)*:[^:]*:` +
	`(?:[a-z]{2,4}(?:-[a-z]+)+-\d{1,2})?:` +
	`(?:aws|aws-managed|third-party|aws-marketplace|partner-managed|\d{12}|cw[^:\n]{10})?:` +
	`(?s:.+))$`

type SecretPolicyResource struct {
	SecretArn         string `ub:"secret-arn"`
	Policy            string `ub:"policy"`
	BlockPublicPolicy *bool  `ub:"block-public-policy"`
}

type SecretPolicyResourceOutput struct {
	ARN    string `ub:"arn"`
	Policy string `ub:"policy"`
}

type policyPrior = runtime.Prior[SecretPolicyResource, *SecretPolicyResourceOutput, *awsCfg]
type policyDefinition = runtime.ResourceDefinition[
	SecretPolicyResource, *SecretPolicyResourceOutput, *awsCfg,
]

type policyClient interface {
	PutResourcePolicy(context.Context, *secretsmanager.PutResourcePolicyInput,
		...func(*secretsmanager.Options)) (*secretsmanager.PutResourcePolicyOutput, error)
	GetResourcePolicy(context.Context, *secretsmanager.GetResourcePolicyInput,
		...func(*secretsmanager.Options)) (*secretsmanager.GetResourcePolicyOutput, error)
	DeleteResourcePolicy(context.Context, *secretsmanager.DeleteResourcePolicyInput,
		...func(*secretsmanager.Options)) (*secretsmanager.DeleteResourcePolicyOutput, error)
}

func (r SecretPolicyResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Expr("input.secret-arn != null",
			constraint.Bind("secret-arn", r.SecretArn))).Message("secret-arn is required"),
		constraint.Must(constraint.Expr("input.policy != null",
			constraint.Bind("policy", r.Policy))).Message("policy is required"),
		constraint.Must(constraint.Any(
			constraint.Equals(r.Policy, ""),
			constraint.IsFormat(r.Policy, constraint.FormatJSON),
		)).Message("policy must contain one JSON value or be empty"),
		constraint.Must(constraint.IsMatch(r.SecretArn, secretPolicyARN)).
			Message("secret-arn must be a valid ARN or empty"),
	}
}

func (*SecretPolicyResource) ResourceDefinition() policyDefinition {
	return policyDefinition{
		SchemaVersion: 1,
		Validate: func(_ context.Context, r SecretPolicyResource, _ *awsCfg) error {
			_, err := r.preparePut(r.SecretArn, true)
			return err
		},
		Equality: []runtime.InputEqualityRule[SecretPolicyResource]{
			runtime.EqualBy(runtime.InputField(func(r *SecretPolicyResource) *string {
				return &r.Policy
			}), secretPoliciesEqual),
			runtime.EqualBy(runtime.InputField(func(r *SecretPolicyResource) **bool {
				return &r.BlockPublicPolicy
			}), func(a, b *bool) bool { return aws.ToBool(a) == aws.ToBool(b) }),
		},
		Replace: runtime.Replacement[SecretPolicyResource, *SecretPolicyResourceOutput, *awsCfg]{
			Fields: []runtime.AnyInputField[SecretPolicyResource]{
				runtime.InputField(func(r *SecretPolicyResource) *string { return &r.SecretArn }),
			},
		},
		StableID: func(_ SecretPolicyResource, out *SecretPolicyResourceOutput) (string, error) {
			if out == nil || out.ARN == "" {
				return "", errors.New("missing secret policy ARN")
			}
			return out.ARN, nil
		},
	}
}

func (r *SecretPolicyResource) Create(ctx context.Context, cfg *awsCfg,
) (*SecretPolicyResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createPolicy(ctx, client, defaultPolicyPolling())
}

func (r *SecretPolicyResource) Read(ctx context.Context, cfg *awsCfg, prior policyPrior,
) (*SecretPolicyResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	previous := prior.Inputs.Policy
	if prior.Outputs != nil {
		previous = prior.Outputs.Policy
	}
	return readSecretPolicy(ctx, client, policyIdentity(prior), previous)
}

func (r *SecretPolicyResource) Update(ctx context.Context, cfg *awsCfg, prior policyPrior,
) (*SecretPolicyResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.updatePolicy(ctx, client, policyIdentity(prior), defaultPolicyPolling())
}

func (*SecretPolicyResource) Delete(ctx context.Context, cfg *awsCfg, prior policyPrior) error {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return err
	}
	return deleteSecretPolicy(ctx, client, policyIdentity(prior), defaultPolicyPolling())
}

func policyIdentity(prior policyPrior) string {
	if prior.Outputs != nil && prior.Outputs.ARN != "" {
		return prior.Outputs.ARN
	}
	return prior.Inputs.SecretArn
}

func (r *SecretPolicyResource) preparePut(id string, create bool,
) (*secretsmanager.PutResourcePolicyInput, error) {
	policy, err := normalizeSecretPolicy(r.Policy)
	if err != nil {
		return nil, fmt.Errorf("normalize secret policy: %w", err)
	}
	in := &secretsmanager.PutResourcePolicyInput{
		SecretId: aws.String(id), ResourcePolicy: aws.String(policy),
	}
	if !create || aws.ToBool(r.BlockPublicPolicy) {
		in.BlockPublicPolicy = aws.Bool(aws.ToBool(r.BlockPublicPolicy))
	}
	return in, nil
}

func normalizeSecretPolicy(policy string) (string, error) {
	if policy == "" {
		return "", nil
	}
	var value any
	if err := json.Unmarshal([]byte(policy), &value); err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	return string(data), err
}

func secretPoliciesEqual(a, b string) bool {
	equal, err := awspolicy.PoliciesAreEquivalent(a, b)
	return err == nil && equal
}

func observedSecretPolicy(previous, remote string) (string, error) {
	selected := remote
	switch strings.TrimSpace(remote) {
	case "":
		selected = ""
	case "{}":
		selected = "{}"
	default:
		old := strings.TrimSpace(previous)
		if old != "" && old != "{}" {
			equivalent, err := awspolicy.PoliciesAreEquivalent(previous, remote)
			if err != nil && !strings.Contains(err.Error(), "parsing policy 1") {
				return "", fmt.Errorf("compare secret policy: %w", err)
			}
			if err == nil && equivalent {
				selected = previous
			}
		}
	}
	normalized, err := normalizeSecretPolicy(selected)
	if err != nil {
		return "", err
	}
	if secretPoliciesEqual(previous, normalized) {
		return previous, nil
	}
	return normalized, nil
}

func policyGone(err error) bool {
	if isNotFound(err) {
		return true
	}
	var invalid *types.InvalidRequestException
	return errors.As(err, &invalid) &&
		strings.Contains(invalid.ErrorMessage(), "You can't perform this operation on the secret "+
			"because it was marked for deletion")
}

func lookupSecretPolicy(ctx context.Context, client policyClient, id string,
) (*secretsmanager.GetResourcePolicyOutput, error) {
	out, err := client.GetResourcePolicy(ctx, &secretsmanager.GetResourcePolicyInput{
		SecretId: aws.String(id),
	})
	if policyGone(err) || (err == nil && out == nil) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get secret policy: %w", err)
	}
	return out, nil
}

func readSecretPolicy(ctx context.Context, client policyClient, id, previous string,
) (*SecretPolicyResourceOutput, error) {
	out, err := lookupSecretPolicy(ctx, client, id)
	if err != nil {
		return nil, err
	}
	policy, err := observedSecretPolicy(previous, aws.ToString(out.ResourcePolicy))
	if err != nil {
		return nil, err
	}
	return &SecretPolicyResourceOutput{ARN: id, Policy: policy}, nil
}

func (r *SecretPolicyResource) createPolicy(ctx context.Context, client policyClient,
	poll policyPolling,
) (*SecretPolicyResourceOutput, error) {
	in, err := r.preparePut(r.SecretArn, true)
	if err != nil {
		return nil, err
	}
	snapshot, err := lookupSecretPolicy(ctx, client, r.SecretArn)
	if err != nil && !errors.Is(err, runtime.ErrNotFound) {
		return nil, err
	}
	out, err := putSecretPolicy(ctx, client, in, poll)
	if err != nil {
		return nil, err
	}
	finish := func() (*SecretPolicyResourceOutput, error) {
		if out == nil || aws.ToString(out.ARN) == "" {
			return nil, errors.New("put secret policy: missing ARN")
		}
		id := aws.ToString(out.ARN)
		err := poll.run(ctx, "secret policy visibility", func() (bool, error) {
			_, err := lookupSecretPolicy(ctx, client, id)
			if errors.Is(err, runtime.ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		})
		if err != nil {
			return nil, err
		}
		return readSecretPolicy(ctx, client, id, aws.ToString(in.ResourcePolicy))
	}
	result, err := finish()
	if err == nil {
		return result, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	var cleanupErr error
	if snapshot != nil && aws.ToString(snapshot.ResourcePolicy) != "" {
		_, cleanupErr = putSecretPolicy(cleanupCtx, client, &secretsmanager.PutResourcePolicyInput{
			SecretId: aws.String(r.SecretArn), ResourcePolicy: snapshot.ResourcePolicy,
		}, poll)
	} else {
		cleanupErr = deleteSecretPolicy(cleanupCtx, client, r.SecretArn, poll)
	}
	if cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("restore secret policy: %w", cleanupErr))
	}
	return nil, err
}

func (r *SecretPolicyResource) updatePolicy(ctx context.Context, client policyClient,
	id string, poll policyPolling,
) (*SecretPolicyResourceOutput, error) {
	in, err := r.preparePut(id, false)
	if err != nil {
		return nil, err
	}
	if _, err := putSecretPolicy(ctx, client, in, poll); err != nil {
		return nil, err
	}
	return readSecretPolicy(ctx, client, id, aws.ToString(in.ResourcePolicy))
}

func putSecretPolicy(ctx context.Context, client policyClient,
	in *secretsmanager.PutResourcePolicyInput, poll policyPolling,
) (*secretsmanager.PutResourcePolicyOutput, error) {
	var out *secretsmanager.PutResourcePolicyOutput
	var last error
	err := poll.run(ctx, "put secret policy", func() (bool, error) {
		out, last = client.PutResourcePolicy(ctx, in)
		if last == nil {
			return true, nil
		}
		var malformed *types.MalformedPolicyDocumentException
		if errors.As(last, &malformed) && strings.Contains(malformed.ErrorMessage(),
			"This resource policy contains an unsupported principal") {
			return false, nil
		}
		return false, last
	})
	if err != nil {
		return nil, fmt.Errorf("put secret policy: %w", errors.Join(err, last))
	}
	return out, nil
}

func deleteSecretPolicy(ctx context.Context, client policyClient, id string,
	poll policyPolling,
) error {
	_, err := client.DeleteResourcePolicy(ctx, &secretsmanager.DeleteResourcePolicyInput{
		SecretId: aws.String(id),
	})
	if policyGone(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete secret policy: %w", err)
	}
	return poll.run(ctx, "secret policy deletion", func() (bool, error) {
		out, err := lookupSecretPolicy(ctx, client, id)
		if errors.Is(err, runtime.ErrNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		return aws.ToString(out.ResourcePolicy) == "", nil
	})
}

type policyPolling struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func defaultPolicyPolling() policyPolling {
	return policyPolling{now: time.Now, sleep: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}}
}

func (p policyPolling) run(ctx context.Context, what string, probe func() (bool, error)) error {
	deadline := p.now().Add(2 * time.Minute)
	delay := 500 * time.Millisecond
	graceUsed := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ready, err := probe()
		if err != nil {
			return err
		}
		if ready {
			return nil
		}
		if !p.now().Before(deadline) {
			if graceUsed {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			graceUsed = true
		}
		if err := p.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(2*delay, 10*time.Second)
	}
}
