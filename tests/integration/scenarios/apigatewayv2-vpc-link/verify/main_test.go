package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyNetworkAbsent(t *testing.T) {
	ids := identities{Vpc: "vpc-owned", Group: "sg-owned", Subnets: []string{"subnet-a", "subnet-b"}}
	wantCalls := []any{
		&ec2.DescribeVpcsInput{VpcIds: []string{ids.Vpc}},
		&ec2.DescribeSecurityGroupsInput{GroupIds: []string{ids.Group}},
		&ec2.DescribeSubnetsInput{SubnetIds: []string{ids.Subnets[0]}},
		&ec2.DescribeSubnetsInput{SubnetIds: []string{ids.Subnets[1]}},
	}
	resources := []struct {
		id, code string
		empty    any
		live     any
	}{
		{ids.Vpc, "InvalidVpcID.NotFound", &ec2.DescribeVpcsOutput{},
			&ec2.DescribeVpcsOutput{Vpcs: []ec2types.Vpc{{VpcId: aws.String(ids.Vpc)}}}},
		{ids.Group, "InvalidGroup.NotFound", &ec2.DescribeSecurityGroupsOutput{},
			&ec2.DescribeSecurityGroupsOutput{SecurityGroups: []ec2types.SecurityGroup{
				{GroupId: aws.String(ids.Group)},
			}}},
		{ids.Subnets[0], "InvalidSubnetID.NotFound", &ec2.DescribeSubnetsOutput{},
			&ec2.DescribeSubnetsOutput{Subnets: []ec2types.Subnet{
				{SubnetId: aws.String(ids.Subnets[0])},
			}}},
		{ids.Subnets[1], "InvalidSubnetID.NotFound", &ec2.DescribeSubnetsOutput{},
			&ec2.DescribeSubnetsOutput{Subnets: []ec2types.Subnet{
				{SubnetId: aws.String(ids.Subnets[1])},
			}}},
	}
	for index, resource := range resources {
		for _, test := range []struct {
			name   string
			output any
			err    error
			fails  bool
		}{
			{name: "empty", output: resource.empty},
			{name: "not found", err: &smithy.GenericAPIError{Code: resource.code}},
			{name: "wrapped not found", err: fmt.Errorf("describe: %w",
				&smithy.GenericAPIError{Code: resource.code})},
			{name: "live", output: resource.live, fails: true},
			{name: "nil response", fails: true},
			{name: "permission denied", output: resource.empty,
				err: &smithy.GenericAPIError{Code: "UnauthorizedOperation"}, fails: true},
			{name: "wrong not found code",
				err: &smithy.GenericAPIError{Code: "InvalidInstanceID.NotFound"}, fails: true},
			{name: "transport failure", err: errors.New("connection failed"), fails: true},
		} {
			t.Run(resource.id+"/"+test.name, func(t *testing.T) {
				client := &networkStub{results: map[string]networkResult{}}
				for _, other := range resources {
					client.results[other.id] = networkResult{
						err: &smithy.GenericAPIError{Code: other.code},
					}
				}
				client.results[resource.id] = networkResult{output: test.output, err: test.err}
				err := verifyNetworkAbsent(t.Context(), client, ids)
				if test.fails {
					require.Error(t, err)
					if test.err != nil {
						assert.ErrorContains(t, err, test.err.Error())
					}
					assert.Equal(t, wantCalls[:index+1], client.calls)
				} else {
					require.NoError(t, err)
					assert.Equal(t, wantCalls, client.calls)
				}
			})
		}
	}
	t.Run("all empty", func(t *testing.T) {
		client := &networkStub{results: map[string]networkResult{}}
		for _, resource := range resources {
			client.results[resource.id] = networkResult{output: resource.empty}
		}
		require.NoError(t, verifyNetworkAbsent(t.Context(), client, ids))
		assert.Equal(t, wantCalls, client.calls)
	})
}

type networkResult struct {
	output any
	err    error
}

type networkStub struct {
	results map[string]networkResult
	calls   []any
}

func (s *networkStub) DescribeVpcs(
	_ context.Context, input *ec2.DescribeVpcsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeVpcsOutput, error) {
	s.calls = append(s.calls, input)
	result := s.results[input.VpcIds[0]]
	out, _ := result.output.(*ec2.DescribeVpcsOutput)
	return out, result.err
}

func (s *networkStub) DescribeSecurityGroups(
	_ context.Context, input *ec2.DescribeSecurityGroupsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeSecurityGroupsOutput, error) {
	s.calls = append(s.calls, input)
	result := s.results[input.GroupIds[0]]
	out, _ := result.output.(*ec2.DescribeSecurityGroupsOutput)
	return out, result.err
}

func (s *networkStub) DescribeSubnets(
	_ context.Context, input *ec2.DescribeSubnetsInput, _ ...func(*ec2.Options),
) (*ec2.DescribeSubnetsOutput, error) {
	s.calls = append(s.calls, input)
	result := s.results[input.SubnetIds[0]]
	out, _ := result.output.(*ec2.DescribeSubnetsOutput)
	return out, result.err
}
