package route53

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// HealthCheckResource manages an endpoint, calculated, alarm, or recovery health check.
// Type, latency measurement, request interval, reference name, and routing control are immutable.
// Omitted SNI, failure threshold, and regions retain the values returned by Route 53.
type HealthCheckResource struct {
	Type                         string             `ub:"type"`
	ChildHealthThreshold         *int               `ub:"child-health-threshold"`
	ChildHealthchecks            *[]string          `ub:"child-healthchecks"`
	CloudwatchAlarmName          *string            `ub:"cloudwatch-alarm-name"`
	CloudwatchAlarmRegion        *string            `ub:"cloudwatch-alarm-region"`
	Disabled                     *bool              `ub:"disabled"`
	MeasureLatency               *bool              `ub:"measure-latency"`
	EnableSni                    *bool              `ub:"enable-sni"`
	FailureThreshold             *int               `ub:"failure-threshold"`
	Fqdn                         *string            `ub:"fqdn"`
	ResourcePath                 *string            `ub:"resource-path"`
	SearchString                 *string            `ub:"search-string"`
	InsufficientDataHealthStatus *string            `ub:"insufficient-data-health-status"`
	InvertHealthcheck            *bool              `ub:"invert-healthcheck"`
	IpAddress                    *string            `ub:"ip-address"`
	Port                         *int               `ub:"port"`
	ReferenceName                *string            `ub:"reference-name"`
	Regions                      *[]string          `ub:"regions"`
	RequestInterval              *int               `ub:"request-interval"`
	RoutingControlArn            *string            `ub:"routing-control-arn"`
	Tags                         *map[string]string `ub:"tags"`
	Triggers                     *map[string]string `ub:"triggers"`
}

// HealthCheckResourceOutput exposes the stable identity, global ARN, public tags, and
// current configuration. Nullable API values preserve absence and collections are sorted.
type HealthCheckResourceOutput struct {
	HealthCheckId                string                      `ub:"health-check-id"`
	ARN                          string                      `ub:"arn"`
	Type                         string                      `ub:"type"`
	AlarmIdentifier              *HealthCheckAlarmIdentifier `ub:"alarm-identifier"`
	ChildHealthChecks            []string                    `ub:"child-health-checks"`
	Disabled                     *bool                       `ub:"disabled"`
	EnableSNI                    *bool                       `ub:"enable-sni"`
	FailureThreshold             *int                        `ub:"failure-threshold"`
	FullyQualifiedDomainName     *string                     `ub:"fully-qualified-domain-name"`
	HealthThreshold              *int                        `ub:"health-threshold"`
	IPAddress                    *string                     `ub:"ip-address"`
	InsufficientDataHealthStatus string                      `ub:"insufficient-data-health-status"`
	Inverted                     *bool                       `ub:"inverted"`
	MeasureLatency               *bool                       `ub:"measure-latency"`
	Port                         *int                        `ub:"port"`
	Regions                      []string                    `ub:"regions"`
	RequestInterval              *int                        `ub:"request-interval"`
	ResourcePath                 *string                     `ub:"resource-path"`
	RoutingControlArn            *string                     `ub:"routing-control-arn"`
	SearchString                 *string                     `ub:"search-string"`
	Tags                         map[string]string           `ub:"tags"`
}

// HealthCheckAlarmIdentifier identifies the CloudWatch alarm returned by Route 53.
type HealthCheckAlarmIdentifier struct {
	Name   *string `ub:"name"`
	Region string  `ub:"region"`
}

