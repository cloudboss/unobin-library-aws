package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	types "github.com/aws/aws-sdk-go-v2/service/lambda/types"
)

func main() {
	if err := run(context.Background(), os.Getenv("VERIFY_PHASE")); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, phase string) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	client := lambda.NewFromConfig(cfg)
	out, err := client.GetProvisionedConcurrencyConfig(ctx,
		&lambda.GetProvisionedConcurrencyConfigInput{
			FunctionName: aws.String("unobin-it-capacity"), Qualifier: aws.String("1"),
		})
	if phase == "destroyed" {
		var missing *types.ResourceNotFoundException
		var missingConfig *types.ProvisionedConcurrencyConfigNotFoundException
		if errors.As(err, &missing) || errors.As(err, &missingConfig) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("get destroyed concurrency: %w", err)
		}
		return errors.New("provisioned concurrency still exists")
	}
	if err != nil {
		return err
	}
	var want int32
	switch phase {
	case "applied":
		want = 1
	case "updated":
		want = 2
	default:
		return fmt.Errorf("unknown phase %q", phase)
	}
	if out.Status != types.ProvisionedConcurrencyStatusEnumReady ||
		aws.ToInt32(out.AllocatedProvisionedConcurrentExecutions) != want ||
		aws.ToInt32(out.RequestedProvisionedConcurrentExecutions) != want {
		return fmt.Errorf("expected READY allocation %d, got %+v", want, out)
	}
	return nil
}
