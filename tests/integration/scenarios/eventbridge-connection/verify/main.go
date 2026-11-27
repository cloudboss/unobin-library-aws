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

const connectionName = "unobin-it-connection"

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
	out, err := eventbridge.NewFromConfig(cfg).DescribeConnection(ctx,
		&eventbridge.DescribeConnectionInput{Name: aws.String(connectionName)})
	if phase == "destroyed" {
		var missing *types.ResourceNotFoundException
		if !errors.As(err, &missing) {
			return fmt.Errorf("expected absent connection, got %v and %+v", err, out)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("describe connection: %w", err)
	}
	return verifyConnection(out, phase)
}

func verifyConnection(out *eventbridge.DescribeConnectionOutput, phase string) error {
	description, username := "initial connection", "dummy-initial"
	if phase == "updated" {
		description, username = "updated connection", "dummy-updated"
	} else if phase != "applied" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	if out == nil || aws.ToString(out.Name) != connectionName ||
		!strings.Contains(aws.ToString(out.ConnectionArn), ":connection/"+connectionName+"/") ||
		out.AuthorizationType != types.ConnectionAuthorizationTypeBasic ||
		aws.ToString(out.Description) != description || out.AuthParameters == nil ||
		out.AuthParameters.BasicAuthParameters == nil ||
		aws.ToString(out.AuthParameters.BasicAuthParameters.Username) != username ||
		aws.ToString(out.SecretArn) == "" {
		return fmt.Errorf("unexpected connection metadata")
	}
	return nil
}