// Constraints declares the native input rules. Routing-control ARN conversion is
// checked by the same request preparation used by create and update.
func (r HealthCheckResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.Type, nil)).Message("type is required"),
		constraint.Must(constraint.OneOf(r.Type, "HTTP", "HTTPS", "HTTP_STR_MATCH",
			"HTTPS_STR_MATCH", "TCP", "CALCULATED", "CLOUDWATCH_METRIC", "RECOVERY_CONTROL")).
			Message("type must be a supported health check type"),
		constraint.Must(constraint.AtMost(r.ChildHealthThreshold, 256)).
			Message("child-health-threshold must be at most 256"),
		constraint.Must(constraint.MaxItems(r.ChildHealthchecks, 256)).
			Message("child-healthchecks must have at most 256 entries"),
		constraint.ForEach(r.ChildHealthchecks, func(id string) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.AtMost(constraint.ByteLength(id), 64)).
					Message("child-healthchecks entries must be at most 64 bytes"),
			}
		}),
		constraint.When(constraint.NotEquals(r.CloudwatchAlarmRegion, nil)).
			Require(constraint.OneOf(r.CloudwatchAlarmRegion,
				"us-east-1", "us-east-2", "us-west-1", "us-west-2", "ca-central-1",
				"eu-central-1", "eu-central-2", "eu-west-1", "eu-west-2", "eu-west-3", "ap-east-1",
				"me-south-1", "me-central-1", "ap-south-1", "ap-south-2", "ap-southeast-1",
				"ap-southeast-2", "ap-southeast-3", "ap-northeast-1", "ap-northeast-2",
				"ap-northeast-3", "eu-north-1", "sa-east-1", "cn-northwest-1", "cn-north-1",
				"af-south-1", "eu-south-1", "eu-south-2", "us-gov-west-1", "us-gov-east-1",
				"us-iso-east-1", "us-iso-west-1", "us-isob-east-1", "ap-southeast-4",
				"il-central-1", "ca-west-1", "ap-southeast-5", "mx-central-1", "us-isof-south-1",
				"us-isof-east-1", "ap-southeast-7", "ap-east-2", "eu-isoe-west-1",
				"ap-southeast-6", "us-isob-west-1", "eusc-de-east-1")).
			Message("cloudwatch-alarm-region must be a supported CloudWatch region"),
		constraint.Must(constraint.AtLeast(r.FailureThreshold, 1),
			constraint.AtMost(r.FailureThreshold, 10)).Message("failure-threshold must be 1-10"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.value ?? '') <= 255",
			constraint.Bind("value", r.Fqdn))).
			Message("fqdn must be at most 255 bytes"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.value ?? '') <= 255",
			constraint.Bind("value", r.ResourcePath))).
			Message("resource-path must be at most 255 bytes"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.value ?? '') <= 255",
			constraint.Bind("value", r.SearchString))).
			Message("search-string must be at most 255 bytes"),
		constraint.When(constraint.NotEquals(r.InsufficientDataHealthStatus, nil)).
			Require(constraint.OneOf(r.InsufficientDataHealthStatus,
				"Healthy", "Unhealthy", "LastKnownStatus")).
			Message("insufficient-data-health-status must be " +
				"Healthy, Unhealthy or LastKnownStatus"),
		constraint.Must(constraint.IsFormat(r.IpAddress, constraint.FormatIP)).
			Message("ip-address must be IPv4 or IPv6"),
		constraint.Must(constraint.AtLeast(r.Port, 1), constraint.AtMost(r.Port, 65535)).
			Message("port must be 1-65535"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.value ?? '') <= 27",
			constraint.Bind("value", r.ReferenceName))).
			Message("reference-name must be at most 27 bytes"),
		constraint.Must(constraint.MinItems(r.Regions, 3), constraint.MaxItems(r.Regions, 64)).
			Message("regions must have 3-64 entries"),
		constraint.ForEach(r.Regions, func(region string) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.OneOf(region, "us-east-1", "us-west-1", "us-west-2",
					"eu-west-1", "ap-southeast-1", "ap-southeast-2", "ap-northeast-1", "sa-east-1")).
					Message("regions entries must be supported health check regions"),
			}
		}),
		constraint.When(constraint.NotEquals(r.RequestInterval, nil)).
			Require(constraint.OneOf(r.RequestInterval, 10, 30)).
			Message("request-interval must be 10 or 30"),
	}
}

