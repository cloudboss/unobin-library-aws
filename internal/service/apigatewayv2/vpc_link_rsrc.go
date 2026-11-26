package apigatewayv2

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/tagsync"
)

type VpcLinkResource struct {
	Name             string             `ub:"name"`
	SecurityGroupIds []string           `ub:"security-group-ids"`
	SubnetIds        []string           `ub:"subnet-ids"`
	Tags             *map[string]string `ub:"tags"`
}

type VpcLinkResourceOutput struct {
	VpcLinkId        string            `ub:"vpc-link-id"`
	Arn              string            `ub:"arn"`
	Name             string            `ub:"name"`
	SecurityGroupIds []string          `ub:"security-group-ids"`
	SubnetIds        []string          `ub:"subnet-ids"`
	Tags             map[string]string `ub:"tags"`
}

type vpcLinkPrior = runtime.Prior[VpcLinkResource, *VpcLinkResourceOutput, *awsCfg]
type vpcLinkDefinition = runtime.ResourceDefinition[
	VpcLinkResource, *VpcLinkResourceOutput, *awsCfg,
]

func (r VpcLinkResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(
			constraint.AtLeast(constraint.ByteLength(r.Name), 1),
			constraint.AtMost(constraint.ByteLength(r.Name), 128),
		).Message("name must be 1 to 128 bytes"),
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.Name))).Message("name is required"),
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.SecurityGroupIds))).Message("security-group-ids is required"),
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.SubnetIds))).Message("subnet-ids is required"),
	}
}

func (*VpcLinkResource) ResourceDefinition() vpcLinkDefinition {
	groups := runtime.InputField(func(r *VpcLinkResource) *[]string { return &r.SecurityGroupIds })
	subnets := runtime.InputField(func(r *VpcLinkResource) *[]string { return &r.SubnetIds })
	return vpcLinkDefinition{
		SchemaVersion: 1,
		Equality: []runtime.InputEqualityRule[VpcLinkResource]{
			runtime.EqualBy(groups, vpcLinkSetsEqual),
			runtime.EqualBy(subnets, vpcLinkSetsEqual),
			runtime.EqualBy(runtime.InputField(func(r *VpcLinkResource) **map[string]string {
				return &r.Tags
			}), func(a, b *map[string]string) bool {
				return maps.Equal(domainNameUserTags(ptr.Value(a)), domainNameUserTags(ptr.Value(b)))
			}),
		},
		Replace: runtime.Replacement[VpcLinkResource, *VpcLinkResourceOutput, *awsCfg]{
			Fields: []runtime.AnyInputField[VpcLinkResource]{groups, subnets},
			Drift: []runtime.DriftRule[*VpcLinkResourceOutput]{
				runtime.ReplaceOnDrift(runtime.OutputField(func(r *VpcLinkResourceOutput) *[]string {
					return &r.SecurityGroupIds
				}), func(a, b []string) bool { return !vpcLinkSetsEqual(a, b) }),
				runtime.ReplaceOnDrift(runtime.OutputField(func(r *VpcLinkResourceOutput) *[]string {
					return &r.SubnetIds
				}), func(a, b []string) bool { return !vpcLinkSetsEqual(a, b) }),
			},
		},
		StableID: func(_ VpcLinkResource, out *VpcLinkResourceOutput) (string, error) {
			if out == nil || out.VpcLinkId == "" || out.Arn == "" {
				return "", errors.New("missing VPC link identity")
			}
			return out.Arn, nil
		},
	}
}

func (r *VpcLinkResource) Create(
	ctx context.Context, cfg *awsCfg,
) (*VpcLinkResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createVpcLink(ctx, client, client.Options().Region)
}

func (r *VpcLinkResource) Read(
	ctx context.Context, cfg *awsCfg, prior vpcLinkPrior,
) (*VpcLinkResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return readVpcLink(ctx, client, client.Options().Region, prior.Outputs.VpcLinkId)
}

func (r *VpcLinkResource) Update(
	ctx context.Context, cfg *awsCfg, prior vpcLinkPrior,
) (*VpcLinkResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.updateVpcLink(ctx, client, client.Options().Region, prior)
}

func (*VpcLinkResource) Delete(ctx context.Context, cfg *awsCfg, prior vpcLinkPrior) error {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return err
	}
	return deleteVpcLink(ctx, client, prior.Outputs.VpcLinkId)
}

