package ec2

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

type vpcAttributeClient struct {
	ec2     *ec2.Client
	now     func() time.Time
	sleep   func(context.Context, time.Duration) error
	timeout time.Duration
}

func newVpcAttributeClient(client *ec2.Client) *vpcAttributeClient {
	return &vpcAttributeClient{ec2: client, now: time.Now, sleep: vpcAttributeSleep,
		timeout: 5 * time.Minute}
}

func vpcAttributeSleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *vpcAttributeClient) retry(
	ctx context.Context, retryable func(error) bool, operation func() error,
) error {
	deadline := c.now().Add(c.timeout)
	delay := 500 * time.Millisecond
	grace := true
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := operation()
		if err == nil || !retryable(err) {
			return err
		}
		if !c.now().Before(deadline) {
			if !grace {
				return err
			}
			grace = false
		}
		if err := c.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(2*delay, 10*time.Second)
	}
}

type vpcAttributeEmptyResult struct {
	id        string
	attribute ec2types.VpcAttributeName
}

func (e *vpcAttributeEmptyResult) Error() string {
	return fmt.Sprintf("VPC %s attribute %s returned an empty result", e.id, e.attribute)
}

func (c *vpcAttributeClient) attribute(
	ctx context.Context, id string, attribute ec2types.VpcAttributeName,
) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	resp, err := c.ec2.DescribeVpcAttribute(ctx, &ec2.DescribeVpcAttributeInput{
		VpcId: aws.String(id), Attribute: attribute,
	})
	if err != nil {
		return false, fmt.Errorf("read VPC %s attribute %s: %w", id, attribute, err)
	}
	var value *ec2types.AttributeBooleanValue
	if resp != nil {
		switch attribute {
		case ec2types.VpcAttributeNameEnableDnsHostnames:
			value = resp.EnableDnsHostnames
		case ec2types.VpcAttributeNameEnableDnsSupport:
			value = resp.EnableDnsSupport
		case ec2types.VpcAttributeNameEnableNetworkAddressUsageMetrics:
			value = resp.EnableNetworkAddressUsageMetrics
		}
	}
	if value == nil {
		return false, &vpcAttributeEmptyResult{id, attribute}
	}
	return aws.ToBool(value.Value), nil
}

func (c *vpcAttributeClient) modify(
	ctx context.Context, id string, attribute ec2types.VpcAttributeName, wanted bool,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	input := &ec2.ModifyVpcAttributeInput{VpcId: aws.String(id)}
	value := &ec2types.AttributeBooleanValue{Value: aws.Bool(wanted)}
	switch attribute {
	case ec2types.VpcAttributeNameEnableDnsHostnames:
		input.EnableDnsHostnames = value
	case ec2types.VpcAttributeNameEnableDnsSupport:
		input.EnableDnsSupport = value
	case ec2types.VpcAttributeNameEnableNetworkAddressUsageMetrics:
		input.EnableNetworkAddressUsageMetrics = value
	}
	if _, err := c.ec2.ModifyVpcAttribute(ctx, input); err != nil {
		return fmt.Errorf("modify VPC %s attribute %s: %w", id, attribute, err)
	}
	var mismatch error
	return c.retry(ctx, func(err error) bool { return err == mismatch }, func() error {
		observed, err := c.attribute(ctx, id, attribute)
		if err != nil {
			return err
		}
		if observed == wanted {
			return nil
		}
		mismatch = fmt.Errorf("VPC %s attribute %s propagation: observed %t, wanted %t",
			id, attribute, observed, wanted)
		return mismatch
	})
}

func (r *VpcResource) reconcileAttributes(
	ctx context.Context, c *vpcAttributeClient, id string, known *VpcResourceOutput,
) error {
	for _, item := range []struct {
		attribute ec2types.VpcAttributeName
		wanted    *bool
		observed  bool
	}{
		{ec2types.VpcAttributeNameEnableDnsHostnames, r.EnableDnsHostnames, known.EnableDnsHostnames},
		{ec2types.VpcAttributeNameEnableDnsSupport, &r.EnableDnsSupport, known.EnableDnsSupport},
		{ec2types.VpcAttributeNameEnableNetworkAddressUsageMetrics,
			r.EnableNetworkAddressUsageMetrics, known.EnableNetworkAddressUsageMetrics},
	} {
		if item.wanted == nil || *item.wanted == item.observed {
			continue
		}
		if err := c.modify(ctx, id, item.attribute, *item.wanted); err != nil {
			return err
		}
	}
	return nil
}

func (c *vpcAttributeClient) read(
	ctx context.Context, id string, newResource bool,
) (*VpcResourceOutput, error) {
	vpc, err := describeVpc(ctx, c.ec2, id)
	if err != nil {
		return nil, err
	}
	out := &VpcResourceOutput{VpcId: aws.ToString(vpc.VpcId),
		DhcpOptionsId: aws.ToString(vpc.DhcpOptionsId), OwnerId: aws.ToString(vpc.OwnerId)}
	for _, item := range []struct {
		name   ec2types.VpcAttributeName
		output *bool
	}{
		{ec2types.VpcAttributeNameEnableDnsHostnames, &out.EnableDnsHostnames},
		{ec2types.VpcAttributeNameEnableDnsSupport, &out.EnableDnsSupport},
		{ec2types.VpcAttributeNameEnableNetworkAddressUsageMetrics,
			&out.EnableNetworkAddressUsageMetrics},
	} {
		read := func() error {
			value, err := c.attribute(ctx, id, item.name)
			if err == nil {
				*item.output = value
			}
			return err
		}
		if newResource {
			err = c.retry(ctx, vpcAttributeReadRetryable, read)
		} else {
			err = read()
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func vpcAttributeReadRetryable(err error) bool {
	var empty *vpcAttributeEmptyResult
	return errors.As(err, &empty) || isNotFound(err, "InvalidVpcID.NotFound")
}
