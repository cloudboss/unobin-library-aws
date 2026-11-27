package eventbridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// ApiDestinationResource manages an EventBridge HTTP API destination.
// Name and configured region changes replace the destination. An omitted rate defaults to 300.
// Nonempty descriptions are managed; empty or omitted descriptions retain the remote value.
// Invocation endpoints are sent without additional local URL checks.
type ApiDestinationResource struct {
	Name                         string  `ub:"name"`
	ConnectionArn                string  `ub:"connection-arn"`
	HttpMethod                   string  `ub:"http-method"`
	InvocationEndpoint           string  `ub:"invocation-endpoint"`
	Description                  *string `ub:"description"`
	InvocationRateLimitPerSecond int     `ub:"invocation-rate-limit-per-second"`
}

type ApiDestinationResourceOutput struct {
	ApiDestinationArn            string `ub:"api-destination-arn"`
	ConnectionArn                string `ub:"connection-arn"`
	Description                  string `ub:"description"`
	HttpMethod                   string `ub:"http-method"`
	InvocationEndpoint           string `ub:"invocation-endpoint"`
	InvocationRateLimitPerSecond int    `ub:"invocation-rate-limit-per-second"`
	Name                         string `ub:"name"`
}

type apiDestinationClient interface {
	CreateApiDestination(context.Context, *eventbridge.CreateApiDestinationInput,
		...func(*eventbridge.Options)) (*eventbridge.CreateApiDestinationOutput, error)
	DescribeApiDestination(context.Context, *eventbridge.DescribeApiDestinationInput,
		...func(*eventbridge.Options)) (*eventbridge.DescribeApiDestinationOutput, error)
	UpdateApiDestination(context.Context, *eventbridge.UpdateApiDestinationInput,
		...func(*eventbridge.Options)) (*eventbridge.UpdateApiDestinationOutput, error)
	DeleteApiDestination(context.Context, *eventbridge.DeleteApiDestinationInput,
		...func(*eventbridge.Options)) (*eventbridge.DeleteApiDestinationOutput, error)
}

func (r ApiDestinationResource) Defaults() []defaults.Default {
	return []defaults.Default{defaults.Value(r.InvocationRateLimitPerSecond, 300)}
}

func (r ApiDestinationResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.Name, nil)).Message("name is required"),
		constraint.Must(constraint.NotEquals(r.ConnectionArn, nil)).
			Message("connection-arn is required"),
		constraint.Must(constraint.NotEquals(r.HttpMethod, nil)).Message("http-method is required"),
		constraint.Must(constraint.NotEquals(r.InvocationEndpoint, nil)).
			Message("invocation-endpoint is required"),
		constraint.Must(constraint.NotEquals(r.InvocationRateLimitPerSecond, nil)).
			Message("invocation-rate-limit-per-second is required"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.name) >= 1 && @core.byte-length(input.name) <= 64",
			constraint.Bind("name", r.Name),
		)).Message("name must be 1-64 bytes"),
		constraint.Must(constraint.IsMatch(r.Name, `^[0-9A-Za-z_.-]+`)).
			Message("name must start with a letter, digit, underscore, dot or hyphen"),
		constraint.Must(constraint.OneOf(r.HttpMethod,
			"POST", "GET", "HEAD", "OPTIONS", "PUT", "PATCH", "DELETE")).
			Message("http-method must be POST, GET, HEAD, OPTIONS, PUT, PATCH or DELETE"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.description ?? '') <= 512",
			constraint.Bind("description", r.Description),
		)).Message("description must be at most 512 bytes"),
		constraint.Must(constraint.AtLeast(r.InvocationRateLimitPerSecond, 1)).
			Message("invocation-rate-limit-per-second must be at least 1"),
	}
}

func (r *ApiDestinationResource) ResourceDefinition() runtime.ResourceDefinition[
	ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg,
] {
	return runtime.ResourceDefinition[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{
		SchemaVersion: 1,
		Validate: func(_ context.Context, in ApiDestinationResource, _ *awsCfg) error {
			_, err := in.prepareApiDestination(in.Name)
			return err
		},
		Replace: runtime.Replacement[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{
			Fields: []runtime.AnyInputField[ApiDestinationResource]{
				runtime.InputField(func(in *ApiDestinationResource) *string { return &in.Name }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(cfg *awsCfg) **string { return &cfg.Region }),
			},
		},
	}
}

func (r *ApiDestinationResource) prepareApiDestination(name string,
) (*eventbridge.CreateApiDestinationInput, error) {
	if r.ConnectionArn != "" {
		parts := strings.SplitN(r.ConnectionArn, ":", 6)
		if len(parts) != 6 || parts[0] != "arn" ||
			!archivePartition.MatchString(parts[1]) || parts[5] == "" ||
			(parts[3] != "" && !archiveRegion.MatchString(parts[3])) ||
			(parts[4] != "" && !archiveAccount.MatchString(parts[4])) {
			return nil, errors.New("connection-arn must be a valid ARN")
		}
	}
	in := &eventbridge.CreateApiDestinationInput{
		Name: aws.String(name), ConnectionArn: aws.String(r.ConnectionArn),
		HttpMethod:                   types.ApiDestinationHttpMethod(r.HttpMethod),
		Description:                  archiveNonempty(r.Description),
		InvocationRateLimitPerSecond: aws.Int32(int32(r.InvocationRateLimitPerSecond)),
	}
	if r.InvocationEndpoint != "" {
		in.InvocationEndpoint = aws.String(r.InvocationEndpoint)
	}
	return in, nil
}

func (r *ApiDestinationResource) Create(ctx context.Context,
	cfg *awsCfg) (*ApiDestinationResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createApiDestination(ctx, client)
}

func (r *ApiDestinationResource) Read(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg],
) (*ApiDestinationResourceOutput, error) {
	client, err := newApiDestinationPriorClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return readApiDestination(ctx, client, apiDestinationName(r.Name, prior.Outputs))
}

func (r *ApiDestinationResource) Update(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg],
) (*ApiDestinationResourceOutput, error) {
	client, err := newApiDestinationPriorClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return r.updateApiDestination(ctx, client, prior)
}

