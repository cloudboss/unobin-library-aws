package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/state/local"
)

const policyName = "unobin-it-policy-lookup"
const policyPath = "/unobin-policy-lookup/"

type policyAPI interface {
	GetPolicy(context.Context, *iam.GetPolicyInput, ...func(*iam.Options)) (
		*iam.GetPolicyOutput, error)
	GetPolicyVersion(context.Context, *iam.GetPolicyVersionInput, ...func(*iam.Options)) (
		*iam.GetPolicyVersionOutput, error)
}

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	client := iam.NewFromConfig(cfg)
	root := os.Getenv("VERIFY_BUILD_DIR")
	identityPath := filepath.Join(root, "policy-arn.json")
	phase := os.Getenv("VERIFY_PHASE")
	if phase == "destroyed" {
		body, err := os.ReadFile(identityPath)
		if err != nil {
			return err
		}
		var arn string
		if err := json.Unmarshal(body, &arn); err != nil {
			return err
		}
		return verifyGone(ctx, client, arn)
	}
	if phase != "applied" && phase != "updated" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	store, err := local.NewStore(filepath.Join(root, ".unobin/state"), "iam-policy-lookup", "config",
		encrypters.Noop{})
	if err != nil {
		return err
	}
	snapshot, err := store.Current()
	if err != nil {
		return err
	}
	managed := snapshot.Find("resource.policy")
	if managed == nil {
		return errors.New("state has no managed policy")
	}
	arn, _ := managed.Outputs["arn"].(string)
	if arn == "" {
		return errors.New("managed policy has no ARN")
	}
	body, err := json.Marshal(arn)
	if err != nil {
		return err
	}
	if err := os.WriteFile(identityPath, body, 0o600); err != nil {
		return err
	}
	lookups := map[string]map[string]any{}
	for _, name := range []string{"by-arn", "by-name", "by-path", "by-name-path"} {
		entry := snapshot.Find("data-source." + name)
		if entry == nil {
			return fmt.Errorf("state has no %s lookup", name)
		}
		lookups[name] = entry.Outputs
	}
	return verifyLookups(ctx, client, arn, phase == "updated", lookups)
}

func verifyGone(ctx context.Context, client policyAPI, arn string) error {
	_, err := client.GetPolicy(ctx, &iam.GetPolicyInput{PolicyArn: aws.String(arn)})
	var missing *types.NoSuchEntityException
	if errors.As(err, &missing) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("managed policy %s still exists", arn)
}

func verifyLookups(ctx context.Context, client policyAPI, arn string, updated bool,
	lookups map[string]map[string]any) error {
	metadata, err := client.GetPolicy(ctx, &iam.GetPolicyInput{PolicyArn: aws.String(arn)})
	if err != nil {
		return err
	}
	if metadata == nil || metadata.Policy == nil {
		return errors.New("no remote policy")
	}
	policy := metadata.Policy
	if aws.ToString(policy.PolicyName) != policyName || aws.ToString(policy.Path) != policyPath {
		return errors.New("remote policy identity differs")
	}
	version, err := client.GetPolicyVersion(ctx, &iam.GetPolicyVersionInput{
		PolicyArn: policy.Arn, VersionId: policy.DefaultVersionId})
	if err != nil {
		return err
	}
	if version == nil || version.PolicyVersion == nil {
		return errors.New("no default policy version")
	}
	document, err := url.QueryUnescape(aws.ToString(version.PolicyVersion.Document))
	if err != nil {
		return err
	}
	actions := []string{"s3:GetObject"}
	if updated {
		actions = append(actions, "s3:ListBucket")
	}
	expected := map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{
		"Effect": "Allow", "Action": actions, "Resource": "*"}}}
	wantJSON, err := json.Marshal(expected)
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal([]byte(document), &value); err != nil {
		return err
	}
	normalized, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if string(normalized) != string(wantJSON) {
		return errors.New("remote default document differs")
	}
	tags := map[string]any{}
	for _, tag := range policy.Tags {
		if key := aws.ToString(tag.Key); !strings.HasPrefix(key, "aws:") {
			tags[key] = aws.ToString(tag.Value)
		}
	}
	want := map[string]any{
		"arn": aws.ToString(policy.Arn), "policy-name": aws.ToString(policy.PolicyName),
		"policy-id": aws.ToString(policy.PolicyId), "path": aws.ToString(policy.Path),
		"description":      aws.ToString(policy.Description),
		"attachment-count": int64(aws.ToInt32(policy.AttachmentCount)),
		"document":         string(normalized), "tags": tags,
	}
	for name, got := range lookups {
		if !reflect.DeepEqual(want, got) {
			return fmt.Errorf("%s lookup differs: got %#v, want %#v", name, got, want)
		}
	}
	return nil
}
