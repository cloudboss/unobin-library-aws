package secretsmanager

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/smithy-go"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

const rotationARN = "arn:aws:secretsmanager:us-east-1:123456789012:secret:test"

type rotationStub struct {
	calls     []string
	rotations []*secretsmanager.RotateSecretInput
	get       func(context.Context, *secretsmanager.DescribeSecretInput,
	) (*secretsmanager.DescribeSecretOutput, error)
	rotate func(context.Context, *secretsmanager.RotateSecretInput,
	) (*secretsmanager.RotateSecretOutput, error)
	cancel func(context.Context, *secretsmanager.CancelRotateSecretInput) error
}

func (s *rotationStub) DescribeSecret(ctx context.Context, in *secretsmanager.DescribeSecretInput,
	_ ...func(*secretsmanager.Options),
) (*secretsmanager.DescribeSecretOutput, error) {
	s.calls = append(s.calls, "describe:"+aws.ToString(in.SecretId))
	if s.get != nil {
		return s.get(ctx, in)
	}
	return &secretsmanager.DescribeSecretOutput{ARN: aws.String(rotationARN)}, nil
}
func (s *rotationStub) RotateSecret(ctx context.Context, in *secretsmanager.RotateSecretInput,
	_ ...func(*secretsmanager.Options),
) (*secretsmanager.RotateSecretOutput, error) {
	s.calls = append(s.calls, "rotate:"+aws.ToString(in.SecretId))
	copy := *in
	if in.ClientRequestToken != nil {
		copy.ClientRequestToken = aws.String(*in.ClientRequestToken)
	}
	s.rotations = append(s.rotations, &copy)
	if s.rotate != nil {
		return s.rotate(ctx, in)
	}
	return &secretsmanager.RotateSecretOutput{ARN: aws.String(rotationARN)}, nil
}
func (s *rotationStub) CancelRotateSecret(ctx context.Context,
	in *secretsmanager.CancelRotateSecretInput, _ ...func(*secretsmanager.Options),
) (*secretsmanager.CancelRotateSecretOutput, error) {
	s.calls = append(s.calls, "cancel:"+aws.ToString(in.SecretId))
	if s.cancel != nil {
		return nil, s.cancel(ctx, in)
	}
	return &secretsmanager.CancelRotateSecretOutput{}, nil
}

type rotationClock struct {
	now    time.Time
	delays []time.Duration
}

func (c *rotationClock) polling() rotationPolling {
	return rotationPolling{now: func() time.Time { return c.now },
		sleep: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.delays = append(c.delays, d)
			c.now = c.now.Add(d)
			return nil
		}}
}

func rotationResource() *SecretRotationResource {
	return &SecretRotationResource{SecretID: "alias",
		RotationRules: SecretRotationRules{AutomaticallyAfterDays: aws.Int64(1)}}
}

func TestSecretRotationPreparation(t *testing.T) {
	for _, flag := range []*bool{nil, aws.Bool(true), aws.Bool(false)} {
		for _, lambda := range []*string{nil, aws.String(""), aws.String("arn:aws:s3:::bucket")} {
			for _, duration := range []*string{nil, aws.String(""), aws.String("2h")} {
				r := rotationResource()
				r.RotateImmediately, r.RotationLambdaARN = flag, lambda
				r.RotationRules.Duration = duration
				got, err := r.prepareRotation("saved")
				require.NoError(t, err)
				want := &secretsmanager.RotateSecretInput{SecretId: aws.String("saved"),
					RotateImmediately: aws.Bool(flag == nil || *flag),
					RotationRules:     &types.RotationRulesType{AutomaticallyAfterDays: aws.Int64(1)}}
				if aws.ToString(lambda) != "" {
					want.RotationLambdaARN = lambda
				}
				if aws.ToString(duration) != "" {
					want.RotationRules.Duration = duration
				}
				require.Equal(t, want, got)
			}
		}
	}
	r := rotationResource()
	r.RotationRules.ScheduleExpression = aws.String("rate(12 hours)")
	in, err := r.prepareRotation("saved")
	require.NoError(t, err)
	require.Equal(t, &types.RotationRulesType{ScheduleExpression: aws.String("rate(12 hours)")},
		in.RotationRules)
	for _, accepted := range []string{"", "arn:aws::::resource", "arn:aws:s3:::bucket",
		"arn:aws-cn:x:cn-north-1:aws:r", "arn:aws-gov:x:eusc-de-east-1:aws-managed:r",
		"arn:aws:x::third-party:r", "arn:aws:x::aws-marketplace:r",
		"arn:aws:x::partner-managed:r", "arn:aws:x::cw1234567890:r\ncontinued"} {
		r.RotationLambdaARN = &accepted
		_, err := r.prepareRotation("saved")
		require.NoError(t, err, accepted)
	}
	for _, invalid := range []string{"INVALID", "ARN:aws:x:::r", "arn:other:x:::r",
		"arn:aws-X:x:::r", "arn:aws:x:US-east-1::r", "arn:aws:x:us-east-123::r",
		"arn:aws:x::123:r", "arn:aws:x:::"} {
		r.RotationLambdaARN = &invalid
		_, err := r.prepareRotation("saved")
		require.ErrorContains(t, err, "rotation-lambda-arn", invalid)
		client := &rotationStub{}
		_, err = r.createRotation(t.Context(), client, (&rotationClock{}).polling())
		require.Error(t, err)
		require.Empty(t, client.calls)
	}
}

