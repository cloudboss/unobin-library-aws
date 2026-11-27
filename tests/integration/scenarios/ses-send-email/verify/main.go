package main

import (
	"context"
	"fmt"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/state/local"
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
	store, err := local.NewStore(filepath.Join(directory, ".unobin", "state"),
		"ses-send-email", "config", encrypters.Noop{})
	if err != nil {
		return err
	}
	current := func() (string, error) {
		snapshot, err := store.Current()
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
		command := func(args ...string) error {
			cmd := exec.CommandContext(ctx, filepath.Join(directory, "ses-send-email"), args...)
			cmd.Dir = directory
			if output, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("verify managed send plan: %w\n%s", err, output)
			}
			return nil
		}
		if err := command("plan", "-c", configuration, "-o", planPath); err != nil {
			return "", err
		}
		body, err := os.ReadFile(planPath)
		if err != nil {
			return "", err
		}
		plan, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
			return encrypters.Noop{}, nil
		})
		if err != nil {
			return "", err
		}
		if err := checkPlan(plan, id); err != nil {
			return "", err
		}
		if err := command("apply", planPath); err != nil {
			return "", err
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