func (r *VpcLinkResource) prepareVpcLinkRequest() *apigatewayv2.CreateVpcLinkInput {
	empty := func(value string) bool { return value == "" }
	return &apigatewayv2.CreateVpcLinkInput{
		Name:             aws.String(r.Name),
		SecurityGroupIds: slices.DeleteFunc(vpcLinkSet(r.SecurityGroupIds), empty),
		SubnetIds:        slices.DeleteFunc(vpcLinkSet(r.SubnetIds), empty),
		Tags:             domainNameUserTags(ptr.Value(r.Tags)),
	}
}

func vpcLinkSet(values []string) []string {
	values = slices.Clone(values)
	slices.Sort(values)
	values = slices.Compact(values)
	if len(values) == 0 {
		return []string{}
	}
	return values
}

func vpcLinkSetsEqual(a, b []string) bool { return slices.Equal(vpcLinkSet(a), vpcLinkSet(b)) }

type vpcLinkClient interface {
	CreateVpcLink(context.Context, *apigatewayv2.CreateVpcLinkInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.CreateVpcLinkOutput, error)
	GetVpcLink(context.Context, *apigatewayv2.GetVpcLinkInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.GetVpcLinkOutput, error)
	UpdateVpcLink(context.Context, *apigatewayv2.UpdateVpcLinkInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.UpdateVpcLinkOutput, error)
	DeleteVpcLink(context.Context, *apigatewayv2.DeleteVpcLinkInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.DeleteVpcLinkOutput, error)
	GetTags(context.Context, *apigatewayv2.GetTagsInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.GetTagsOutput, error)
	TagResource(context.Context, *apigatewayv2.TagResourceInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.TagResourceOutput, error)
	UntagResource(context.Context, *apigatewayv2.UntagResourceInput,
		...func(*apigatewayv2.Options)) (*apigatewayv2.UntagResourceOutput, error)
}

const vpcLinkTimeout = 10 * time.Minute

func (r *VpcLinkResource) createVpcLink(
	ctx context.Context, client vpcLinkClient, region string,
) (*VpcLinkResourceOutput, error) {
	var response *apigatewayv2.CreateVpcLinkOutput
	err := withConflictRetry(ctx, func(ctx context.Context) error {
		var err error
		response, err = client.CreateVpcLink(ctx, r.prepareVpcLinkRequest())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("create VPC link: %w", err)
	}
	if response == nil || aws.ToString(response.VpcLinkId) == "" {
		return nil, errors.New("create VPC link returned no vpc-link-id")
	}
	id := aws.ToString(response.VpcLinkId)
	if err := waitVpcLinkClient(ctx, client, id, false); err != nil {
		return nil, cleanupVpcLink(client, id, err)
	}
	out, err := readVpcLink(ctx, client, region, id)
	if err != nil {
		return nil, cleanupVpcLink(client, id, err)
	}
	return out, nil
}

func cleanupVpcLink(client vpcLinkClient, id string, original error) error {
	ctx, cancel := context.WithTimeout(context.Background(), vpcLinkTimeout)
	defer cancel()
	if err := deleteVpcLink(ctx, client, id); err != nil {
		return errors.Join(original, fmt.Errorf("clean up VPC link %s: %w", id, err))
	}
	return original
}

func getVpcLink(
	ctx context.Context, client vpcLinkClient, id string,
) (*apigatewayv2.GetVpcLinkOutput, error) {
	var response *apigatewayv2.GetVpcLinkOutput
	err := withConflictRetry(ctx, func(ctx context.Context) error {
		var err error
		response, err = client.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: &id})
		return err
	})
	return response, err
}

func readVpcLink(
	ctx context.Context, client vpcLinkClient, region, id string,
) (*VpcLinkResourceOutput, error) {
	response, err := getVpcLink(ctx, client, id)
	if isNotFound(err) || err == nil && response == nil {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get VPC link %s: %w", id, err)
	}
	return &VpcLinkResourceOutput{
		VpcLinkId: id, Arn: vpcLinkARN(region, id), Name: aws.ToString(response.Name),
		SecurityGroupIds: vpcLinkSet(response.SecurityGroupIds),
		SubnetIds:        vpcLinkSet(response.SubnetIds), Tags: domainNameOutputTags(response.Tags),
	}, nil
}

