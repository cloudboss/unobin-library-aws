package ecr

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// PullThroughCacheRuleResource manages a registry's pull through cache rule.
// Omitted authentication values delegate to the API and do not clear remote values.
type PullThroughCacheRuleResource struct {
	ECRRepositoryPrefix      string  `ub:"ecr-repository-prefix"`
	UpstreamRegistryURL      string  `ub:"upstream-registry-url"`
	CredentialARN            *string `ub:"credential-arn"`
	CustomRoleARN            *string `ub:"custom-role-arn"`
	UpstreamRepositoryPrefix *string `ub:"upstream-repository-prefix"`
}

type PullThroughCacheRuleResourceOutput struct {
	ECRRepositoryPrefix      string  `ub:"ecr-repository-prefix"`
	UpstreamRegistryURL      string  `ub:"upstream-registry-url"`
	CredentialARN            *string `ub:"credential-arn"`
	CustomRoleARN            *string `ub:"custom-role-arn"`
	UpstreamRepositoryPrefix *string `ub:"upstream-repository-prefix"`
	RegistryID               string  `ub:"registry-id"`
	Region                   string  `ub:"region"`
}

type pullCachePrior = runtime.Prior[
	PullThroughCacheRuleResource, *PullThroughCacheRuleResourceOutput, *awsCfg,
]
type pullCacheDefinition = runtime.ResourceDefinition[
	PullThroughCacheRuleResource, *PullThroughCacheRuleResourceOutput, *awsCfg,
]

type pullCacheClient interface {
	CreatePullThroughCacheRule(context.Context, *ecr.CreatePullThroughCacheRuleInput,
		...func(*ecr.Options)) (*ecr.CreatePullThroughCacheRuleOutput, error)
	DescribePullThroughCacheRules(context.Context, *ecr.DescribePullThroughCacheRulesInput,
		...func(*ecr.Options)) (*ecr.DescribePullThroughCacheRulesOutput, error)
	UpdatePullThroughCacheRule(context.Context, *ecr.UpdatePullThroughCacheRuleInput,
		...func(*ecr.Options)) (*ecr.UpdatePullThroughCacheRuleOutput, error)
	DeletePullThroughCacheRule(context.Context, *ecr.DeletePullThroughCacheRuleInput,
		...func(*ecr.Options)) (*ecr.DeletePullThroughCacheRuleOutput, error)
}

func (r *PullThroughCacheRuleResource) preparePullCache(prefix string,
) (*ecr.CreatePullThroughCacheRuleInput, error) {
	for _, field := range []struct {
		name  string
		value *string
	}{
		{"credential-arn", r.CredentialARN}, {"custom-role-arn", r.CustomRoleARN},
	} {
		if aws.ToString(field.value) == "" {
			continue
		}
		parts := strings.SplitN(*field.value, ":", 6)
		if len(parts) != 6 || parts[0] != "arn" || !pullCachePartition.MatchString(parts[1]) ||
			parts[5] == "" || (parts[3] != "" && !pullCacheRegion.MatchString(parts[3])) ||
			(parts[4] != "" && !pullCacheAccount.MatchString(parts[4])) {
			return nil, fmt.Errorf("prepare pull through cache rule %s: %s must be a valid ARN",
				prefix, field.name)
		}
	}
	return &ecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String(prefix), UpstreamRegistryUrl: aws.String(r.UpstreamRegistryURL),
		CredentialArn:            pullCacheNonempty(r.CredentialARN),
		CustomRoleArn:            pullCacheNonempty(r.CustomRoleARN),
		UpstreamRepositoryPrefix: pullCacheNonempty(r.UpstreamRepositoryPrefix),
	}, nil
}

func (r *PullThroughCacheRuleResource) createPullCache(ctx context.Context,
	client pullCacheClient, region string,
) (*PullThroughCacheRuleResourceOutput, error) {
	in, err := r.preparePullCache(r.ECRRepositoryPrefix)
	if err != nil {
		return nil, err
	}
	created, err := client.CreatePullThroughCacheRule(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("creating ECR Pull Through Cache Rule (%s): %w",
			r.ECRRepositoryPrefix, err)
	}
	out, err := readPullCache(ctx, client, r.ECRRepositoryPrefix, region, false)
	if err == nil {
		err = checkPullCacheIdentity(out)
	}
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	cleanup := &ecr.DeletePullThroughCacheRuleInput{EcrRepositoryPrefix: in.EcrRepositoryPrefix}
	if created != nil {
		cleanup.RegistryId = pullCacheNonempty(created.RegistryId)
	}
	_, cleanupErr := client.DeletePullThroughCacheRule(cleanupCtx, cleanup)
	if cleanupErr != nil && !isPullCacheNotFound(cleanupErr) {
		err = errors.Join(err, fmt.Errorf("deleting ECR Pull Through Cache Rule (%s): %w",
			r.ECRRepositoryPrefix, cleanupErr))
	}
	return nil, err
}

