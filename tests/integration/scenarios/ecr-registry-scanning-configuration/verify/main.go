package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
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
	out, err := ecr.NewFromConfig(cfg).GetRegistryScanningConfiguration(ctx,
		&ecr.GetRegistryScanningConfigurationInput{})
	if err != nil {
		return fmt.Errorf("get registry scanning configuration: %w", err)
	}
	want := &types.RegistryScanningConfiguration{ScanType: "BASIC"}
	switch phase {
	case "applied":
		want.ScanType = "ENHANCED"
		want.Rules = []types.RegistryScanningRule{{ScanFrequency: "CONTINUOUS_SCAN",
			RepositoryFilters: []types.ScanningRepositoryFilter{{Filter: aws.String("unobin-*"),
				FilterType: "WILDCARD"}}}}
	case "updated", "destroyed":
	default:
		return fmt.Errorf("unknown phase %q", phase)
	}
	if out == nil || aws.ToString(out.RegistryId) == "" || out.ScanningConfiguration == nil {
		return fmt.Errorf("missing registry scanning configuration: %+v", out)
	}
	if len(out.ScanningConfiguration.Rules) == 0 {
		out.ScanningConfiguration.Rules = nil
	}
	if !reflect.DeepEqual(want, out.ScanningConfiguration) {
		return fmt.Errorf("unexpected scanning configuration: %+v", out.ScanningConfiguration)
	}
	if phase == "destroyed" {
		return nil
	}

	return verifyNoOp(ctx, phase)
}

func verifyNoOp(ctx context.Context, phase string) error {
	buildDir := os.Getenv("VERIFY_BUILD_DIR")
	if buildDir == "" {
		return fmt.Errorf("VERIFY_BUILD_DIR is required")
	}
	configPath := "config.ub"
	if phase == "updated" {
		configPath = "update/config.ub"
	}
	command := exec.CommandContext(ctx, filepath.Join(buildDir, "ecr-registry-scanning-configuration"),
		"plan", "-c", configPath, "-o", "noop.json")
	command.Dir = buildDir
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("plan unchanged configuration: %w\n%s", err, output)
	}
	return checkNoOpPlan(filepath.Join(buildDir, "noop.json"))
}

func checkNoOpPlan(path string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read unchanged plan: %w", err)
	}
	plan, err := runtime.OpenPlan(body, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	if err != nil {
		return fmt.Errorf("open unchanged plan: %w", err)
	}
	found := false
	for _, step := range plan.Steps {
		if step.Kind != runtime.NodeResource {
			continue
		}
		if step.Address != "resource.scanning" {
			return fmt.Errorf("unexpected resource %q in unchanged plan", step.Address)
		}
		if found {
			return fmt.Errorf("duplicate resource.scanning in unchanged plan")
		}
		found = true
		if step.Decision != runtime.DecisionNoOp {
			return fmt.Errorf("resource.scanning decision = %s, want no-op", step.Decision)
		}
	}
	if !found {
		return fmt.Errorf("missing resource.scanning in unchanged plan")
	}
	return nil
}