func TestSecretRotationRead(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response *secretsmanager.DescribeSecretOutput
		err      error
		want     *SecretRotationResourceOutput
		missing  bool
	}{
		{name: "disabled", response: &secretsmanager.DescribeSecretOutput{
			RotationLambdaARN: aws.String("ignored"), RotationRules: &types.RotationRulesType{}},
			want: &SecretRotationResourceOutput{ARN: rotationARN, SecretID: rotationARN}},
		{name: "enabled nil rules", response: &secretsmanager.DescribeSecretOutput{
			RotationEnabled: aws.Bool(true), RotationLambdaARN: aws.String("function")},
			want: &SecretRotationResourceOutput{ARN: rotationARN, SecretID: rotationARN,
				RotationEnabled: true, RotationLambdaARN: "function"}},
		{name: "schedule wins", response: &secretsmanager.DescribeSecretOutput{
			RotationEnabled: aws.Bool(true), RotationRules: &types.RotationRulesType{
				AutomaticallyAfterDays: aws.Int64(5), ScheduleExpression: aws.String("rate(5 days)"),
				Duration: aws.String("")}},
			want: &SecretRotationResourceOutput{ARN: rotationARN, SecretID: rotationARN,
				RotationEnabled: true, RotationRules: &SecretRotationRules{
					ScheduleExpression: aws.String("rate(5 days)"), Duration: aws.String("")}}},
		{name: "zero days", response: &secretsmanager.DescribeSecretOutput{
			RotationEnabled: aws.Bool(true), RotationRules: &types.RotationRulesType{
				AutomaticallyAfterDays: aws.Int64(0), ScheduleExpression: aws.String("")}},
			want: &SecretRotationResourceOutput{ARN: rotationARN, SecretID: rotationARN,
				RotationEnabled: true, RotationRules: &SecretRotationRules{}}},
		{name: "days", response: &secretsmanager.DescribeSecretOutput{
			RotationEnabled: aws.Bool(true), RotationRules: &types.RotationRulesType{
				AutomaticallyAfterDays: aws.Int64(1000), Duration: aws.String("2h")}},
			want: &SecretRotationResourceOutput{ARN: rotationARN, SecretID: rotationARN,
				RotationEnabled: true, RotationRules: &SecretRotationRules{
					AutomaticallyAfterDays: aws.Int64(1000), Duration: aws.String("2h")}}},
		{name: "missing", err: fmt.Errorf("wrapped: %w", &types.ResourceNotFoundException{}),
			missing: true},
		{name: "deleted", response: &secretsmanager.DescribeSecretOutput{
			DeletedDate: aws.Time(time.Now())}, missing: true},
		{name: "nil"},
		{name: "other", err: errors.New("failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &rotationStub{get: func(context.Context, *secretsmanager.DescribeSecretInput,
			) (*secretsmanager.DescribeSecretOutput, error) {
				return tc.response, tc.err
			}}
			got, err := readSecretRotation(t.Context(), client, rotationARN)
			if tc.want != nil {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			} else if tc.missing {
				require.ErrorIs(t, err, runtime.ErrNotFound)
			} else {
				require.Error(t, err)
				require.NotErrorIs(t, err, runtime.ErrNotFound)
			}
			require.Equal(t, []string{"describe:" + rotationARN}, client.calls)
		})
	}
}

