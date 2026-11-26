package secretsmanager

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/smithy-go"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// SecretRotationResource manages the rotation configuration of an existing secret.
// Rotation is asynchronous; creation and update do not wait for the rotation function.
// Deletion disables rotation and leaves the parent secret and its versions intact.
type SecretRotationResource struct {
	// SecretID accepts a secret name or ARN. Changes replace this rotation attachment.
	SecretID string `ub:"secret-id"`
	// RotateImmediately defaults to true. Changing this flag alone does not invoke rotation.
	RotateImmediately *bool `ub:"rotate-immediately"`
	// RotationLambdaARN may be omitted for service-managed rotation.
	RotationLambdaARN *string `ub:"rotation-lambda-arn"`
	// RotationRules selects exactly one interval or schedule. Duration has no local default.
	RotationRules SecretRotationRules `ub:"rotation-rules"`
}

type SecretRotationRules struct {
	AutomaticallyAfterDays *int64  `ub:"automatically-after-days"`
	Duration               *string `ub:"duration"`
	ScheduleExpression     *string `ub:"schedule-expression"`
}

// SecretRotationResourceOutput describes the observed configuration, including disabled rotation.
type SecretRotationResourceOutput struct {
	ARN               string               `ub:"arn"`
	SecretID          string               `ub:"secret-id"`
	RotationEnabled   bool                 `ub:"rotation-enabled"`
	RotationLambdaARN string               `ub:"rotation-lambda-arn"`
	RotationRules     *SecretRotationRules `ub:"rotation-rules"`
}

type rotationPrior = runtime.Prior[
	SecretRotationResource, *SecretRotationResourceOutput, *awsCfg,
]
type rotationDefinition = runtime.ResourceDefinition[
	SecretRotationResource, *SecretRotationResourceOutput, *awsCfg,
]

var rotationLambdaARNPattern = regexp.MustCompile(secretPolicyARN)

type rotationClient interface {
	DescribeSecret(context.Context, *secretsmanager.DescribeSecretInput,
		...func(*secretsmanager.Options)) (*secretsmanager.DescribeSecretOutput, error)
	RotateSecret(context.Context, *secretsmanager.RotateSecretInput,
		...func(*secretsmanager.Options)) (*secretsmanager.RotateSecretOutput, error)
	CancelRotateSecret(context.Context, *secretsmanager.CancelRotateSecretInput,
		...func(*secretsmanager.Options)) (*secretsmanager.CancelRotateSecretOutput, error)
}

func (r SecretRotationResource) Defaults() []defaults.Default {
	return []defaults.Default{defaults.NullableValue(r.RotateImmediately, true)}
}

func (r SecretRotationResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.SecretID, nil)).Message("secret-id is required"),
		constraint.Must(constraint.NotEquals(r.RotationRules, nil)).
			Message("rotation-rules is required"),
		constraint.ExactlyOneOf(r.RotationRules.AutomaticallyAfterDays,
			r.RotationRules.ScheduleExpression).
			Message("rotation-rules requires exactly one days or schedule-expression"),
		constraint.Must(constraint.AtLeast(r.RotationRules.AutomaticallyAfterDays, 1)).
			Message("automatically-after-days must be 1-1000"),
		constraint.Must(constraint.AtMost(r.RotationRules.AutomaticallyAfterDays, 1000)).
			Message("automatically-after-days must be 1-1000"),
		constraint.Must(constraint.IsMatch(r.RotationRules.Duration, `[0-9h]+`)).
			Message("duration must match [0-9h]+"),
		constraint.Must(constraint.IsMatch(r.RotationRules.ScheduleExpression,
			`[0-9A-Za-z\(\)#\?\*\-\/, ]+`)).Message("schedule-expression has no matching text"),
	}
}

func (*SecretRotationResource) ResourceDefinition() rotationDefinition {
	return rotationDefinition{
		SchemaVersion: 1,
		Validate: func(_ context.Context, r SecretRotationResource, _ *awsCfg) error {
			_, err := r.prepareRotation(r.SecretID)
			return err
		},
		Replace: runtime.Replacement[
			SecretRotationResource, *SecretRotationResourceOutput, *awsCfg,
		]{Fields: []runtime.AnyInputField[SecretRotationResource]{
			runtime.InputField(func(r *SecretRotationResource) *string { return &r.SecretID }),
		}},
		StableID: func(_ SecretRotationResource, out *SecretRotationResourceOutput) (string, error) {
			if out == nil || out.ARN == "" {
				return "", errors.New("missing secret rotation ARN")
			}
			return out.ARN, nil
		},
	}
}

