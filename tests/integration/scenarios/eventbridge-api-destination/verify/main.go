package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
)

const (
	destinationName = "unobin-it-api-destination"
	connectionName  = "unobin-it-api-destination-connection"
)

func main() {
	if err := verify(context.Background(), os.Getenv("VERIFY_PHASE")); err != nil {
		log.Fatal(err)
	}
}

func verify(ctx context.Context, phase string) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	client := eventbridge.NewFromConfig(cfg)
	out, err := client.DescribeApiDestination(ctx,
		&eventbridge.DescribeApiDestinationInput{Name: aws.String(destinationName)})
	if phase == "destroyed" {
		var missing *types.ResourceNotFoundException
		if !errors.As(err, &missing) {
			return fmt.Errorf("expected absent destination, got %v and %+v", err, out)
		}
		connection, err := client.DescribeConnection(ctx,
			&eventbridge.DescribeConnectionInput{Name: aws.String(connectionName)})
		if !errors.As(err, &missing) {
			return fmt.Errorf("expected absent connection, got %v and %+v", err, connection)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("describe API destination: %w", err)
	}
	return verifyDestination(out, phase)
}

func verifyDestination(out *eventbridge.DescribeApiDestinationOutput, phase string) error {
	description, method, endpoint, rate := "initial destination", "POST", "initial", int32(300)
	if phase == "updated" {
		description, method, endpoint, rate = "updated destination", "PATCH", "updated", 100
	} else if phase != "applied" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	if out == nil || aws.ToString(out.Name) != destinationName ||
		!strings.Contains(aws.ToString(out.ApiDestinationArn), ":api-destination/"+destinationName) ||
		!strings.Contains(aws.ToString(out.ConnectionArn), ":connection/"+connectionName+"/") ||
		aws.ToString(out.Description) != description || string(out.HttpMethod) != method ||
		aws.ToString(out.InvocationEndpoint) != "https://endpoint.invalid/"+endpoint ||
		aws.ToInt32(out.InvocationRateLimitPerSecond) != rate {
		return fmt.Errorf("unexpected destination values: %+v", out)
	}
	return nil
}
