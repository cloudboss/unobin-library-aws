package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	awspolicy "github.com/hashicorp/awspolicyequivalence"
)

const (
	secretName          = "unobin-it-secret"
	wantValue           = "initial-secret" // the value the first apply set
	managedVersionValue = "managed-version-secret"
	managedVersionStage = "AWSPENDING"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("verify: %v", err)
	}
}

func run() error {
	phase := os.Getenv("VERIFY_PHASE")
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("load aws config: %w", err)
	}
	client := secretsmanager.NewFromConfig(cfg)

	switch phase {
	case "applied":
		if err := verifyApplied(ctx, client); err != nil {
			return err
		}
		return verifyPolicy(ctx, client, "secretsmanager:GetSecretValue")
	case "updated":
		value, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
			SecretId: aws.String(secretName),
		})
		if err != nil {
			return err
		}
		if aws.ToString(value.SecretString) != "rotated-secret" {
			return fmt.Errorf("updated secret value: %q", aws.ToString(value.SecretString))
		}
		if err := verifyPolicy(ctx, client, "secretsmanager:DescribeSecret"); err != nil {
			return err
		}
		return removePolicy(ctx, client)
	case "destroyed":
		return verifyDestroyed(ctx, client)
	default:
		return fmt.Errorf("VERIFY_PHASE must be applied, updated or destroyed, got %q", phase)
	}
}

func verifyApplied(ctx context.Context, client *secretsmanager.Client) error {
	resp, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(secretName),
	})
	if err != nil {
		return fmt.Errorf("get secret value %s: %w", secretName, err)
	}
	if got := aws.ToString(resp.SecretString); got != wantValue {
		return fmt.Errorf("secret value is %q, want %q", got, wantValue)
	}
	if err := verifyManagedVersion(ctx, client); err != nil {
		return err
	}
	fmt.Printf("ok: secret %s present with both expected values\n", secretName)
	return nil
}

func verifyManagedVersion(ctx context.Context, client *secretsmanager.Client) error {
	versions, err := client.ListSecretVersionIds(ctx,
		&secretsmanager.ListSecretVersionIdsInput{
			SecretId:          aws.String(secretName),
			IncludeDeprecated: aws.Bool(true),
		})
	if err != nil {
		return fmt.Errorf("list secret versions %s: %w", secretName, err)
	}
	for _, version := range versions.Versions {
		if !hasStage(version.VersionStages, managedVersionStage) {
			continue
		}
		value, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
			SecretId:  aws.String(secretName),
			VersionId: version.VersionId,
		})
		if err != nil {
			return fmt.Errorf("get managed secret version: %w", err)
		}
		if got := aws.ToString(value.SecretString); got != managedVersionValue {
			return fmt.Errorf("managed secret value is %q, want %q",
				got, managedVersionValue)
		}
		return nil
	}
	return fmt.Errorf("secret version with stage %s not found", managedVersionStage)
}

func hasStage(stages []string, want string) bool {
	return slices.Contains(stages, want)
}

func verifyDestroyed(ctx context.Context, client *secretsmanager.Client) error {
	resp, err := client.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{
		SecretId: aws.String(secretName),
	})
	if err != nil {
		if isSecretGone(err) {
			fmt.Printf("ok: secret %s gone\n", secretName)
			return nil
		}
		return fmt.Errorf("describe secret %s: %w", secretName, err)
	}
	// A force-deleted secret is removed outright; a windowed delete would leave it
	// with a deletion date set. Either counts as destroyed.
	if resp.DeletedDate != nil {
		fmt.Printf("ok: secret %s scheduled for deletion\n", secretName)
		return nil
	}
	return fmt.Errorf("secret %s still exists", secretName)
}

// isSecretGone reports whether err is Secrets Manager's not-found error.
func isSecretGone(err error) bool {
	var notFound *smtypes.ResourceNotFoundException
	return errors.As(err, &notFound)
}

func verifyPolicy(ctx context.Context, client *secretsmanager.Client, action string) error {
	out, err := client.GetResourcePolicy(ctx, &secretsmanager.GetResourcePolicyInput{
		SecretId: aws.String(secretName),
	})
	if err != nil {
		return fmt.Errorf("get attached policy: %w", err)
	}
	arn := aws.ToString(out.ARN)
	components := strings.Split(arn, ":")
	if len(components) < 6 {
		return fmt.Errorf("invalid policy secret ARN: %q", arn)
	}
	expected := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",`+
		`"Principal":{"AWS":"%s"},"Action":"%s","Resource":"%s"}]}`,
		components[4], action, arn)
	equal, err := awspolicy.PoliciesAreEquivalent(expected, aws.ToString(out.ResourcePolicy))
	if err != nil {
		return err
	}
	if !equal {
		return fmt.Errorf("unexpected attached policy: %s", aws.ToString(out.ResourcePolicy))
	}
	return nil
}

func removePolicy(ctx context.Context, client *secretsmanager.Client) error {
	directory := os.Getenv("VERIFY_BUILD_DIR")
	configPath := filepath.Join(directory, "policy-removed", "config.ub")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return err
	}
	source := filepath.Join("tests", "integration", "scenarios", "secretsmanager",
		"config-policy-removed.ub")
	contents, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := os.WriteFile(configPath, contents, 0o600); err != nil {
		return err
	}
	command := func(args ...string) error {
		cmd := exec.CommandContext(ctx, filepath.Join(directory, "secretsmanager"), args...)
		cmd.Dir = directory
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("scenario command %v: %w: %s", args, err, output)
		}
		return nil
	}
	if err := command("pin", "-c", configPath); err != nil {
		return err
	}
	planPath := filepath.Join(directory, "policy-removed.plan")
	if err := command("plan", "-c", configPath, "-o", planPath); err != nil {
		return err
	}
	if err := command("apply", planPath); err != nil {
		return err
	}
	secret, err := client.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{
		SecretId: aws.String(secretName),
	})
	if err != nil {
		return fmt.Errorf("secret must remain after policy deletion: %w", err)
	}
	if secret.DeletedDate != nil {
		return fmt.Errorf("secret was deleted with its policy")
	}
	policy, err := client.GetResourcePolicy(ctx, &secretsmanager.GetResourcePolicyInput{
		SecretId: aws.String(secretName),
	})
	if err != nil {
		return fmt.Errorf("get policy after attachment deletion: %w", err)
	}
	if aws.ToString(policy.ResourcePolicy) != "" {
		return fmt.Errorf("policy remains after attachment deletion: %s", *policy.ResourcePolicy)
	}
	return nil
}