func readPullCache(ctx context.Context, client pullCacheClient, prefix, region string,
	established bool,
) (*PullThroughCacheRuleResourceOutput, error) {
	paginator := ecr.NewDescribePullThroughCacheRulesPaginator(client,
		&ecr.DescribePullThroughCacheRulesInput{EcrRepositoryPrefixes: []string{prefix}})
	var rules []types.PullThroughCacheRule
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			if established && isPullCacheNotFound(err) {
				return nil, runtime.ErrNotFound
			}
			return nil, fmt.Errorf("reading ECR Pull Through Cache Rule (%s): %w", prefix, err)
		}
		rules = append(rules, page.PullThroughCacheRules...)
	}
	if len(rules) != 1 {
		if established {
			return nil, runtime.ErrNotFound
		}
		return nil, fmt.Errorf("reading ECR Pull Through Cache Rule (%s): expected 1 result, got %d",
			prefix, len(rules))
	}
	rule := rules[0]
	return &PullThroughCacheRuleResourceOutput{
		ECRRepositoryPrefix: aws.ToString(rule.EcrRepositoryPrefix),
		UpstreamRegistryURL: aws.ToString(rule.UpstreamRegistryUrl),
		CredentialARN:       rule.CredentialArn, CustomRoleARN: rule.CustomRoleArn,
		UpstreamRepositoryPrefix: rule.UpstreamRepositoryPrefix,
		RegistryID:               aws.ToString(rule.RegistryId), Region: region,
	}, nil
}

func (r *PullThroughCacheRuleResource) updatePullCache(ctx context.Context,
	client pullCacheClient, prior pullCachePrior,
) (*PullThroughCacheRuleResourceOutput, error) {
	if err := checkPullCacheIdentity(prior.Outputs); err != nil {
		return nil, err
	}
	in, err := r.preparePullCache(prior.Outputs.ECRRepositoryPrefix)
	if err != nil {
		return nil, err
	}
	current := prior.Observed
	if current == nil {
		current = prior.Outputs
	}
	changed := runtime.Changed(prior.Inputs.CredentialARN, r.CredentialARN) ||
		runtime.Changed(prior.Inputs.CustomRoleARN, r.CustomRoleARN)
	drift := (in.CredentialArn != nil &&
		*in.CredentialArn != aws.ToString(current.CredentialARN)) ||
		(in.CustomRoleArn != nil && *in.CustomRoleArn != aws.ToString(current.CustomRoleARN))
	if !changed && !drift {
		return current, nil
	}
	_, err = client.UpdatePullThroughCacheRule(ctx, &ecr.UpdatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: in.EcrRepositoryPrefix, CredentialArn: in.CredentialArn,
		CustomRoleArn: in.CustomRoleArn,
	})
	if err != nil {
		return nil, fmt.Errorf("updating ECR Pull Through Cache Rule (%s): %w",
			prior.Outputs.ECRRepositoryPrefix, err)
	}
	return readPullCache(ctx, client, prior.Outputs.ECRRepositoryPrefix, prior.Outputs.Region, true)
}

func deletePullCache(ctx context.Context, client pullCacheClient,
	saved *PullThroughCacheRuleResourceOutput,
) error {
	if err := checkPullCacheIdentity(saved); err != nil {
		return err
	}
	_, err := client.DeletePullThroughCacheRule(ctx, &ecr.DeletePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String(saved.ECRRepositoryPrefix),
		RegistryId:          aws.String(saved.RegistryID),
	})
	if err != nil && !isPullCacheNotFound(err) {
		return fmt.Errorf("deleting ECR Pull Through Cache Rule (%s): %w", saved.ECRRepositoryPrefix, err)
	}
	return nil
}

const pullCachePrefixPattern = `^((?:[a-z0-9]+(?:[._-][a-z0-9]+)*/)*` +
	`[a-z0-9]+(?:[._-][a-z0-9]+)*/?|ROOT)$`

var (
	pullCachePartition = regexp.MustCompile(`^aws(-[a-z]+)*$`)
	pullCacheRegion    = regexp.MustCompile(`^[a-z]{2,4}(?:-[a-z]+)+-\d{1,2}$`)
	pullCacheAccount   = regexp.MustCompile(
		`^(aws|aws-managed|third-party|aws-marketplace|partner-managed|\d{12}|cw.{10})$`)
)