func TestSecretRotationRetry(t *testing.T) {
	for _, update := range []bool{false, true} {
		for _, code := range []string{"AccessDeniedException", "InvalidRequestException", "Other"} {
			t.Run(fmt.Sprint(update, code), func(t *testing.T) {
				clock := &rotationClock{}
				var attempts []time.Duration
				failure := fmt.Errorf("wrapped: %w", &smithy.GenericAPIError{Code: code})
				client := &rotationStub{rotate: func(ctx context.Context,
					in *secretsmanager.RotateSecretInput,
				) (*secretsmanager.RotateSecretOutput, error) {
					_, bounded := ctx.Deadline()
					require.False(t, bounded)
					attempts = append(attempts, clock.now.Sub(time.Time{}))
					return nil, failure
				}}
				in := &secretsmanager.RotateSecretInput{ClientRequestToken: aws.String("stable")}
				_, err := rotateSecret(t.Context(), client, in, update, clock.polling())
				require.ErrorIs(t, err, failure)
				want := []time.Duration{0}
				if code == "AccessDeniedException" || update && code == "InvalidRequestException" {
					for _, millis := range []int{500, 1500, 3500, 7500, 15500, 25500, 35500, 45500,
						55500, 65500, 75500} {
						want = append(want, time.Duration(millis)*time.Millisecond)
					}
				}
				require.Equal(t, want, attempts)
				for _, got := range client.rotations {
					require.Equal(t, in, got)
				}
			})
		}
	}
}

func TestSecretRotationRetryCancellationAndLongCalls(t *testing.T) {
	for _, duration := range []time.Duration{0, 61 * time.Second, 90 * time.Second} {
		clock := &rotationClock{}
		failure := &smithy.GenericAPIError{Code: "AccessDeniedException"}
		var attempts []time.Duration
		client := &rotationStub{rotate: func(context.Context, *secretsmanager.RotateSecretInput,
		) (*secretsmanager.RotateSecretOutput, error) {
			attempts = append(attempts, clock.now.Sub(time.Time{}))
			clock.now = clock.now.Add(duration)
			return nil, failure
		}}
		if duration > 0 {
			_, err := rotateSecret(t.Context(), client, &secretsmanager.RotateSecretInput{}, false,
				clock.polling())
			require.ErrorIs(t, err, failure)
			require.Equal(t, []time.Duration{0, duration + 500*time.Millisecond}, attempts)
			continue
		}
		ctx, cancel := context.WithCancel(t.Context())
		poll := clock.polling()
		poll.sleep = func(context.Context, time.Duration) error { cancel(); return ctx.Err() }
		_, err := rotateSecret(ctx, client, &secretsmanager.RotateSecretInput{}, false, poll)
		require.ErrorIs(t, err, failure)
		require.Equal(t, []time.Duration{0}, attempts)
		client.calls = nil
		_, err = rotateSecret(ctx, client, &secretsmanager.RotateSecretInput{}, false, poll)
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, client.calls)
	}
}

func TestSecretRotationRetryGraceSuccess(t *testing.T) {
	clock := &rotationClock{}
	var attempts []time.Duration
	client := &rotationStub{rotate: func(context.Context, *secretsmanager.RotateSecretInput,
	) (*secretsmanager.RotateSecretOutput, error) {
		attempts = append(attempts, clock.now.Sub(time.Time{}))
		if len(attempts) == 12 {
			return &secretsmanager.RotateSecretOutput{ARN: aws.String(rotationARN)}, nil
		}
		return nil, &smithy.GenericAPIError{Code: "AccessDeniedException"}
	}}
	out, err := rotateSecret(t.Context(), client, &secretsmanager.RotateSecretInput{}, false,
		clock.polling())
	require.NoError(t, err)
	require.Equal(t, &secretsmanager.RotateSecretOutput{ARN: aws.String(rotationARN)}, out)
	require.Equal(t, []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond,
		3500 * time.Millisecond, 7500 * time.Millisecond, 15500 * time.Millisecond,
		25500 * time.Millisecond, 35500 * time.Millisecond, 45500 * time.Millisecond,
		55500 * time.Millisecond, 65500 * time.Millisecond, 75500 * time.Millisecond}, attempts)
}