func (r *HealthCheckResource) ResourceDefinition() runtime.ResourceDefinition[
	HealthCheckResource, *HealthCheckResourceOutput, *awsCfg,
] {
	return runtime.ResourceDefinition[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg]{
		SchemaVersion: 1,
		StableID: func(_ HealthCheckResource, out *HealthCheckResourceOutput) (string, error) {
			return healthCheckID(out)
		},
		Validate: func(_ context.Context, in HealthCheckResource, _ *awsCfg) error {
			_, err := in.prepareHealthCheck()
			return err
		},
		Equality: []runtime.InputEqualityRule[HealthCheckResource]{
			runtime.EqualBy(runtime.InputField(func(in *HealthCheckResource) **bool {
				return &in.Disabled
			}), healthCheckBoolsEqual),
			runtime.EqualBy(runtime.InputField(func(in *HealthCheckResource) **bool {
				return &in.MeasureLatency
			}), healthCheckBoolsEqual),
			runtime.EqualBy(runtime.InputField(func(in *HealthCheckResource) **bool {
				return &in.InvertHealthcheck
			}), healthCheckBoolsEqual),
			runtime.EqualBy(runtime.InputField(func(in *HealthCheckResource) **[]string {
				return &in.ChildHealthchecks
			}), healthCheckSetsEqual),
			runtime.EqualBy(runtime.InputField(func(in *HealthCheckResource) **[]string {
				return &in.Regions
			}), healthCheckSetsEqual),
			runtime.EqualBy(runtime.InputField(func(in *HealthCheckResource) **string {
				return &in.IpAddress
			}), healthCheckIPsEqual),
		},
		Replace: runtime.Replacement[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg]{
			Rules: []runtime.ReplacementRule[HealthCheckResource]{
				runtime.ReplaceWhen(runtime.InputField(func(in *HealthCheckResource) **bool {
					return &in.MeasureLatency
				}), func(a, b *bool) bool { return aws.ToBool(a) != aws.ToBool(b) }),
			},
			Fields: []runtime.AnyInputField[HealthCheckResource]{
				runtime.InputField(func(in *HealthCheckResource) *string { return &in.Type }),
				runtime.InputField(func(in *HealthCheckResource) **int {
					return &in.RequestInterval
				}),
				runtime.InputField(func(in *HealthCheckResource) **string {
					return &in.ReferenceName
				}),
				runtime.InputField(func(in *HealthCheckResource) **string {
					return &in.RoutingControlArn
				}),
			},
		},
	}
}

func (r *HealthCheckResource) Create(ctx context.Context,
	cfg *awsCfg) (*HealthCheckResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createHealthCheck(ctx, client, client.Options().Region)
}

func (r *HealthCheckResource) Read(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg],
) (*HealthCheckResourceOutput, error) {
	id, err := healthCheckID(prior.Outputs)
	if err != nil {
		return nil, err
	}
	client, err := newClient(ctx, healthCheckConfig(cfg, prior.Configuration))
	if err != nil {
		return nil, err
	}
	return readHealthCheck(ctx, client, id, client.Options().Region)
}

func (r *HealthCheckResource) Update(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg],
) (*HealthCheckResourceOutput, error) {
	client, err := newClient(ctx, healthCheckConfig(cfg, prior.Configuration))
	if err != nil {
		return nil, err
	}
	return r.updateHealthCheck(ctx, client, client.Options().Region, prior)
}

func (r *HealthCheckResource) Delete(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg],
) error {
	id, err := healthCheckID(prior.Outputs)
	if err != nil {
		return err
	}
	client, err := newClient(ctx, healthCheckConfig(cfg, prior.Configuration))
	if err != nil {
		return err
	}
	return deleteHealthCheck(ctx, client, id)
}

func healthCheckConfig(current, prior *awsCfg) *awsCfg {
	if prior != nil {
		return prior
	}
	return current
}

func healthCheckID(out *HealthCheckResourceOutput) (string, error) {
	if out == nil || out.HealthCheckId == "" {
		return "", fmt.Errorf("health check has no persisted health-check-id")
	}
	return out.HealthCheckId, nil
}
