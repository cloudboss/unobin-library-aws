package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"reflect"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	sdk "github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/codebuild/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
)

const projectName = "unobin-it-codebuild-webhook"
const roleName = "unobin-it-codebuild-webhook-role"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	result, err := sdk.NewFromConfig(cfg).BatchGetProjects(ctx,
		&sdk.BatchGetProjectsInput{Names: []string{projectName}})
	if err != nil {
		return fmt.Errorf("get managed project and webhook: %w", err)
	}
	if result == nil {
		return errors.New("get project returned no response")
	}
	roleClient := iam.NewFromConfig(cfg)
	if os.Getenv("VERIFY_PHASE") == "destroyed" {
		if len(result.Projects) != 0 {
			return errors.New("managed project or webhook still exists")
		}
		_, err := roleClient.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(roleName)})
		var absent *iamtypes.NoSuchEntityException
		if !errors.As(err, &absent) {
			return fmt.Errorf("managed role cleanup: got %v", err)
		}
		return nil
	}
	pattern, buildType := "^refs/heads/main$", types.WebhookBuildTypeBuild
	switch phase := os.Getenv("VERIFY_PHASE"); phase {
	case "applied":
	case "updated":
		pattern, buildType = "^refs/heads/release$", types.WebhookBuildTypeBuildBatch
	default:
		return fmt.Errorf("unexpected VERIFY_PHASE %q", phase)
	}
	if len(result.Projects) != 1 {
		return fmt.Errorf("expected one project, got %d", len(result.Projects))
	}
	project := result.Projects[0]
	webhook := project.Webhook
	if aws.ToString(project.Name) != projectName || webhook == nil {
		return errors.New("managed project or webhook is missing")
	}
	filters := [][]types.WebhookFilter{{
		{Type: "EVENT", Pattern: aws.String("PUSH"), ExcludeMatchedPattern: aws.Bool(false)},
		{Type: "HEAD_REF", Pattern: aws.String(pattern), ExcludeMatchedPattern: aws.Bool(false)},
	}}
	if webhook.BuildType != buildType || !reflect.DeepEqual(webhook.FilterGroups, filters) {
		return fmt.Errorf("unexpected remote webhook type or filters: %#v", webhook)
	}
	role, err := roleClient.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String(roleName)})
	if err != nil {
		return fmt.Errorf("get managed role: %w", err)
	}
	if role == nil || role.Role == nil ||
		aws.ToString(role.Role.Arn) != aws.ToString(project.ServiceRole) {
		return errors.New("project does not use the managed role")
	}
	return nil
}
