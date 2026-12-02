package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsarn "github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/config"
	eks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	awspolicy "github.com/hashicorp/awspolicyequivalence"
)

const cluster = "unobin-it-eks-pod-id"

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatalf("verify EKS Pod Identity association: %v", err)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("load AWS configuration: %w", err)
	}
	client := eks.NewFromConfig(cfg)
	build, phase := os.Getenv("VERIFY_BUILD_DIR"), os.Getenv("VERIFY_PHASE")
	if phase != "applied" && phase != "updated" && phase != "destroyed" {
		return fmt.Errorf("unexpected VERIFY_PHASE %q", phase)
	}
	var snapshot *state.Snapshot
	if phase != "destroyed" {
		store, err := local.NewStore(filepath.Join(build, ".unobin", "state"),
			"eks-pod-identity-association", "config", encrypters.Noop{})
		if err != nil {
			return err
		}
		snapshot, err = store.Current()
		if err != nil {
			return err
		}
	}
	for _, name := range []struct{ account, resource, file string }{
		{"workload", "association", "pod-identity-association-id"},
		{"restricted", "restricted-association", "restricted-pod-identity-association-id"},
	} {
		path := filepath.Join(build, name.file)
		var id string
		if phase == "applied" {
			list, err := client.ListPodIdentityAssociations(ctx, &eks.ListPodIdentityAssociationsInput{
				ClusterName: aws.String(cluster), Namespace: aws.String("unobin"),
				ServiceAccount: aws.String(name.account),
			})
			if err != nil {
				return err
			}
			if len(list.Associations) != 1 {
				return fmt.Errorf("expected one %s association, got %+v", name.account, list.Associations)
			}
			id = aws.ToString(list.Associations[0].AssociationId)
			if id == "" {
				return errors.New("association has no ID")
			}
			if err := os.WriteFile(path, []byte(id), 0o600); err != nil {
				return err
			}
		} else {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			id = string(data)
		}
		response, err := client.DescribePodIdentityAssociation(ctx,
			&eks.DescribePodIdentityAssociationInput{
				ClusterName: aws.String(cluster), AssociationId: aws.String(id),
			})
		if phase == "destroyed" {
			var missing *ekstypes.ResourceNotFoundException
			if errors.As(err, &missing) {
				continue
			}
			if err == nil {
				return fmt.Errorf("association %s still exists", id)
			}
		}
		if err != nil {
			return err
		}
		entry := snapshot.Find("resource." + name.resource)
		if entry == nil {
			return fmt.Errorf("state has no %s", name.resource)
		}
		if err := verifyConfiguredAssociation(response.Association, id,
			entry.Inputs, entry.Outputs); err != nil {
			return err
		}
	}
	return nil
}

func verifyConfiguredAssociation(
	association *ekstypes.PodIdentityAssociation, id string, inputs, outputs map[string]any,
) error {
	if association == nil {
		return errors.New("describe returned no association")
	}
	arn, err := awsarn.Parse(aws.ToString(association.AssociationArn))
	if err != nil {
		return fmt.Errorf("parse association ARN: %w", err)
	}
	if aws.ToString(association.AssociationId) != id ||
		arn.Resource != "podidentityassociation/"+cluster+"/"+id ||
		outputs["association-id"] != id || outputs["association-arn"] != arn.String() {
		return errors.New("association identity changed or differs from state")
	}
	for field, actual := range map[string]string{
		"cluster-name":    aws.ToString(association.ClusterName),
		"namespace":       aws.ToString(association.Namespace),
		"service-account": aws.ToString(association.ServiceAccount),
		"role-arn":        aws.ToString(association.RoleArn),
		"target-role-arn": aws.ToString(association.TargetRoleArn),
	} {
		want, _ := inputs[field].(string)
		if actual != want {
			return fmt.Errorf("association %s is %q, want %q", field, actual, want)
		}
	}
	disabled, _ := inputs["disable-session-tags"].(bool)
	if aws.ToBool(association.DisableSessionTags) != disabled {
		return errors.New("association session-tag setting differs")
	}
	if policy, ok := inputs["policy"].(string); ok {
		equal, err := awspolicy.PoliciesAreEquivalent(policy, aws.ToString(association.Policy))
		if err != nil || !equal {
			return errors.New("association policy differs from configured policy")
		}
		observed, ok := outputs["policy"].(string)
		equal, err = awspolicy.PoliciesAreEquivalent(observed, aws.ToString(association.Policy))
		if !ok || err != nil || !equal {
			return errors.New("output policy differs from cloud policy")
		}
	}
	if config, ok := inputs["workload-identity-config"].(map[string]any); ok {
		if association.WorkloadIdentityConfig == nil {
			return errors.New("association workload identity configuration is absent")
		}
		remote := association.WorkloadIdentityConfig
		observed, _ := outputs["workload-identity-config"].(map[string]any)
		for field, actual := range map[string]any{"enabled": aws.ToBool(remote.Enabled),
			"provider-arn": aws.ToString(remote.ProviderArn),
			"template-arn": aws.ToString(remote.TemplateArn)} {
			if want, managed := config[field]; managed && want != nil &&
				(!reflect.DeepEqual(want, actual) || !reflect.DeepEqual(want, observed[field])) {
				return fmt.Errorf("workload identity %s differs from configured or saved value", field)
			}
		}
	}
	return verifyAssociationTags(association.Tags, inputs["tags"])
}

func verifyAssociationTags(remote map[string]string, desired any) error {
	actual := maps.Clone(remote)
	for key := range actual {
		if strings.HasPrefix(key, "aws:") {
			delete(actual, key)
		}
	}
	want := map[string]string{}
	configured, _ := desired.(map[string]any)
	for key, value := range configured {
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("configured tag %s is not a string", key)
		}
		want[key] = text
	}
	if !maps.Equal(want, actual) {
		return fmt.Errorf("association tags differ: got %v, want %v", actual, want)
	}
	return nil
}
