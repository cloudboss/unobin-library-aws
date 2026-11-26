package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/cloudboss/unobin/pkg/constraint"
)

type PolicyDataSource struct {
	Arn        *string `ub:"arn"`
	PolicyName *string `ub:"policy-name"`
	PathPrefix *string `ub:"path-prefix"`
}

type PolicyDataSourceOutput struct {
	Arn             string            `ub:"arn"`
	AttachmentCount int64             `ub:"attachment-count"`
	Description     string            `ub:"description"`
	PolicyName      string            `ub:"policy-name"`
	Path            string            `ub:"path"`
	PolicyID        string            `ub:"policy-id"`
	Document        string            `ub:"document"`
	Tags            map[string]string `ub:"tags"`
}

func (r PolicyDataSource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.ForbiddenWith(r.Arn, r.PolicyName, r.PathPrefix),
		constraint.Must(
			constraint.IsMatch(r.PathPrefix, `^/(?:[A-Za-z0-9.,+@=_-]+/)*$`),
		).Message("path-prefix must be a slash-delimited ASCII path"),
		constraint.Must(constraint.MaxItems(r.PathPrefix, 512)).
			Message("path-prefix must be at most 512 characters"),
	}
}

type policyLookupClient interface {
	ListPolicies(context.Context, *iam.ListPoliciesInput, ...func(*iam.Options)) (
		*iam.ListPoliciesOutput, error)
	GetPolicy(context.Context, *iam.GetPolicyInput, ...func(*iam.Options)) (
		*iam.GetPolicyOutput, error)
	GetPolicyVersion(context.Context, *iam.GetPolicyVersionInput, ...func(*iam.Options)) (
		*iam.GetPolicyVersionOutput, error)
}

type policyLookupClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func (r *PolicyDataSource) Read(ctx context.Context, cfg *awsCfg) (*PolicyDataSourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.read(ctx, client, policyLookupClock{now: time.Now, sleep: sleepPolicyLookup})
}

func (r *PolicyDataSource) prepareLookup() (*iam.ListPoliciesInput, error) {
	if value := aws.ToString(r.Arn); value != "" && !validGroupPolicyAttachmentARN(value) {
		return nil, fmt.Errorf("arn %q must be a valid ARN", value)
	}
	request := &iam.ListPoliciesInput{}
	if aws.ToString(r.PathPrefix) != "" {
		request.PathPrefix = r.PathPrefix
	}
	return request, nil
}

func (r *PolicyDataSource) read(ctx context.Context, client policyLookupClient,
	clock policyLookupClock) (*PolicyDataSourceOutput, error) {
	request, err := r.prepareLookup()
	if err != nil {
		return nil, err
	}
	arn := aws.ToString(r.Arn)
	if arn == "" {
		err = retryPolicyLookup(ctx, clock, func() (bool, error) {
			var policies []iamtypes.Policy
			input := *request
			for {
				page, err := client.ListPolicies(ctx, &input)
				if err != nil {
					return false, fmt.Errorf("list policies: %w", err)
				}
				if page == nil {
					break
				}
				for _, policy := range page.Policies {
					if reflect.ValueOf(policy).IsZero() {
						continue
					}
					if name := aws.ToString(r.PolicyName); name == "" || name == aws.ToString(policy.PolicyName) {
						policies = append(policies, policy)
					}
				}
				if !page.IsTruncated {
					break
				}
				input.Marker = page.Marker
			}
			switch len(policies) {
			case 0:
				return true, fmt.Errorf("no matching IAM policy found")
			case 1:
				arn = aws.ToString(policies[0].Arn)
				return false, nil
			default:
				return true, fmt.Errorf("multiple IAM policies matched: %d results", len(policies))
			}
		})
		if err != nil {
			return nil, err
		}
	}
	metadata, err := client.GetPolicy(ctx, &iam.GetPolicyInput{PolicyArn: aws.String(arn)})
	if err != nil {
		return nil, fmt.Errorf("get policy %q: %w", arn, err)
	}
	if metadata == nil || metadata.Policy == nil {
		return nil, fmt.Errorf("get policy %q: no policy returned", arn)
	}
	policy := metadata.Policy
	versionInput := &iam.GetPolicyVersionInput{
		PolicyArn: policy.Arn, VersionId: policy.DefaultVersionId,
	}
	var version *iamtypes.PolicyVersion
	err = retryPolicyLookup(ctx, clock, func() (bool, error) {
		output, err := client.GetPolicyVersion(ctx, versionInput)
		if err != nil {
			var absent *iamtypes.NoSuchEntityException
			return errors.As(err, &absent), err
		}
		if output == nil || output.PolicyVersion == nil {
			return true, fmt.Errorf("no policy version returned")
		}
		version = output.PolicyVersion
		return false, nil
	})
	if err != nil {
		return nil, fmt.Errorf("get policy version %q for policy %q: %w",
			aws.ToString(policy.DefaultVersionId), aws.ToString(policy.Arn), err)
	}
	document, err := url.QueryUnescape(aws.ToString(version.Document))
	if err != nil {
		return nil, fmt.Errorf("decode document for policy %q: %w", aws.ToString(policy.Arn), err)
	}
	if trimmed := strings.TrimSpace(document); trimmed == "" || trimmed == "{}" {
		document = trimmed
	}
	if document != "" {
		var value any
		if err := json.Unmarshal([]byte(document), &value); err != nil {
			return nil, fmt.Errorf("normalize document for policy %q: %w", aws.ToString(policy.Arn), err)
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("normalize document for policy %q: %w", aws.ToString(policy.Arn), err)
		}
		document = string(encoded)
	}
	tags := tagsToMap(policy.Tags)
	if tags == nil {
		tags = map[string]string{}
	}
	maps.DeleteFunc(tags, func(key, _ string) bool { return strings.HasPrefix(key, "aws:") })
	return &PolicyDataSourceOutput{
		Arn: aws.ToString(policy.Arn), AttachmentCount: int64(aws.ToInt32(policy.AttachmentCount)),
		Description: aws.ToString(policy.Description), PolicyName: aws.ToString(policy.PolicyName),
		Path: aws.ToString(policy.Path), PolicyID: aws.ToString(policy.PolicyId),
		Document: document, Tags: tags,
	}, nil
}

func retryPolicyLookup(ctx context.Context, clock policyLookupClock,
	attempt func() (bool, error)) error {
	deadline := clock.now().Add(2 * time.Minute)
	delay := 500 * time.Millisecond
	final := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		retry, err := attempt()
		if err == nil || !retry || final {
			return err
		}
		final = !clock.now().Before(deadline)
		if err := clock.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(2*delay, 10*time.Second)
	}
}

func sleepPolicyLookup(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
