package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/eks"
)

func main() {
	if err := verify(); err != nil {
		log.Fatal(err)
	}
}

func verify() error {
	build, phase := os.Getenv("VERIFY_BUILD_DIR"), os.Getenv("VERIFY_PHASE")
	if phase != "applied" && phase != "updated" && phase != "destroyed" {
		return fmt.Errorf("unexpected phase %q", phase)
	}
	store, err := local.NewStore(filepath.Join(build, ".unobin", "state"),
		"eks-cluster-auth", "config", encrypters.Noop{})
	if err != nil {
		return err
	}
	snapshot, err := store.Current()
	if err != nil {
		return err
	}
	entry := snapshot.Find("data-source.auth")
	if entry != nil {
		return errors.New("temporary data-source state was saved")
	}
	encodedSnapshot, err := state.EncodeSnapshot(snapshot)
	if err != nil {
		return err
	}
	if strings.Contains(string(encodedSnapshot), "k8s-aws-v1.") {
		return errors.New("token was saved in state")
	}
	if phase == "destroyed" {
		return nil
	}
	endpoint := os.Getenv("AWS_ENDPOINT_URL_STS")
	if endpoint == "" {
		endpoint = os.Getenv("AWS_ENDPOINT_URL")
	}
	lookup := svc.ClusterAuthDataSource{Name: "unobin-nonexistent-cluster"}
	out, err := lookup.Read(context.Background(), &awscfg.Configuration{
		Region: aws.String(os.Getenv("AWS_REGION")), EndpointURL: aws.String(endpoint),
	})
	if err != nil {
		return err
	}
	token := out.Token
	if !strings.HasPrefix(token, "k8s-aws-v1.") {
		return errors.New("token prefix differs")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, "k8s-aws-v1."))
	if err != nil {
		return err
	}
	signed, err := url.Parse(string(decoded))
	if err != nil {
		return err
	}
	if signed.Query().Get("X-Amz-Expires") != "0" ||
		signed.Query().Get("X-Amz-SignedHeaders") != "host;x-k8s-aws-id" ||
		signed.Query().Get("Action") != "GetCallerIdentity" {
		return errors.New("signed request differs")
	}
	if endpoint != "" {
		expected, err := url.Parse(endpoint)
		if err != nil {
			return err
		}
		if signed.Host != expected.Host {
			return errors.New("STS endpoint differs")
		}
	}
	planName := "plan.json"
	if phase == "updated" {
		planName = "plan-update.json"
	}
	encoded, err := os.ReadFile(filepath.Join(build, planName))
	if err != nil {
		return err
	}
	plan, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	if err != nil {
		return err
	}
	for _, step := range plan.Steps {
		if step.Address == "data-source.auth" && step.Decision == runtime.DecisionRead &&
			step.Nonpersistent && step.ObservedOutputs == nil {
			fmt.Println("ok: locally signed token; temporary data source omitted from plan and state")
			return nil
		}
	}
	return errors.New("token generation was not scheduled")
}
