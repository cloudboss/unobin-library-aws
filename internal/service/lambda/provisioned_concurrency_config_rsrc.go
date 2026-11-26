package lambda

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type ProvisionedConcurrencyConfigResource struct {
	FunctionName                    string `ub:"function-name"`
	Qualifier                       string `ub:"qualifier"`
	ProvisionedConcurrentExecutions int64  `ub:"provisioned-concurrent-executions"`
	SkipDestroy                     bool   `ub:"skip-destroy"`

	clientFor func(context.Context, *awsCfg) (concurrencyClient, error) `ub:"-"`
	clock     *concurrencyClock                                         `ub:"-"`
}

type ProvisionedConcurrencyConfigResourceOutput struct {
	FunctionName                             string `ub:"function-name"`
	Qualifier                                string `ub:"qualifier"`
	AllocatedProvisionedConcurrentExecutions int64  `ub:"allocated-provisioned-concurrent-executions"`
	Region                                   string `ub:"region"`
}

type concurrencyPutInput = sdk.PutProvisionedConcurrencyConfigInput

type concurrencyPrior = runtime.Prior[
	ProvisionedConcurrencyConfigResource, *ProvisionedConcurrencyConfigResourceOutput, *awsCfg,
]

type concurrencyClient interface {
	PutProvisionedConcurrencyConfig(context.Context, *sdk.PutProvisionedConcurrencyConfigInput,
		...func(*sdk.Options)) (*sdk.PutProvisionedConcurrencyConfigOutput, error)
	GetProvisionedConcurrencyConfig(context.Context, *sdk.GetProvisionedConcurrencyConfigInput,
		...func(*sdk.Options)) (*sdk.GetProvisionedConcurrencyConfigOutput, error)
	DeleteProvisionedConcurrencyConfig(context.Context, *sdk.DeleteProvisionedConcurrencyConfigInput,
		...func(*sdk.Options)) (*sdk.DeleteProvisionedConcurrencyConfigOutput, error)
	GetAlias(context.Context, *sdk.GetAliasInput,
		...func(*sdk.Options)) (*sdk.GetAliasOutput, error)
	Options() sdk.Options
}

type concurrencyClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func (r ProvisionedConcurrencyConfigResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.FunctionName, nil),
			constraint.NotEquals(r.FunctionName, "")).Message("function-name must not be empty"),
		constraint.Must(constraint.NotEquals(r.Qualifier, nil),
			constraint.NotEquals(r.Qualifier, "")).Message("qualifier must not be empty"),
		constraint.Must(constraint.NotEquals(r.ProvisionedConcurrentExecutions, nil),
			constraint.AtLeast(r.ProvisionedConcurrentExecutions, 1)).
			Message("provisioned-concurrent-executions must be at least 1"),
	}
}

func (r ProvisionedConcurrencyConfigResource) Defaults() []defaults.Default {
	return []defaults.Default{defaults.Value(r.SkipDestroy, false)}
}

func (r *ProvisionedConcurrencyConfigResource) ResourceDefinition() runtime.ResourceDefinition[
	ProvisionedConcurrencyConfigResource, *ProvisionedConcurrencyConfigResourceOutput, *awsCfg,
] {
	type input = ProvisionedConcurrencyConfigResource
	type output = *ProvisionedConcurrencyConfigResourceOutput
	return runtime.ResourceDefinition[input, output, *awsCfg]{
		SchemaVersion: 1,
		Replace: runtime.Replacement[input, output, *awsCfg]{
			Fields: []runtime.AnyInputField[input]{
				runtime.InputField(func(r *input) *string { return &r.FunctionName }),
				runtime.InputField(func(r *input) *string { return &r.Qualifier }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(c *awsCfg) **string { return &c.Region }),
			},
		},
	}
}

func (r *ProvisionedConcurrencyConfigResource) concurrencyClient(
	ctx context.Context, cfg *awsCfg,
) (concurrencyClient, error) {
	if r.clientFor != nil {
		return r.clientFor(ctx, cfg)
	}
	return newClient(ctx, cfg)
}

