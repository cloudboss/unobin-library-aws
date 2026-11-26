package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
)

func main() {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatal(err)
	}
	phase := os.Getenv("VERIFY_PHASE")
	if err := verifyRule(ctx, ecr.NewFromConfig(cfg), phase); err != nil {
		log.Fatal(err)
	}
	if phase != "destroyed" {
		if err := verifyNoOp(ctx, phase); err != nil {
			log.Fatal(err)
		}
	}
}
func verifyRule(ctx context.Context, client ecr.DescribePullThroughCacheRulesAPIClient,
	phase string,
) error {
	paginator := ecr.NewDescribePullThroughCacheRulesPaginator(client,
		&ecr.DescribePullThroughCacheRulesInput{EcrRepositoryPrefixes: []string{"unobin-it-cache"}})
	var rules []types.PullThroughCacheRule
	for paginator.HasMorePages() {
		out, err := paginator.NextPage(ctx)
		if err != nil {
			var missing *types.PullThroughCacheRuleNotFoundException
			if phase == "destroyed" && errors.As(err, &missing) {
				return nil
			}
			return fmt.Errorf("describe pull through cache rule: %w", err)
		}
		rules = append(rules, out.PullThroughCacheRules...)
	}
	if phase == "destroyed" {
		if len(rules) != 0 {
			return fmt.Errorf("pull through cache rules remain: %+v", rules)
		}
		return nil
	}
	if phase != "applied" && phase != "updated" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	if len(rules) != 1 {
		return fmt.Errorf("expected 1 pull through cache rule, got %d", len(rules))
	}
	rule := rules[0]
	if aws.ToString(rule.EcrRepositoryPrefix) != "unobin-it-cache" ||
		aws.ToString(rule.UpstreamRegistryUrl) != "public.ecr.aws" ||
		aws.ToString(rule.UpstreamRepositoryPrefix) != "ROOT" ||
		aws.ToString(rule.RegistryId) == "" || aws.ToString(rule.CredentialArn) != "" {
		return fmt.Errorf("unexpected rule: %+v", rule)
	}
	role := ""
	if phase == "updated" {
		role = "arn:aws:iam::" + *rule.RegistryId + ":role/unobin-it-pull-cache"
	}
	if aws.ToString(rule.CustomRoleArn) != role {
		return fmt.Errorf("custom role = %q, want %q", aws.ToString(rule.CustomRoleArn), role)
	}
	return nil
}
func verifyNoOp(ctx context.Context, phase string) error {
	buildDir := os.Getenv("VERIFY_BUILD_DIR")
	if buildDir == "" {
		return errors.New("VERIFY_BUILD_DIR is required")
	}
	configPath := "config.ub"
	if phase == "updated" {
		configPath = "update/config.ub"
	}
	command := exec.CommandContext(ctx, filepath.Join(buildDir, "ecr-pull-through-cache-rule"),
		"plan", "-c", configPath, "-o", "noop.json")
	command.Dir = buildDir
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("plan unchanged configuration: %w\n%s", err, output)
	}
	encoded, err := os.ReadFile(filepath.Join(buildDir, "noop.json"))
	if err != nil {
		return err
	}
	saved, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	if err != nil {
		return err
	}
	found := false
	for _, step := range saved.Steps {
		if step.Kind != runtime.NodeResource {
			continue
		}
		if step.Decision != runtime.DecisionNoOp {
			return fmt.Errorf("%s decision = %s, want no-op", step.Address, step.Decision)
		}
		if step.Address == "resource.cache" {
			found = true
		}
	}
	if !found {
		return errors.New("missing resource.cache in unchanged plan")
	}
	return nil
}
