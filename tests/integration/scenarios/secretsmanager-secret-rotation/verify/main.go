package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/tests/integration/scenario"
)

const secretName = "unobin-it-secret-rotation"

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
	client := secretsmanager.NewFromConfig(cfg)
	if os.Getenv("VERIFY_PHASE") == "destroyed" {
		_, err := client.DescribeSecret(ctx,
			&secretsmanager.DescribeSecretInput{SecretId: aws.String(secretName)})
		var missing *types.ResourceNotFoundException
		if errors.As(err, &missing) {
			return nil
		}
		return fmt.Errorf("secret must be absent after destroy: %v", err)
	}
	schedule := "cron(0 2 * * ? *)"
	if os.Getenv("VERIFY_PHASE") == "updated" {
		schedule = "cron(0 4 * * ? *)"
	}
	before, err := verifyRotation(ctx, client, schedule, true)
	if err != nil {
		return err
	}
	if os.Getenv("VERIFY_PHASE") == "applied" {
		return nil
	}
	if os.Getenv("VERIFY_PHASE") != "updated" {
		return errors.New("VERIFY_PHASE must be applied, updated or destroyed")
	}
	plan, err := applyConfig(ctx, "immediate")
	if err != nil {
		return err
	}
	found := false
	for _, step := range plan.Steps {
		if step.Binding == nil || step.Binding.Export != "secret-rotation" {
			continue
		}
		found = true
		if step.Decision != runtime.DecisionUpdate || step.Inputs["rotate-immediately"] != true {
			return fmt.Errorf("immediate-only update has unexpected plan: %+v", step)
		}
		for name, value := range step.Inputs {
			if name != "rotate-immediately" && !reflect.DeepEqual(value, step.PriorInputs[name]) {
				return fmt.Errorf("immediate-only update also changes %s", name)
			}
		}
	}
	if !found {
		return errors.New("immediate-only rotation update missing")
	}
	after, err := verifyRotation(ctx, client, schedule, true)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(before.VersionIdsToStages, after.VersionIdsToStages) ||
		!reflect.DeepEqual(before.LastChangedDate, after.LastChangedDate) ||
		!reflect.DeepEqual(before.LastRotatedDate, after.LastRotatedDate) ||
		!reflect.DeepEqual(before.NextRotationDate, after.NextRotationDate) {
		return errors.New("immediate-only update changed remote rotation state")
	}
	if _, err := applyConfig(ctx, "removed"); err != nil {
		return err
	}
	_, err = verifyRotation(ctx, client, "", false)
	return err
}

func verifyRotation(ctx context.Context, client *secretsmanager.Client,
	schedule string, enabled bool,
) (*secretsmanager.DescribeSecretOutput, error) {
	out, err := client.DescribeSecret(ctx,
		&secretsmanager.DescribeSecretInput{SecretId: aws.String(secretName)})
	if err != nil {
		return nil, err
	}
	if out == nil || out.DeletedDate != nil || aws.ToBool(out.RotationEnabled) != enabled {
		return nil, fmt.Errorf("unexpected parent secret or rotation state: %+v", out)
	}
	if enabled && (out.RotationRules == nil ||
		aws.ToString(out.RotationRules.ScheduleExpression) != schedule ||
		aws.ToString(out.RotationRules.Duration) != "2h" ||
		!strings.HasSuffix(aws.ToString(out.RotationLambdaARN), ":function:"+secretName)) {
		return nil, fmt.Errorf("unexpected rotation configuration: %+v", out)
	}
	value, err := client.GetSecretValue(ctx,
		&secretsmanager.GetSecretValueInput{SecretId: out.ARN})
	if err != nil {
		return nil, err
	}
	if value == nil || aws.ToString(value.SecretString) != "initial-rotation-value" {
		return nil, errors.New("parent secret value changed or disappeared")
	}
	return out, nil
}

func applyConfig(ctx context.Context, name string) (*runtime.PlanFile, error) {
	directory := os.Getenv("VERIFY_BUILD_DIR")
	source := filepath.Join("tests", "integration", "scenarios", "secretsmanager-secret-rotation",
		"config-"+name+".ub")
	contents, err := os.ReadFile(source)
	if err != nil {
		return nil, err
	}
	factory := scenario.Factory{Dir: directory, Name: "secretsmanager-secret-rotation"}
	return factory.ApplyConfig(
		ctx, "rotation-"+name, contents, filepath.Join(directory, "rotation-"+name+".plan"),
	)
}