func TestSecretRotationCreateAndRecovery(t *testing.T) {
	for _, mode := range []string{"success", "snapshot-error", "snapshot-nil", "read-error",
		"read-absent", "response-nil", "response-empty", "enabled", "recovery-error", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			r := rotationResource()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure, cleanupFailure := errors.New("describe failed"), errors.New("restore failed")
			client := &rotationStub{}
			client.get = func(_ context.Context, _ *secretsmanager.DescribeSecretInput,
			) (*secretsmanager.DescribeSecretOutput, error) {
				if len(client.calls) == 1 {
					if mode == "snapshot-error" {
						return nil, failure
					}
					if mode == "snapshot-nil" {
						return nil, nil
					}
					return &secretsmanager.DescribeSecretOutput{ARN: aws.String(rotationARN),
						RotationEnabled:   aws.Bool(mode == "enabled"),
						RotationLambdaARN: aws.String("arn:aws:lambda:::function:previous"),
						RotationRules: &types.RotationRulesType{AutomaticallyAfterDays: aws.Int64(9),
							ScheduleExpression: aws.String("rate(9 days)"), Duration: aws.String("2h")}}, nil
				}
				if mode == "success" {
					return &secretsmanager.DescribeSecretOutput{}, nil
				}
				if mode == "read-absent" {
					return nil, &types.ResourceNotFoundException{}
				}
				return nil, failure
			}
			client.rotate = func(ctx context.Context, in *secretsmanager.RotateSecretInput,
			) (*secretsmanager.RotateSecretOutput, error) {
				if len(client.rotations) > 1 {
					require.NoError(t, ctx.Err())
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.InDelta(t, 120, time.Until(deadline).Seconds(), 2)
					return &secretsmanager.RotateSecretOutput{}, nil
				}
				if mode == "canceled" {
					cancel()
				}
				if mode == "response-nil" {
					return nil, nil
				}
				if mode == "response-empty" {
					return &secretsmanager.RotateSecretOutput{}, nil
				}
				return &secretsmanager.RotateSecretOutput{ARN: aws.String(rotationARN)}, nil
			}
			client.cancel = func(ctx context.Context, _ *secretsmanager.CancelRotateSecretInput) error {
				require.NoError(t, ctx.Err())
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 120, time.Until(deadline).Seconds(), 2)
				if mode == "recovery-error" {
					return cleanupFailure
				}
				return nil
			}
			out, err := r.createRotation(ctx, client, (&rotationClock{}).polling())
			if mode == "success" {
				require.NoError(t, err)
				require.Equal(t, &SecretRotationResourceOutput{ARN: rotationARN,
					SecretID: rotationARN}, out)
				require.Equal(t, []string{"describe:alias", "rotate:alias", "describe:" + rotationARN},
					client.calls)
				return
			}
			require.Error(t, err)
			require.Nil(t, out)
			if mode == "snapshot-error" || mode == "snapshot-nil" {
				require.Equal(t, []string{"describe:alias"}, client.calls)
				return
			}
			if mode == "enabled" {
				require.ErrorIs(t, err, failure)
				restore := *client.rotations[1]
				require.NotEqual(t, client.rotations[0].ClientRequestToken, restore.ClientRequestToken)
				require.NotEmpty(t, aws.ToString(restore.ClientRequestToken))
				restore.ClientRequestToken = nil
				require.Equal(t, secretsmanager.RotateSecretInput{SecretId: aws.String(rotationARN),
					RotateImmediately: aws.Bool(false),
					RotationLambdaARN: aws.String("arn:aws:lambda:::function:previous"),
					RotationRules: &types.RotationRulesType{ScheduleExpression: aws.String("rate(9 days)"),
						Duration: aws.String("2h")}}, restore)
			} else {
				require.Equal(t, "cancel:"+rotationARN, client.calls[len(client.calls)-1])
			}
			if mode == "recovery-error" {
				require.ErrorIs(t, err, failure)
				require.ErrorIs(t, err, cleanupFailure)
			}
		})
	}
}

