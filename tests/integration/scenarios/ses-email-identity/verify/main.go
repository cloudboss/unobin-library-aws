package main

import (
	"context"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/tests/integration/scenario"
)

const initialEmail = "unobin-ses-initial@example.test"
const replacementEmail = "unobin-ses-replacement@example.test"

type identityClient interface {
	GetIdentityVerificationAttributes(context.Context, *ses.GetIdentityVerificationAttributesInput,
		...func(*ses.Options)) (*ses.GetIdentityVerificationAttributesOutput, error)
	DeleteIdentity(context.Context, *ses.DeleteIdentityInput,
		...func(*ses.Options)) (*ses.DeleteIdentityOutput, error)
}

type planRunner func(string, runtime.Decision, bool) error

func main() {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatal(err)
	}
	directory := os.Getenv("VERIFY_BUILD_DIR")
	if directory == "" {
		log.Fatal("VERIFY_BUILD_DIR is required")
	}
	factory := scenario.Factory{Dir: directory, Name: "ses-email-identity"}
	run := func(configuration string, decision runtime.Decision, apply bool) error {
		planPath := filepath.Join(directory, "verify.plan")
		if err := factory.Plan(ctx, configuration, planPath); err != nil {
			return fmt.Errorf("plan managed identity: %w", err)
		}
		if err := checkPlan(ctx, planPath, decision); err != nil {
			return err
		}
		if apply {
			if err := factory.Apply(ctx, planPath); err != nil {
				return fmt.Errorf("apply managed identity: %w", err)
			}
		}
		return nil
	}
	if err := verifyScenario(ctx, os.Getenv("VERIFY_PHASE"), ses.NewFromConfig(cfg), run); err != nil {
		log.Fatal(err)
	}
}

func verifyScenario(ctx context.Context, phase string, client identityClient,
	run planRunner,
) error {
	var want []string
	switch phase {
	case "applied":
		want = []string{initialEmail}
	case "updated":
		want = []string{replacementEmail}
	case "destroyed":
	default:
		return fmt.Errorf("unknown verification phase %q", phase)
	}
	read := func() error {
		out, err := client.GetIdentityVerificationAttributes(ctx,
			&ses.GetIdentityVerificationAttributesInput{
				Identities: []string{initialEmail, replacementEmail},
			})
		if err != nil {
			return fmt.Errorf("get managed email identities: %w", err)
		}
		var got []string
		if out != nil {
			got = slices.Sorted(maps.Keys(out.VerificationAttributes))
		}
		if !slices.Equal(want, got) {
			return fmt.Errorf("managed identities = %v, want %v", got, want)
		}
		return nil
	}
	if err := read(); err != nil {
		return err
	}
	if phase == "destroyed" {
		return nil
	}
	configuration := "config.ub"
	if phase == "updated" {
		configuration = "update/config.ub"
	}
	if err := run(configuration, runtime.DecisionNoOp, true); err != nil {
		return err
	}
	if phase == "updated" {
		return nil
	}
	if _, err := client.DeleteIdentity(ctx,
		&ses.DeleteIdentityInput{Identity: aws.String(initialEmail)}); err != nil {
		return fmt.Errorf("remove managed identity to test recovery: %w", err)
	}
	if err := run(configuration, runtime.DecisionCreate, true); err != nil {
		return err
	}
	return read()
}

func checkPlan(ctx context.Context, path string, decision runtime.Decision) error {
	plan, err := scenario.OpenPlanFile(ctx, path)
	if err != nil {
		return err
	}
	found := false
	for _, step := range plan.Steps {
		if step.Kind != runtime.NodeResource {
			continue
		}
		if found || step.Address != "resource.identity" || step.Decision != decision {
			return fmt.Errorf("unexpected identity step: %s %s", step.Address, step.Decision)
		}
		found = true
	}
	if !found {
		return fmt.Errorf("missing resource.identity")
	}
	return nil
}
