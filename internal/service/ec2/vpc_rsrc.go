package ec2

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/retry"
	"github.com/cloudboss/unobin-library-aws/internal/wait"
)

// VpcResource manages a VPC and its DNS and network usage attributes.
// Omitted hostnames and metrics remain unmanaged; DNS support defaults to true.
type VpcResource struct {
	// EnableDnsHostnames manages DNS hostnames when set; null leaves AWS unchanged.
	EnableDnsHostnames *bool `ub:"enable-dns-hostnames"`
	// EnableDnsSupport manages DNS resolution and defaults to true when omitted.
	EnableDnsSupport bool `ub:"enable-dns-support"`
	// EnableNetworkAddressUsageMetrics manages usage metrics when set; null leaves AWS unchanged.
	EnableNetworkAddressUsageMetrics *bool   `ub:"enable-network-address-usage-metrics"`
	CidrBlock                        *string `ub:"cidr-block"`
	InstanceTenancy                  *string `ub:"instance-tenancy"`
	AmazonProvidedIpv6CidrBlock      *bool   `ub:"amazon-provided-ipv6-cidr-block"`
	Ipv4IpamPoolId                   *string `ub:"ipv4-ipam-pool-id"`
	Ipv4NetmaskLength                *int64  `ub:"ipv4-netmask-length"`
	Ipv6CidrBlock                    *string `ub:"ipv6-cidr-block"`
	Ipv6CidrBlockNetworkBorderGroup  *string `ub:"ipv6-cidr-block-network-border-group"`
	Ipv6IpamPoolId                   *string `ub:"ipv6-ipam-pool-id"`
	Ipv6NetmaskLength                *int64  `ub:"ipv6-netmask-length"`
}

// VpcResourceOutput includes all three current AWS attribute values, including unmanaged ones.
type VpcResourceOutput struct {
	EnableDnsHostnames               bool   `ub:"enable-dns-hostnames"`
	EnableDnsSupport                 bool   `ub:"enable-dns-support"`
	EnableNetworkAddressUsageMetrics bool   `ub:"enable-network-address-usage-metrics"`
	VpcId                            string `ub:"vpc-id"`
	DhcpOptionsId                    string `ub:"dhcp-options-id"`
	OwnerId                          string `ub:"owner-id"`
}

func (r VpcResource) Defaults() []defaults.Default {
	return []defaults.Default{defaults.Value(r.EnableDnsSupport, true)}
}

func (r *VpcResource) SchemaVersion() int { return 1 }

func (r *VpcResource) ReplaceFields() []string {
	return []string{
		"cidr-block",
		"instance-tenancy",
		"amazon-provided-ipv6-cidr-block",
		"ipv4-ipam-pool-id",
		"ipv4-netmask-length",
		"ipv6-cidr-block",
		"ipv6-cidr-block-network-border-group",
		"ipv6-ipam-pool-id",
		"ipv6-netmask-length",
	}
}

// Constraints declares the cross-field rules the EC2 CreateVpc API
// enforces on its inputs. The IPv4 range comes from a CIDR block or an
// IPAM pool, never both. The IPv6 range comes from one of three sources
// that cannot mix: an Amazon-provided block, an explicit block from an
// IPAM pool, or a netmask length from an IPAM pool. A network border
// group only applies to an Amazon-provided block, and tenancy is one of
// the two values CreateVpc accepts.
func (r VpcResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.When(constraint.Present(r.InstanceTenancy)).
			Require(constraint.OneOf(r.InstanceTenancy, "default", "dedicated")).
			Message("instance-tenancy must be default or dedicated"),
		constraint.AtMostOneOf(r.CidrBlock, r.Ipv4NetmaskLength),
		constraint.RequiredWith(r.Ipv4NetmaskLength, r.Ipv4IpamPoolId),
		constraint.AtMostOneOf(r.Ipv6CidrBlock, r.Ipv6NetmaskLength),
		constraint.RequiredWith(r.Ipv6CidrBlock, r.Ipv6IpamPoolId),
		constraint.RequiredWith(r.Ipv6NetmaskLength, r.Ipv6IpamPoolId),
		constraint.When(constraint.IsTrue(r.AmazonProvidedIpv6CidrBlock)).
			Require(constraint.Absent(r.Ipv6CidrBlock), constraint.Absent(r.Ipv6IpamPoolId)).
			Message("amazon-provided-ipv6-cidr-block cannot combine with an explicit ipv6 block or pool"),
		constraint.When(constraint.Present(r.Ipv6CidrBlockNetworkBorderGroup)).
			Require(constraint.IsTrue(r.AmazonProvidedIpv6CidrBlock)).
			Message("ipv6-cidr-block-network-border-group requires amazon-provided-ipv6-cidr-block"),
	}
}

