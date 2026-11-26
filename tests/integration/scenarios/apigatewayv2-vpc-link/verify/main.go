package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/smithy-go"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/state/local"
)

type identities struct {
	Mutable        string
	Replacement    string
	OldReplacement string
	Vpc            string
	Subnets        []string
	Group          string
}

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
	client := apigatewayv2.NewFromConfig(cfg)
	compute := ec2.NewFromConfig(cfg)
	build, phase := os.Getenv("VERIFY_BUILD_DIR"), os.Getenv("VERIFY_PHASE")
	path := filepath.Join(build, "vpc-link-identities.json")
	var saved identities
	if phase != "applied" {
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(body, &saved); err != nil {
			return err
		}
	}
	if phase == "destroyed" {
		for _, id := range []string{saved.Mutable, saved.Replacement, saved.OldReplacement} {
			if err := verifyAbsent(ctx, client, id); err != nil {
				return err
			}
		}
		return verifyNetworkAbsent(ctx, compute, saved)
	}
	if phase != "applied" && phase != "updated" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	store, err := local.NewStore(filepath.Join(build, ".unobin", "state"),
		"apigatewayv2-vpc-link", "config", encrypters.Noop{})
	if err != nil {
		return err
	}
	snapshot, err := store.Current()
	if err != nil {
		return err
	}
	value := func(address, field string) (string, error) {
		entry := snapshot.Find("resource." + address)
		if entry == nil {
			return "", fmt.Errorf("missing managed resource %s", address)
		}
		value, ok := entry.Outputs[field].(string)
		if !ok || value == "" {
			return "", fmt.Errorf("missing %s.%s", address, field)
		}
		return value, nil
	}
	var current identities
	current.Mutable, err = value("mutable", "vpc-link-id")
	if err != nil {
		return err
	}
	current.Replacement, err = value("replacement", "vpc-link-id")
	if err != nil {
		return err
	}
	current.Vpc, err = value("vpc", "vpc-id")
	if err != nil {
		return err
	}
	current.Group, err = value("group", "id")
	if err != nil {
		return err
	}
	for _, name := range []string{"first", "second"} {
		id, err := value(name, "id")
		if err != nil {
			return err
		}
		current.Subnets = append(current.Subnets, id)
	}
	name := "unobin-vpc-link-it"
	tags := map[string]string{"remove": "old", "pass": "initial"}
	replacementSubnet := current.Subnets[0]
	if phase == "updated" {
		if current.Mutable != saved.Mutable || current.Replacement == saved.Replacement {
			return fmt.Errorf("unexpected update identities: before %+v, after %+v", saved, current)
		}
		if err := verifyAbsent(ctx, client, saved.Replacement); err != nil {
			return err
		}
		current.OldReplacement = saved.Replacement
		name, tags = "unobin-vpc-link-updated-it", map[string]string{"empty": "", "pass": "updated"}
		replacementSubnet = current.Subnets[1]
	}
	for _, test := range []struct {
		resource, id, name, subnet string
		tags                       map[string]string
	}{
		{"mutable", current.Mutable, name, current.Subnets[0], tags},
		{"replacement", current.Replacement, "unobin-vpc-link-replacement-it", replacementSubnet, nil},
	} {
		out, err := client.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: &test.id})
		if err != nil {
			return err
		}
		if aws.ToString(out.VpcLinkId) != test.id || aws.ToString(out.Name) != test.name ||
			out.VpcLinkStatus != types.VpcLinkStatusAvailable ||
			!slices.Equal(out.SubnetIds, []string{test.subnet}) ||
			!slices.Equal(out.SecurityGroupIds, []string{current.Group}) ||
			!maps.Equal(out.Tags, test.tags) {
			return fmt.Errorf("unexpected remote %s: %+v", test.resource, out)
		}
		entry := snapshot.Find("resource." + test.resource)
		arn, _ := entry.Outputs["arn"].(string)
		if !strings.HasSuffix(arn, ":apigateway:"+cfg.Region+"::/vpclinks/"+test.id) ||
			entry.Outputs["name"] != test.name {
			return fmt.Errorf("unexpected managed outputs for %s: %v", test.resource, entry.Outputs)
		}
		groups, groupsOK := entry.Outputs["security-group-ids"].([]any)
		subnets, subnetsOK := entry.Outputs["subnet-ids"].([]any)
		if !groupsOK || !subnetsOK || !slices.Equal(groups, []any{current.Group}) ||
			!slices.Equal(subnets, []any{test.subnet}) {
			return fmt.Errorf("unexpected managed network groups=%v subnets=%v", groups, subnets)
		}
		managedTags, ok := entry.Outputs["tags"].(map[string]any)
		if !ok {
			return fmt.Errorf("invalid managed tags: %v", entry.Outputs["tags"])
		}
		wantTags := map[string]any{}
		for key, value := range test.tags {
			wantTags[key] = value
		}
		if !maps.Equal(managedTags, wantTags) {
			return fmt.Errorf("unexpected managed tags: %v", managedTags)
		}
	}
	body, err := json.Marshal(current)
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

func verifyAbsent(ctx context.Context, client *apigatewayv2.Client, id string) error {
	if id == "" {
		return nil
	}
	_, err := client.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: &id})
	var missing *types.NotFoundException
	if errors.As(err, &missing) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("VPC link %s remains", id)
}

type networkReader interface {
	DescribeVpcs(context.Context, *ec2.DescribeVpcsInput, ...func(*ec2.Options)) (
		*ec2.DescribeVpcsOutput, error,
	)
	DescribeSecurityGroups(context.Context, *ec2.DescribeSecurityGroupsInput, ...func(*ec2.Options)) (
		*ec2.DescribeSecurityGroupsOutput, error,
	)
	DescribeSubnets(context.Context, *ec2.DescribeSubnetsInput, ...func(*ec2.Options)) (
		*ec2.DescribeSubnetsOutput, error,
	)
}

func verifyNetworkAbsent(ctx context.Context, client networkReader, ids identities) error {
	checks := []struct {
		code string
		read func() (bool, error)
	}{
		{"InvalidVpcID.NotFound", func() (bool, error) {
			out, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{ids.Vpc}})
			return out != nil && len(out.Vpcs) == 0, err
		}},
		{"InvalidGroup.NotFound", func() (bool, error) {
			out, err := client.DescribeSecurityGroups(ctx,
				&ec2.DescribeSecurityGroupsInput{GroupIds: []string{ids.Group}})
			return out != nil && len(out.SecurityGroups) == 0, err
		}},
	}
	for _, id := range ids.Subnets {
		checks = append(checks, struct {
			code string
			read func() (bool, error)
		}{
			"InvalidSubnetID.NotFound", func() (bool, error) {
				out, err := client.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{SubnetIds: []string{id}})
				return out != nil && len(out.Subnets) == 0, err
			},
		})
	}
	for _, test := range checks {
		absent, err := test.read()
		if err == nil {
			if absent {
				continue
			}
			return fmt.Errorf("expected empty result or %s after network cleanup", test.code)
		}
		var apiError smithy.APIError
		if !errors.As(err, &apiError) || apiError.ErrorCode() != test.code {
			return fmt.Errorf("expected %s after network cleanup: %w", test.code, err)
		}
	}
	return nil
}
