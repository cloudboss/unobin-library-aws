package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	schedulerapi "github.com/aws/aws-sdk-go-v2/service/scheduler"
	schedulertypes "github.com/aws/aws-sdk-go-v2/service/scheduler/types"

	"github.com/cloudboss/unobin-library-aws/tests/integration/scenario"
)

const groupName = "unobin-it-schedule-group"

//go:embed config-clear.ub
var clearConfig []byte

func main() {
	if err := run(); err != nil {
		log.Fatalf("verify: %v", err)
	}
}

func run() error {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("load AWS configuration: %w", err)
	}
	client := schedulerapi.NewFromConfig(cfg)
	buildDir := os.Getenv("VERIFY_BUILD_DIR")
	arnPath := filepath.Join(buildDir, "schedule-group-arn")
	switch os.Getenv("VERIFY_PHASE") {
	case "applied":
		arn, err := verifyGroup(ctx, client, map[string]string{
			"owner": "initial", "remove": "obsolete",
		})
		if err != nil {
			return err
		}
		return os.WriteFile(arnPath, []byte(arn), 0o600)
	case "updated":
		savedARN, err := os.ReadFile(arnPath)
		if err != nil {
			return err
		}
		updated, err := verifyGroup(ctx, client, map[string]string{"owner": ""})
		if err != nil {
			return err
		}
		if updated != string(savedARN) {
			return fmt.Errorf("updated group ARN is %q, want %q", updated, savedARN)
		}
		if err := applyClear(ctx, buildDir); err != nil {
			return err
		}
		cleared, err := verifyGroup(ctx, client, map[string]string{})
		if err != nil {
			return err
		}
		if cleared != string(savedARN) {
			return fmt.Errorf("cleared group ARN is %q, want %q", cleared, savedARN)
		}
		return nil
	case "destroyed":
		_, err := client.GetScheduleGroup(ctx, &schedulerapi.GetScheduleGroupInput{
			Name: aws.String(groupName),
		})
		var missing *schedulertypes.ResourceNotFoundException
		if !errors.As(err, &missing) {
			return fmt.Errorf("expected schedule group %s to be absent, got %v", groupName, err)
		}
		fmt.Printf("ok: schedule group %s is gone\n", groupName)
		return nil
	default:
		return errors.New("VERIFY_PHASE must be applied, updated, or destroyed")
	}
}

func verifyGroup(
	ctx context.Context, client *schedulerapi.Client, want map[string]string,
) (string, error) {
	out, err := client.GetScheduleGroup(ctx, &schedulerapi.GetScheduleGroupInput{
		Name: aws.String(groupName),
	})
	if err != nil {
		return "", fmt.Errorf("get schedule group %s: %w", groupName, err)
	}
	arn := aws.ToString(out.Arn)
	if arn == "" || aws.ToString(out.Name) != groupName ||
		out.State != schedulertypes.ScheduleGroupStateActive {
		return "", fmt.Errorf("unexpected group name %q, ARN %q or state %q",
			aws.ToString(out.Name), arn, out.State)
	}
	listed, err := client.ListTagsForResource(ctx, &schedulerapi.ListTagsForResourceInput{
		ResourceArn: &arn,
	})
	if err != nil {
		return "", fmt.Errorf("list tags on %s: %w", arn, err)
	}
	got := make(map[string]string, len(listed.Tags))
	for _, tag := range listed.Tags {
		got[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	if !maps.Equal(got, want) {
		return "", fmt.Errorf("tags on %s are %v, want %v", arn, got, want)
	}
	fmt.Printf("ok: schedule group %s is active with tags %v\n", arn, got)
	return arn, nil
}

func applyClear(ctx context.Context, buildDir string) error {
	factory := scenario.Factory{Dir: buildDir, Name: "scheduler-schedule-group"}
	if _, err := factory.ApplyConfig(ctx, "clear", clearConfig, "plan-clear.json"); err != nil {
		return fmt.Errorf("clear group tags: %w", err)
	}
	return nil
}