func (r *SecretRotationResource) Create(ctx context.Context, cfg *awsCfg,
) (*SecretRotationResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createRotation(ctx, client, defaultRotationPolling())
}

func (r *SecretRotationResource) Read(ctx context.Context, cfg *awsCfg, prior rotationPrior,
) (*SecretRotationResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return readSecretRotation(ctx, client, rotationIdentity(prior))
}

func (r *SecretRotationResource) Update(ctx context.Context, cfg *awsCfg, prior rotationPrior,
) (*SecretRotationResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.updateRotation(ctx, client, prior, defaultRotationPolling())
}

func (r *SecretRotationResource) Delete(ctx context.Context, cfg *awsCfg, prior rotationPrior,
) error {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return err
	}
	return cancelSecretRotation(ctx, client, rotationIdentity(prior))
}

func rotationIdentity(prior rotationPrior) string {
	if prior.Outputs != nil && prior.Outputs.ARN != "" {
		return prior.Outputs.ARN
	}
	return prior.Inputs.SecretID
}

func (r *SecretRotationResource) prepareRotation(id string,
) (*secretsmanager.RotateSecretInput, error) {
	if !rotationLambdaARNPattern.MatchString(aws.ToString(r.RotationLambdaARN)) {
		return nil, errors.New("rotation-lambda-arn must be a valid ARN or empty")
	}
	in := &secretsmanager.RotateSecretInput{
		SecretId:          aws.String(id),
		RotateImmediately: aws.Bool(r.RotateImmediately == nil || *r.RotateImmediately),
		RotationRules:     &types.RotationRulesType{},
	}
	if aws.ToString(r.RotationLambdaARN) != "" {
		in.RotationLambdaARN = r.RotationLambdaARN
	}
	if aws.ToString(r.RotationRules.Duration) != "" {
		in.RotationRules.Duration = r.RotationRules.Duration
	}
	if aws.ToString(r.RotationRules.ScheduleExpression) != "" {
		in.RotationRules.ScheduleExpression = r.RotationRules.ScheduleExpression
	} else {
		in.RotationRules.AutomaticallyAfterDays = r.RotationRules.AutomaticallyAfterDays
	}
	return in, nil
}

func (r *SecretRotationResource) createRotation(ctx context.Context, client rotationClient,
	poll rotationPolling,
) (*SecretRotationResourceOutput, error) {
	in, err := r.prepareRotation(r.SecretID)
	if err != nil {
		return nil, err
	}
	snapshot, err := describeSecretRotation(ctx, client, r.SecretID)
	if err != nil {
		return nil, err
	}
	response, err := rotateSecret(ctx, client, in, false, poll)
	if err != nil {
		return nil, err
	}
	finish := func() (*SecretRotationResourceOutput, error) {
		if response == nil || aws.ToString(response.ARN) == "" {
			return nil, errors.New("rotate secret: missing ARN")
		}
		return readSecretRotation(ctx, client, aws.ToString(response.ARN))
	}
	out, err := finish()
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	id := aws.ToString(snapshot.ARN)
	if id == "" {
		id = r.SecretID
	}
	var cleanupErr error
	if aws.ToBool(snapshot.RotationEnabled) {
		restore := SecretRotationResource{SecretID: id, RotateImmediately: aws.Bool(false),
			RotationLambdaARN: snapshot.RotationLambdaARN}
		if rules := observedRotationRules(snapshot.RotationRules); rules != nil {
			restore.RotationRules = *rules
		}
		var restoreInput *secretsmanager.RotateSecretInput
		restoreInput, cleanupErr = restore.prepareRotation(id)
		if cleanupErr == nil {
			_, cleanupErr = rotateSecret(cleanupCtx, client, restoreInput, true, poll)
		}
	} else {
		cleanupErr = cancelSecretRotation(cleanupCtx, client, id)
	}
	if cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("restore secret rotation: %w", cleanupErr))
	}
	return nil, err
}

func (r *SecretRotationResource) updateRotation(ctx context.Context, client rotationClient,
	prior rotationPrior, poll rotationPolling,
) (*SecretRotationResourceOutput, error) {
	id := rotationIdentity(prior)
	in, err := r.prepareRotation(id)
	if err != nil {
		return nil, err
	}
	if r.rotationNeedsUpdate(prior) {
		if _, err := rotateSecret(ctx, client, in, true, poll); err != nil {
			return nil, err
		}
	}
	return readSecretRotation(ctx, client, id)
}