func (r *ApiDestinationResource) Delete(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg],
) error {
	client, err := newApiDestinationPriorClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	return deleteApiDestination(ctx, client, apiDestinationName(r.Name, prior.Outputs))
}

func (r *ApiDestinationResource) createApiDestination(ctx context.Context,
	client apiDestinationClient) (*ApiDestinationResourceOutput, error) {
	in, err := r.prepareApiDestination(r.Name)
	if err != nil {
		return nil, err
	}
	if _, err := client.CreateApiDestination(ctx, in); err != nil {
		return nil, fmt.Errorf("create API destination %s: %w", r.Name, err)
	}
	out, err := readApiDestination(ctx, client, r.Name)
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return nil, errors.Join(err, deleteApiDestination(cleanupCtx, client, r.Name))
}

func (r *ApiDestinationResource) updateApiDestination(ctx context.Context,
	client apiDestinationClient,
	prior runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg],
) (*ApiDestinationResourceOutput, error) {
	name := apiDestinationName(r.Name, prior.Outputs)
	in, err := r.prepareApiDestination(name)
	if err != nil {
		return nil, err
	}
	observed := prior.Observed
	if observed == nil {
		observed = prior.Outputs
	}
	changed := r.ConnectionArn != prior.Inputs.ConnectionArn ||
		r.HttpMethod != prior.Inputs.HttpMethod ||
		r.InvocationEndpoint != prior.Inputs.InvocationEndpoint ||
		aws.ToString(r.Description) != aws.ToString(prior.Inputs.Description) ||
		r.InvocationRateLimitPerSecond != prior.Inputs.InvocationRateLimitPerSecond
	if !changed && observed != nil &&
		r.ConnectionArn == observed.ConnectionArn && r.HttpMethod == observed.HttpMethod &&
		r.InvocationEndpoint == observed.InvocationEndpoint &&
		int(*in.InvocationRateLimitPerSecond) == observed.InvocationRateLimitPerSecond &&
		(in.Description == nil || *in.Description == observed.Description) {
		return observed, nil
	}
	_, err = client.UpdateApiDestination(ctx, &eventbridge.UpdateApiDestinationInput{
		Name: in.Name, ConnectionArn: in.ConnectionArn, HttpMethod: in.HttpMethod,
		InvocationEndpoint: in.InvocationEndpoint, Description: in.Description,
		InvocationRateLimitPerSecond: in.InvocationRateLimitPerSecond,
	})
	if err != nil {
		return nil, fmt.Errorf("update API destination %s: %w", name, err)
	}
	return readApiDestination(ctx, client, name)
}

func readApiDestination(ctx context.Context, client apiDestinationClient,
	name string) (*ApiDestinationResourceOutput, error) {
	out, err := client.DescribeApiDestination(ctx,
		&eventbridge.DescribeApiDestinationInput{Name: aws.String(name)})
	if isNotFound(err) || (err == nil && out == nil) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe API destination %s: %w", name, err)
	}
	return &ApiDestinationResourceOutput{
		Name: aws.ToString(out.Name), ApiDestinationArn: aws.ToString(out.ApiDestinationArn),
		ConnectionArn: aws.ToString(out.ConnectionArn), Description: aws.ToString(out.Description),
		HttpMethod: string(out.HttpMethod), InvocationEndpoint: aws.ToString(out.InvocationEndpoint),
		InvocationRateLimitPerSecond: int(aws.ToInt32(out.InvocationRateLimitPerSecond)),
	}, nil
}

func deleteApiDestination(ctx context.Context, client apiDestinationClient, name string) error {
	_, err := client.DeleteApiDestination(ctx,
		&eventbridge.DeleteApiDestinationInput{Name: aws.String(name)})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("delete API destination %s: %w", name, err)
	}
	return nil
}

func apiDestinationName(fallback string, prior *ApiDestinationResourceOutput) string {
	if prior != nil && prior.Name != "" {
		return prior.Name
	}
	return fallback
}

func newApiDestinationPriorClient(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg],
) (*eventbridge.Client, error) {
	if prior.Configuration != nil {
		cfg = prior.Configuration
		if aws.ToString(cfg.Region) != "" {
			return newClient(ctx, cfg)
		}
	}
	if prior.Outputs == nil || prior.Outputs.ApiDestinationArn == "" {
		return newClient(ctx, cfg)
	}
	identity, err := arn.Parse(prior.Outputs.ApiDestinationArn)
	if err != nil {
		return nil, fmt.Errorf("parse prior API destination ARN: %w", err)
	}
	if identity.Service != "events" || identity.Region == "" {
		return nil, fmt.Errorf("prior API destination ARN has no EventBridge region: %q",
			prior.Outputs.ApiDestinationArn)
	}
	var regional awsCfg
	if cfg != nil {
		regional = *cfg
	}
	regional.Region = aws.String(identity.Region)
	return newClient(ctx, &regional)
}