func TestSecretRotationUpdatesAndTokens(t *testing.T) {
	r := rotationResource()
	prior := rotationPrior{Inputs: *rotationResource(), Outputs: &SecretRotationResourceOutput{
		ARN: rotationARN, SecretID: rotationARN, RotationEnabled: true,
		RotationRules: &SecretRotationRules{AutomaticallyAfterDays: aws.Int64(1),
			Duration: aws.String("24h")}, RotationLambdaARN: "remote-managed"}}
	for _, mode := range []string{"unchanged", "immediate", "duration-removed", "lambda-removed",
		"disabled-drift", "rules-drift", "lambda-change", "duration-change", "rules-change"} {
		t.Run(mode, func(t *testing.T) {
			input, old := *r, prior
			switch mode {
			case "immediate":
				input.RotateImmediately = aws.Bool(false)
			case "duration-removed":
				old.Inputs.RotationRules.Duration = aws.String("24h")
			case "lambda-removed":
				old.Inputs.RotationLambdaARN = aws.String("remote-managed")
			case "disabled-drift":
				old.Observed = &SecretRotationResourceOutput{ARN: rotationARN}
			case "rules-drift":
				old.Observed = &SecretRotationResourceOutput{ARN: rotationARN,
					RotationEnabled: true, RotationRules: &SecretRotationRules{
						AutomaticallyAfterDays: aws.Int64(9)}}
			case "lambda-change":
				input.RotationLambdaARN = aws.String("arn:aws:s3:::bucket")
			case "duration-change":
				input.RotationRules.Duration = aws.String("2h")
			case "rules-change":
				input.RotationRules.AutomaticallyAfterDays = aws.Int64(5)
			}
			client := &rotationStub{}
			_, err := input.updateRotation(t.Context(), client, old, (&rotationClock{}).polling())
			require.NoError(t, err)
			want := []string{"describe:" + rotationARN}
			if mode != "unchanged" && mode != "immediate" {
				want = append([]string{"rotate:" + rotationARN}, want...)
				in := *client.rotations[0]
				require.NotEmpty(t, aws.ToString(in.ClientRequestToken))
				in.ClientRequestToken = nil
				expected, err := input.prepareRotation(rotationARN)
				require.NoError(t, err)
				require.Equal(t, *expected, in)
			}
			require.Equal(t, want, client.calls)
		})
	}
	client := &rotationStub{}
	for range 2 {
		_, err := r.createRotation(t.Context(), client, (&rotationClock{}).polling())
		require.NoError(t, err)
	}
	require.NotEqual(t, client.rotations[0].ClientRequestToken, client.rotations[1].ClientRequestToken)
}

func TestSecretRotationAcceptedScheduleBaseline(t *testing.T) {
	for _, mode := range []string{"unchanged", "immediate", "days", "mode", "schedule-drift"} {
		t.Run(mode, func(t *testing.T) {
			r := rotationResource()
			accepted := &SecretRotationResourceOutput{ARN: rotationARN, RotationEnabled: true,
				RotationRules: &SecretRotationRules{ScheduleExpression: aws.String("rate(1 day)"),
					Duration: aws.String("24h")}}
			observed := *accepted
			prior := rotationPrior{Inputs: *r, Outputs: accepted, Observed: &observed}
			switch mode {
			case "immediate":
				r.RotateImmediately = aws.Bool(false)
			case "days":
				r.RotationRules.AutomaticallyAfterDays = aws.Int64(2)
			case "mode":
				r.RotationRules.AutomaticallyAfterDays = nil
				r.RotationRules.ScheduleExpression = aws.String("rate(1 day)")
			case "schedule-drift":
				observed.RotationRules = &SecretRotationRules{
					ScheduleExpression: aws.String("rate(9 days)")}
			}
			client := &rotationStub{}
			_, err := r.updateRotation(t.Context(), client, prior, (&rotationClock{}).polling())
			require.NoError(t, err)
			want := []string{"describe:" + rotationARN}
			if mode != "unchanged" && mode != "immediate" {
				want = append([]string{"rotate:" + rotationARN}, want...)
			}
			require.Equal(t, want, client.calls)
		})
	}
}

func TestSecretRotationDelete(t *testing.T) {
	for _, failure := range []error{nil, &types.ResourceNotFoundException{},
		&types.InvalidRequestException{}, &smithy.GenericAPIError{Code: "AccessDeniedException"}} {
		client := &rotationStub{cancel: func(context.Context,
			*secretsmanager.CancelRotateSecretInput) error {
			return failure
		}}
		err := cancelSecretRotation(t.Context(), client, rotationARN)
		require.ErrorIs(t, err, failure)
		require.Equal(t, []string{"cancel:" + rotationARN}, client.calls)
	}
}