func (r PullThroughCacheRuleResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.ECRRepositoryPrefix, nil)).
			Message("ecr-repository-prefix is required"),
		constraint.Must(constraint.NotEquals(r.UpstreamRegistryURL, nil)).
			Message("upstream-registry-url is required"),
		constraint.Must(constraint.IsMatch(r.ECRRepositoryPrefix, pullCachePrefixPattern)).
			Message("ecr-repository-prefix must match repository prefix syntax"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.prefix) >= 2 && @core.byte-length(input.prefix) <= 30",
			constraint.Bind("prefix", r.ECRRepositoryPrefix),
		)).Message("ecr-repository-prefix must contain 2-30 bytes"),
		constraint.When(constraint.NotEquals(r.UpstreamRepositoryPrefix, nil)).
			Require(constraint.IsMatch(r.UpstreamRepositoryPrefix, pullCachePrefixPattern)).
			Message("upstream-repository-prefix must match repository prefix syntax"),
		constraint.When(constraint.NotEquals(r.UpstreamRepositoryPrefix, nil)).
			Require(constraint.Expr(
				"@core.byte-length(input.prefix ?? '') >= 2 && @core.byte-length(input.prefix ?? '') <= 30",
				constraint.Bind("prefix", r.UpstreamRepositoryPrefix),
			)).Message("upstream-repository-prefix must contain 2-30 bytes"),
	}
}

func (*PullThroughCacheRuleResource) ResourceDefinition() pullCacheDefinition {
	return pullCacheDefinition{
		SchemaVersion: 1,
		Validate: func(_ context.Context, in PullThroughCacheRuleResource, _ *awsCfg) error {
			_, err := in.preparePullCache(in.ECRRepositoryPrefix)
			return err
		},
		Replace: runtime.Replacement[
			PullThroughCacheRuleResource, *PullThroughCacheRuleResourceOutput, *awsCfg,
		]{
			Fields: []runtime.AnyInputField[PullThroughCacheRuleResource]{
				runtime.InputField(func(r *PullThroughCacheRuleResource) *string {
					return &r.ECRRepositoryPrefix
				}),
				runtime.InputField(func(r *PullThroughCacheRuleResource) *string {
					return &r.UpstreamRegistryURL
				}),
				runtime.InputField(func(r *PullThroughCacheRuleResource) **string {
					return &r.UpstreamRepositoryPrefix
				}),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(cfg *awsCfg) **string { return &cfg.Region }),
			},
			Drift: []runtime.DriftRule[*PullThroughCacheRuleResourceOutput]{
				runtime.ReplaceOnDrift(runtime.OutputField(func(out *PullThroughCacheRuleResourceOutput,
				) *string {
					return &out.UpstreamRegistryURL
				}), func(a, b string) bool { return a != b }),
				runtime.ReplaceOnDrift(runtime.OutputField(func(out *PullThroughCacheRuleResourceOutput,
				) **string {
					return &out.UpstreamRepositoryPrefix
				}),
					func(a, b *string) bool { return runtime.Changed(a, b) }),
			},
		},
		StableID: func(_ PullThroughCacheRuleResource, out *PullThroughCacheRuleResourceOutput,
		) (string, error) {
			if err := checkPullCacheIdentity(out); err != nil {
				return "", err
			}
			return out.RegistryID + "/" + out.Region + "/" + out.ECRRepositoryPrefix, nil
		},
	}
}

func (r *PullThroughCacheRuleResource) Create(ctx context.Context, cfg *awsCfg,
) (*PullThroughCacheRuleResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createPullCache(ctx, client, region(client))
}

func (r *PullThroughCacheRuleResource) Read(ctx context.Context, cfg *awsCfg, prior pullCachePrior,
) (*PullThroughCacheRuleResourceOutput, error) {
	client, err := priorPullCacheClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return readPullCache(ctx, client, prior.Outputs.ECRRepositoryPrefix, prior.Outputs.Region, true)
}

func (r *PullThroughCacheRuleResource) Update(ctx context.Context, cfg *awsCfg,
	prior pullCachePrior,
) (*PullThroughCacheRuleResourceOutput, error) {
	client, err := priorPullCacheClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return r.updatePullCache(ctx, client, prior)
}

func (*PullThroughCacheRuleResource) Delete(ctx context.Context, cfg *awsCfg, prior pullCachePrior,
) error {
	client, err := priorPullCacheClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	return deletePullCache(ctx, client, prior.Outputs)
}

func priorPullCacheClient(ctx context.Context, cfg *awsCfg, prior pullCachePrior,
) (*ecr.Client, error) {
	if err := checkPullCacheIdentity(prior.Outputs); err != nil {
		return nil, err
	}
	if prior.Configuration != nil {
		cfg = prior.Configuration
	}
	var regional awsCfg
	if cfg != nil {
		regional = *cfg
	}
	regional.Region = aws.String(prior.Outputs.Region)
	return newClient(ctx, &regional)
}

func checkPullCacheIdentity(out *PullThroughCacheRuleResourceOutput) error {
	if out == nil || out.ECRRepositoryPrefix == "" || out.RegistryID == "" || out.Region == "" {
		return errors.New(
			"pull through cache rule saved identity requires prefix, registry-id and region")
	}
	return nil
}

func isPullCacheNotFound(err error) bool {
	var missing *types.PullThroughCacheRuleNotFoundException
	return errors.As(err, &missing)
}

func pullCacheNonempty(value *string) *string {
	if aws.ToString(value) == "" {
		return nil
	}
	return value
}
