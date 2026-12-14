package main

import (
	"context"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/tests/integration/scenario"
)

var identities = []string{
	"unobin-ses-recipient@recipient.invalid", "unobin-ses-sender@sender.invalid",
}

type verificationClient interface {
	GetIdentityVerificationAttributes(context.Context, *ses.GetIdentityVerificationAttributesInput,
		...func(*ses.Options)) (*ses.GetIdentityVerificationAttributesOutput, error)
}

func main() {
	ctx := context.Background()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	directory := os.Getenv("VERIFY_BUILD_DIR")
	if directory == "" {
		return fmt.Errorf("VERIFY_BUILD_DIR is required")
	}
	phase := os.Getenv("VERIFY_PHASE")
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	factory := scenario.Factory{Dir: directory, Name: "ses-send-email"}
	current := func() (string, error) {
		snapshot, err := factory.CurrentSnapshot(ctx)
		if err != nil {
			return "", err
		}
		entry := snapshot.Find("action.send-email")
		if entry == nil {
			return "", nil
		}
		id, _ := entry.Outputs["message-id"].(string)
		return id, nil
	}
	id, err := current()
	if err != nil {
		return err
	}
	initialPath := filepath.Join(directory, "initial-message-id")
	initial, err := os.ReadFile(initialPath)
	if err != nil && phase == "updated" {
		return err
	}
	unchanged := func() (string, error) {
		configuration := "config.ub"
		if phase == "updated" {
			configuration = "update/config.ub"
		}
		planPath := filepath.Join(directory, "verify.plan")
		plan, err := factory.PlanAndOpen(ctx, configuration, planPath)
		if err != nil {
			return "", fmt.Errorf("verify managed send plan: %w", err)
		}
		if err := checkPlan(plan, id); err != nil {
			return "", err
		}
		if err := factory.Apply(ctx, planPath); err != nil {
			return "", fmt.Errorf("verify managed send plan: %w", err)
		}
		return current()
	}
	if err := verifyPhase(
		ctx, phase, ses.NewFromConfig(cfg), id, string(initial), unchanged,
	); err != nil {
		return err
	}
	if phase == "applied" {
		return os.WriteFile(initialPath, []byte(id), 0o600)
	}
	return nil
}

func verifyPhase(ctx context.Context, phase string, client verificationClient,
	id, initial string, unchanged func() (string, error),
) error {
	if phase != "applied" && phase != "updated" && phase != "destroyed" {
		return fmt.Errorf("unexpected phase %q", phase)
	}
	out, err := client.GetIdentityVerificationAttributes(ctx,
		&ses.GetIdentityVerificationAttributesInput{Identities: identities})
	if err != nil {
		return fmt.Errorf("read managed send prerequisites: %w", err)
	}
	var got []string
	if out != nil {
		got = slices.Sorted(maps.Keys(out.VerificationAttributes))
	}
	var want []string
	if phase != "destroyed" {
		want = identities
	}
	if !slices.Equal(want, got) {
		return fmt.Errorf("managed send identities = %v, want %v", got, want)
	}
	if phase == "destroyed" {
		if id != "" {
			return fmt.Errorf("destroyed action still has message-id %q", id)
		}
		return nil
	}
	if id == "" {
		return fmt.Errorf("SES accepted no message identifier")
	}
	if phase == "updated" && (initial == "" || initial == id) {
		return fmt.Errorf("updated trigger did not produce a new accepted message")
	}
	reused, err := unchanged()
	if err != nil {
		return err
	}
	if reused != id {
		return fmt.Errorf("skip changed message-id from %q to %q", id, reused)
	}
	return nil
}

func checkPlan(plan *runtime.PlanFile, id string) error {
	got := map[string]runtime.Decision{}
	for _, step := range plan.Steps {
		if step.Kind == runtime.NodeAction || step.Kind == runtime.NodeResource {
			got[step.Address] = step.Decision
			if step.Address == "action.send-email" && step.PriorOutputs["message-id"] != id {
				return fmt.Errorf("saved action output differs from accepted message")
			}
		}
	}
	want := map[string]runtime.Decision{
		"resource.sender": runtime.DecisionNoOp, "resource.recipient": runtime.DecisionNoOp,
		"action.send-email": runtime.DecisionSkip,
	}
	if !maps.Equal(want, got) {
		return fmt.Errorf("unchanged decisions = %v, want %v", got, want)
	}
	return nil
}