func (r *SecretRotationResource) rotationNeedsUpdate(prior rotationPrior) bool {
	if runtime.Changed(prior.Inputs.RotationLambdaARN, r.RotationLambdaARN) ||
		runtime.Changed(prior.Inputs.RotationRules, r.RotationRules) {
		return true
	}
	current := prior.Observed
	if current == nil {
		current = prior.Outputs
	}
	if current == nil || !current.RotationEnabled || current.RotationRules == nil {
		return true
	}
	if lambda := aws.ToString(r.RotationLambdaARN); lambda != "" &&
		lambda != current.RotationLambdaARN {
		return true
	}
	if prior.Outputs == nil || prior.Outputs.RotationRules == nil {
		return true
	}
	// Describe can replace an accepted day interval with a schedule and suppress its days member.
	accepted, got := prior.Outputs.RotationRules, current.RotationRules
	return runtime.Changed(accepted.AutomaticallyAfterDays, got.AutomaticallyAfterDays) ||
		runtime.Changed(accepted.ScheduleExpression, got.ScheduleExpression) ||
		aws.ToString(r.RotationRules.Duration) != "" &&
			runtime.Changed(accepted.Duration, got.Duration)
}

func describeSecretRotation(ctx context.Context, client rotationClient, id string,
) (*secretsmanager.DescribeSecretOutput, error) {
	response, err := client.DescribeSecret(ctx,
		&secretsmanager.DescribeSecretInput{SecretId: aws.String(id)})
	if isNotFound(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe secret rotation: %w", err)
	}
	if response == nil {
		return nil, errors.New("describe secret rotation: nil response")
	}
	if response.DeletedDate != nil {
		return nil, runtime.ErrNotFound
	}
	return response, nil
}

func readSecretRotation(ctx context.Context, client rotationClient, id string,
) (*SecretRotationResourceOutput, error) {
	response, err := describeSecretRotation(ctx, client, id)
	if err != nil {
		return nil, err
	}
	out := &SecretRotationResourceOutput{ARN: id, SecretID: id,
		RotationEnabled: aws.ToBool(response.RotationEnabled)}
	if out.RotationEnabled {
		out.RotationLambdaARN = aws.ToString(response.RotationLambdaARN)
		out.RotationRules = observedRotationRules(response.RotationRules)
	}
	return out, nil
}

func observedRotationRules(rules *types.RotationRulesType) *SecretRotationRules {
	if rules == nil {
		return nil
	}
	out := &SecretRotationRules{Duration: rules.Duration}
	if aws.ToString(rules.ScheduleExpression) != "" {
		out.ScheduleExpression = rules.ScheduleExpression
	} else if aws.ToInt64(rules.AutomaticallyAfterDays) != 0 {
		out.AutomaticallyAfterDays = rules.AutomaticallyAfterDays
	}
	return out
}

func cancelSecretRotation(ctx context.Context, client rotationClient, id string,
) error {
	_, err := client.CancelRotateSecret(ctx,
		&secretsmanager.CancelRotateSecretInput{SecretId: aws.String(id)})
	if err != nil {
		return fmt.Errorf("cancel secret rotation: %w", err)
	}
	return nil
}

func rotateSecret(ctx context.Context, client rotationClient, in *secretsmanager.RotateSecretInput,
	update bool, poll rotationPolling,
) (*secretsmanager.RotateSecretOutput, error) {
	token, err := secretVersionClientRequestToken()
	if err != nil {
		return nil, err
	}
	in.ClientRequestToken = aws.String(token)
	deadline := poll.now().Add(time.Minute)
	delay, graceUsed := 500*time.Millisecond, false
	var last error
	for {
		if err := ctx.Err(); err != nil {
			if last != nil {
				return nil, last
			}
			return nil, err
		}
		out, err := client.RotateSecret(ctx, in)
		if err == nil {
			return out, nil
		}
		last = fmt.Errorf("rotate secret: %w", err)
		var api smithy.APIError
		retry := errors.As(err, &api) && (api.ErrorCode() == "AccessDeniedException" ||
			update && api.ErrorCode() == "InvalidRequestException")
		if !retry {
			return nil, last
		}
		if !poll.now().Before(deadline) {
			if graceUsed {
				return nil, last
			}
			graceUsed = true
		}
		if err := poll.sleep(ctx, delay); err != nil {
			return nil, last
		}
		delay = min(2*delay, 10*time.Second)
	}
}

type rotationPolling struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

func defaultRotationPolling() rotationPolling {
	return rotationPolling{now: time.Now, sleep: func(ctx context.Context, delay time.Duration) error {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}}
}