func (r *VpcResource) Create(
	ctx context.Context, cfg *awsCfg,
) (output *VpcResourceOutput, err error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	in := &ec2.CreateVpcInput{
		CidrBlock:                       r.CidrBlock,
		InstanceTenancy:                 ec2types.Tenancy(aws.ToString(r.InstanceTenancy)),
		AmazonProvidedIpv6CidrBlock:     r.AmazonProvidedIpv6CidrBlock,
		Ipv4IpamPoolId:                  r.Ipv4IpamPoolId,
		Ipv4NetmaskLength:               ptr.Int32(r.Ipv4NetmaskLength),
		Ipv6CidrBlock:                   r.Ipv6CidrBlock,
		Ipv6CidrBlockNetworkBorderGroup: r.Ipv6CidrBlockNetworkBorderGroup,
		Ipv6IpamPoolId:                  r.Ipv6IpamPoolId,
		Ipv6NetmaskLength:               ptr.Int32(r.Ipv6NetmaskLength),
	}
	resp, err := client.CreateVpc(ctx, in)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.Vpc == nil || aws.ToString(resp.Vpc.VpcId) == "" {
		return nil, errors.New("create VPC returned no VPC ID")
	}
	id := *resp.Vpc.VpcId
	defer func() {
		if err == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if cleanupErr := deleteVpc(cleanup, client, id); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("compensating delete VPC %s: %w", id, cleanupErr))
		}
	}()
	// A describe right after CreateVpc can answer InvalidVpcID.NotFound from a
	// lagging replica. The SDK's VpcAvailable waiter fails on the first
	// not-found rather than riding the window out, so poll through
	// internal/wait instead, treating not-found as not ready, until the VPC
	// reads as available.
	what := fmt.Sprintf("vpc %s to become available", id)
	err = wait.Until(ctx, what, func(ctx context.Context) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		vpc, err := describeVpc(ctx, client, id)
		if err != nil {
			if err == runtime.ErrNotFound {
				return false, nil
			}
			return false, err
		}
		return vpc.State == ec2types.VpcStateAvailable, nil
	}, wait.WithTimeout(5*time.Minute), wait.WithInterval(time.Second))
	if err != nil {
		return nil, err
	}
	c := newVpcAttributeClient(client)
	baseline := &VpcResourceOutput{EnableDnsSupport: true}
	if err := r.reconcileAttributes(ctx, c, id, baseline); err != nil {
		return nil, err
	}
	return c.read(ctx, id, true)
}

func (r *VpcResource) Read(
	ctx context.Context,
	cfg *awsCfg,
	recordedPrior runtime.Prior[VpcResource, *VpcResourceOutput, *awsCfg],
) (*VpcResourceOutput, error) {
	prior := recordedPrior.Outputs
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return newVpcAttributeClient(client).read(ctx, prior.VpcId, false)
}

func (r *VpcResource) Update(
	ctx context.Context, cfg *awsCfg, prior runtime.Prior[VpcResource, *VpcResourceOutput, *awsCfg],
) (*VpcResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	known := prior.Observed
	if known == nil {
		known = prior.Outputs
	}
	c := newVpcAttributeClient(client)
	if err := r.reconcileAttributes(ctx, c, prior.Outputs.VpcId, known); err != nil {
		return nil, err
	}
	return c.read(ctx, prior.Outputs.VpcId, false)
}

func (r *VpcResource) Delete(
	ctx context.Context, cfg *awsCfg,
	recordedPrior runtime.Prior[VpcResource, *VpcResourceOutput, *awsCfg],
) error {
	prior := recordedPrior.Outputs
	client, err := newClient(ctx, cfg)
	if err != nil {
		return err
	}
	return deleteVpc(ctx, client, prior.VpcId)
}

func deleteVpc(ctx context.Context, client *ec2.Client, id string) error {
	// A subnet, gateway, or network interface still in the VPC blocks the
	// delete; EC2 reports that as DependencyViolation, which clears once the
	// dependency is gone, so retry the delete through it. A VPC that is
	// already gone is a successful delete with nothing to do.
	err := retry.OnError(ctx, isDependencyViolation, func(ctx context.Context) error {
		_, err := client.DeleteVpc(ctx, &ec2.DeleteVpcInput{
			VpcId: aws.String(id),
		})
		return err
	}, retry.WithTimeout(15*time.Minute))
	if err != nil {
		if isNotFound(err, "InvalidVpcID.NotFound") {
			return nil
		}
		return fmt.Errorf("delete vpc: %w", err)
	}
	return nil
}

// describeVpc fetches the VPC with the given id. EC2 reports a missing VPC by
// service code on an HTTP 400, never a 404, so the not-found code maps to
// runtime.ErrNotFound; an empty result or an id mismatch means the same.
func describeVpc(ctx context.Context, client *ec2.Client, id string) (*ec2types.Vpc, error) {
	resp, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{
		VpcIds: []string{id},
	})
	if err != nil {
		if isNotFound(err, "InvalidVpcID.NotFound") {
			return nil, runtime.ErrNotFound
		}
		return nil, fmt.Errorf("describe vpcs: %w", err)
	}
	if len(resp.Vpcs) == 0 {
		return nil, runtime.ErrNotFound
	}
	vpc := resp.Vpcs[0]
	if aws.ToString(vpc.VpcId) != id {
		return nil, runtime.ErrNotFound
	}
	return &vpc, nil
}