func (r *ProvisionedConcurrencyConfigResource) priorConcurrencyClient(
	ctx context.Context, cfg *awsCfg, prior concurrencyPrior,
) (concurrencyClient, error) {
	if prior.Outputs == nil || prior.Outputs.FunctionName == "" || prior.Outputs.Qualifier == "" {
		return nil, errors.New("missing prior provisioned concurrency identity")
	}
	if prior.Configuration != nil {
		cfg = prior.Configuration
	}
	var regional awsCfg
	if cfg != nil {
		regional = *cfg
	}
	if prior.Outputs.Region != "" {
		regional.Region = aws.String(prior.Outputs.Region)
	}
	return r.concurrencyClient(ctx, &regional)
}

func (r *ProvisionedConcurrencyConfigResource) Create(
	ctx context.Context, cfg *awsCfg,
) (*ProvisionedConcurrencyConfigResourceOutput, error) {
	client, err := r.concurrencyClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	in := r.prepareConcurrencyPut()
	if err := r.aliasConcurrencyReady(ctx, client, in); err != nil {
		return nil, err
	}
	if _, err := client.PutProvisionedConcurrencyConfig(ctx, in); err != nil {
		return nil, fmt.Errorf("put provisioned concurrency: %w", err)
	}
	out, err := r.finishConcurrencyPut(ctx, client, in)
	if err == nil {
		return out, nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	cleanupErr := deleteConcurrency(cleanup, client, r.FunctionName, r.Qualifier)
	return nil, errors.Join(err, cleanupErr)
}

func (r *ProvisionedConcurrencyConfigResource) Read(
	ctx context.Context, cfg *awsCfg, prior concurrencyPrior,
) (*ProvisionedConcurrencyConfigResourceOutput, error) {
	client, err := r.priorConcurrencyClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return readConcurrency(ctx, client, prior.Outputs.FunctionName, prior.Outputs.Qualifier)
}

func (r *ProvisionedConcurrencyConfigResource) Update(
	ctx context.Context, cfg *awsCfg, prior concurrencyPrior,
) (*ProvisionedConcurrencyConfigResourceOutput, error) {
	client, err := r.priorConcurrencyClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	in := r.prepareConcurrencyPut()
	in.FunctionName, in.Qualifier = aws.String(prior.Outputs.FunctionName),
		aws.String(prior.Outputs.Qualifier)
	if err := r.aliasConcurrencyReady(ctx, client, in); err != nil {
		return nil, err
	}
	if _, err := client.PutProvisionedConcurrencyConfig(ctx, in); err != nil {
		return nil, fmt.Errorf("put provisioned concurrency: %w", err)
	}
	return r.finishConcurrencyPut(ctx, client, in)
}

func (r *ProvisionedConcurrencyConfigResource) Delete(
	ctx context.Context, cfg *awsCfg, prior concurrencyPrior,
) error {
	if prior.Inputs.SkipDestroy {
		return nil
	}
	client, err := r.priorConcurrencyClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	return deleteConcurrency(ctx, client, prior.Outputs.FunctionName, prior.Outputs.Qualifier)
}

func deleteConcurrency(
	ctx context.Context, client concurrencyClient, name, qualifier string,
) error {
	_, err := client.DeleteProvisionedConcurrencyConfig(ctx,
		&sdk.DeleteProvisionedConcurrencyConfigInput{
			FunctionName: aws.String(name), Qualifier: aws.String(qualifier),
		})
	if err != nil && !concurrencyMissing(err) {
		return fmt.Errorf("delete provisioned concurrency: %w", err)
	}
	return nil
}

func readConcurrency(ctx context.Context, client concurrencyClient, name, qualifier string,
) (*ProvisionedConcurrencyConfigResourceOutput, error) {
	out, err := client.GetProvisionedConcurrencyConfig(ctx, &sdk.GetProvisionedConcurrencyConfigInput{
		FunctionName: aws.String(name), Qualifier: aws.String(qualifier),
	})
	if concurrencyMissing(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get provisioned concurrency: %w", err)
	}
	if out == nil {
		return nil, runtime.ErrNotFound
	}
	return &ProvisionedConcurrencyConfigResourceOutput{
		FunctionName: name, Qualifier: qualifier, Region: client.Options().Region,
		AllocatedProvisionedConcurrentExecutions: int64(
			aws.ToInt32(out.AllocatedProvisionedConcurrentExecutions)),
	}, nil
}

func (r *ProvisionedConcurrencyConfigResource) aliasConcurrencyReady(
	ctx context.Context, client concurrencyClient, in *sdk.PutProvisionedConcurrencyConfigInput,
) error {
	if _, err := strconv.Atoi(aws.ToString(in.Qualifier)); err == nil {
		return nil
	}
	return r.waitConcurrency(ctx, 0, func(ctx context.Context) (bool, bool, error) {
		out, err := client.GetAlias(ctx, &sdk.GetAliasInput{
			FunctionName: in.FunctionName, Name: in.Qualifier,
		})
		if isNotFound(err) {
			return false, true, nil
		}
		if err != nil {
			return false, false, err
		}
		if out == nil {
			return false, true, nil
		}
		return out.RoutingConfig == nil || len(out.RoutingConfig.AdditionalVersionWeights) == 0,
			false, nil
	})
}

func (r *ProvisionedConcurrencyConfigResource) finishConcurrencyPut(
	ctx context.Context, client concurrencyClient, in *sdk.PutProvisionedConcurrencyConfigInput,
) (*ProvisionedConcurrencyConfigResourceOutput, error) {
	err := r.waitConcurrency(ctx, 5*time.Second, func(ctx context.Context) (bool, bool, error) {
		out, err := client.GetProvisionedConcurrencyConfig(ctx,
			&sdk.GetProvisionedConcurrencyConfigInput{
				FunctionName: in.FunctionName, Qualifier: in.Qualifier,
			})
		if concurrencyMissing(err) {
			return false, true, nil
		}
		if err != nil {
			return false, false, err
		}
		if out == nil {
			return false, true, nil
		}
		switch out.Status {
		case lambdatypes.ProvisionedConcurrencyStatusEnumReady:
			return true, false, nil
		case lambdatypes.ProvisionedConcurrencyStatusEnumInProgress:
			return false, false, nil
		default:
			return false, false, fmt.Errorf("unexpected provisioned concurrency status %q: %s",
				out.Status, aws.ToString(out.StatusReason))
		}
	})
	if err != nil {
		return nil, fmt.Errorf("wait for provisioned concurrency: %w", err)
	}
	return readConcurrency(ctx, client, aws.ToString(in.FunctionName), aws.ToString(in.Qualifier))
}

func (r *ProvisionedConcurrencyConfigResource) prepareConcurrencyPut() *concurrencyPutInput {
	return &sdk.PutProvisionedConcurrencyConfigInput{
		FunctionName: aws.String(r.FunctionName), Qualifier: aws.String(r.Qualifier),
		ProvisionedConcurrentExecutions: aws.Int32(int32(r.ProvisionedConcurrentExecutions)),
	}
}

func concurrencyMissing(err error) bool {
	var missing *lambdatypes.ProvisionedConcurrencyConfigNotFoundException
	return isNotFound(err) || errors.As(err, &missing)
}

func (r *ProvisionedConcurrencyConfigResource) waitConcurrency(
	ctx context.Context, initial time.Duration, probe func(context.Context) (bool, bool, error),
) error {
	clock := r.clock
	if clock == nil {
		clock = &concurrencyClock{now: time.Now, sleep: concurrencySleep}
	}
	deadline := clock.now().Add(15 * time.Minute)
	if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(deadline) {
		deadline = callerDeadline
	}
	if initial > 0 {
		if err := clock.sleep(ctx, initial); err != nil {
			return err
		}
	}
	delay, missing := 200*time.Millisecond, 0
	expired := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		remaining := max(0, deadline.Sub(clock.now()))
		refresh, cancel := context.WithTimeout(ctx, remaining)
		ready, absent, err := probe(refresh)
		cancel()
		if err != nil {
			return err
		}
		if absent {
			missing++
			if missing > 20 {
				return errors.New("provisioned concurrency wait: 21 consecutive missing results")
			}
		} else {
			missing = 0
			if ready {
				return nil
			}
		}
		if !clock.now().Before(deadline) {
			if expired {
				return context.DeadlineExceeded
			}
			expired = true
		}
		if err := clock.sleep(ctx, delay); err != nil {
			return err
		}
		delay = min(delay*2, 10*time.Second)
	}
}

func concurrencySleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