func (r *VpcLinkResource) updateVpcLink(
	ctx context.Context, client vpcLinkClient, region string, prior vpcLinkPrior,
) (*VpcLinkResourceOutput, error) {
	id := prior.Outputs.VpcLinkId
	current := prior.Observed
	if current == nil {
		current = prior.Outputs
	}
	desiredTags := domainNameUserTags(ptr.Value(r.Tags))
	if !maps.Equal(current.Tags, desiredTags) {
		err := tagsync.Sync(ctx, desiredTags,
			func(ctx context.Context) (map[string]string, error) {
				var response *apigatewayv2.GetTagsOutput
				err := withConflictRetry(ctx, func(ctx context.Context) error {
					var err error
					response, err = client.GetTags(ctx, &apigatewayv2.GetTagsInput{
						ResourceArn: aws.String(vpcLinkARN(region, id)),
					})
					return err
				})
				if err != nil {
					return nil, err
				}
				if response == nil {
					return nil, errors.New("get VPC link tags returned no result")
				}
				return response.Tags, nil
			},
			func(ctx context.Context, tags map[string]string) error {
				return withConflictRetry(ctx, func(ctx context.Context) error {
					_, err := client.TagResource(ctx, &apigatewayv2.TagResourceInput{
						ResourceArn: aws.String(vpcLinkARN(region, id)), Tags: tags,
					})
					return err
				})
			},
			func(ctx context.Context, keys []string) error {
				return withConflictRetry(ctx, func(ctx context.Context) error {
					_, err := client.UntagResource(ctx, &apigatewayv2.UntagResourceInput{
						ResourceArn: aws.String(vpcLinkARN(region, id)), TagKeys: keys,
					})
					return err
				})
			})
		if err != nil {
			return nil, fmt.Errorf("sync VPC link tags: %w", err)
		}
	}
	if current.Name != r.Name {
		err := withConflictRetry(ctx, func(ctx context.Context) error {
			_, err := client.UpdateVpcLink(ctx, &apigatewayv2.UpdateVpcLinkInput{
				VpcLinkId: &id, Name: &r.Name,
			})
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("update VPC link: %w", err)
		}
	}
	return readVpcLink(ctx, client, region, id)
}

func deleteVpcLink(ctx context.Context, client vpcLinkClient, id string) error {
	err := withConflictRetry(ctx, func(ctx context.Context) error {
		_, err := client.DeleteVpcLink(ctx, &apigatewayv2.DeleteVpcLinkInput{VpcLinkId: &id})
		return err
	})
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete VPC link %s: %w", id, err)
	}
	return waitVpcLinkClient(ctx, client, id, true)
}

func vpcLinkARN(region, id string) string {
	return fmt.Sprintf("arn:%s:apigateway:%s::/vpclinks/%s", partition.Of(region), region, id)
}

type vpcLinkClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}
type vpcLinkGetter func(context.Context) (*apigatewayv2.GetVpcLinkOutput, error)

func waitVpcLinkClient(ctx context.Context, client vpcLinkClient, id string, deleting bool) error {
	clock := vpcLinkClock{now: time.Now, sleep: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}}
	return waitVpcLink(ctx, id, deleting, vpcLinkTimeout, clock,
		func(ctx context.Context) (*apigatewayv2.GetVpcLinkOutput, error) {
			return getVpcLink(ctx, client, id)
		})
}

func waitVpcLink(
	ctx context.Context, id string, deleting bool, timeout time.Duration,
	clock vpcLinkClock, get vpcLinkGetter,
) error {
	deadline := clock.now().Add(timeout)
	delay := 200 * time.Millisecond
	grace := false
	misses := 0
	status, message := "", ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		remaining := max(time.Duration(0), deadline.Sub(clock.now()))
		refresh, cancel := context.WithTimeout(ctx, remaining)
		response, err := get(refresh)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && !isNotFound(err) {
			return fmt.Errorf("wait for VPC link %s (last status %s: %s): %w",
				id, status, message, err)
		}
		if isNotFound(err) || response == nil {
			if deleting {
				return nil
			}
			misses++
			if misses > 20 {
				return fmt.Errorf("VPC link %s not found after 21 consecutive checks", id)
			}
		} else {
			misses = 0
			status, message = string(response.VpcLinkStatus), aws.ToString(response.VpcLinkStatusMessage)
			if !deleting && status == "AVAILABLE" {
				return nil
			}
			if deleting && status != "DELETING" || !deleting && status != "PENDING" {
				return fmt.Errorf("VPC link %s unexpected status %s: %s", id, status, message)
			}
		}
		if !clock.now().Before(deadline) {
			if grace {
				return fmt.Errorf("timed out waiting for VPC link %s (last status %s: %s)",
					id, status, message)
			}
			grace = true
		}
		if err := clock.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(2*delay, 10*time.Second)
	}
}
