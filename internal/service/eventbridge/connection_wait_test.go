package eventbridge

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type connectionFakeClock struct {
	now     time.Time
	offsets []time.Duration
	delays  []time.Duration
	onSleep func(time.Duration) error
}

func (c *connectionFakeClock) clock() connectionClock {
	return connectionClock{now: func() time.Time { return c.now },
		sleep: func(ctx context.Context, delay time.Duration) error {
			c.delays = append(c.delays, delay)
			c.now = c.now.Add(delay)
			if c.onSleep != nil {
				return c.onSleep(delay)
			}
			return context.Cause(ctx)
		}}
}

func TestConnectionWaitSchedule(t *testing.T) {
	for _, budget := range []time.Duration{20 * time.Minute, 2 * time.Minute} {
		for _, honorsDeadline := range []bool{false, true} {
			t.Run(fmt.Sprint(budget, honorsDeadline), func(t *testing.T) {
				start := time.Now()
				clock := &connectionFakeClock{now: start}
				operation, pending := "create", "CREATING"
				if budget == 2*time.Minute {
					operation, pending = "delete", "DELETING"
				}
				f := &connectionFake{read: func(ctx context.Context) (
					*eventbridge.DescribeConnectionOutput, error,
				) {
					elapsed := clock.now.Sub(start)
					clock.offsets = append(clock.offsets, elapsed)
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					assert.InDelta(t, max(budget-elapsed, 0).Seconds(), time.Until(deadline).Seconds(), .05)
					if honorsDeadline && elapsed >= budget {
						return nil, fmt.Errorf("callback: %w", context.DeadlineExceeded)
					}
					return &eventbridge.DescribeConnectionOutput{
						ConnectionState: types.ConnectionState(pending),
						StateReason:     aws.String("private reason")}, nil
				}}
				out, err := waitConnection(t.Context(), f, "test", operation, budget, clock.clock())
				assert.Nil(t, out)
				var timeout *connectionTimeoutError
				require.ErrorAs(t, err, &timeout)
				assert.Equal(t, pending, timeout.LastState)
				assert.NotContains(t, err.Error(), "private reason")
				if honorsDeadline {
					require.ErrorIs(t, timeout.LastError, context.DeadlineExceeded)
				} else {
					assert.Nil(t, timeout.LastError)
				}
				want := []time.Duration{0, 200 * time.Millisecond, 600 * time.Millisecond,
					1400 * time.Millisecond, 3 * time.Second, 6200 * time.Millisecond, 12600 * time.Millisecond}
				last := budget + 12600*time.Millisecond
				if honorsDeadline {
					last -= 10 * time.Second
				}
				for offset := 22600 * time.Millisecond; offset <= last; offset += 10 * time.Second {
					want = append(want, offset)
				}
				assert.Equal(t, want, clock.offsets)
				var sleeps []time.Duration
				for i := 1; i < len(want); i++ {
					sleeps = append(sleeps, want[i]-want[i-1])
				}
				assert.Equal(t, sleeps, clock.delays)
			})
		}
	}
}

func TestConnectionWaitStateMatrix(t *testing.T) {
	all := []string{"CREATING", "UPDATING", "AUTHORIZING", "DEAUTHORIZING", "DELETING",
		"AUTHORIZED", "DEAUTHORIZED", "ACTIVE", "FAILED_CONNECTIVITY", "UNKNOWN"}
	for _, operation := range []string{"create", "update", "delete"} {
		for _, state := range all {
			t.Run(operation+state, func(t *testing.T) {
				clock := &connectionFakeClock{now: time.Now()}
				calls := 0
				f := &connectionFake{read: func(context.Context) (
					*eventbridge.DescribeConnectionOutput, error,
				) {
					calls++
					if calls > 1 {
						if operation == "delete" {
							return nil, nil
						}
						return &eventbridge.DescribeConnectionOutput{ConnectionState: "ACTIVE"}, nil
					}
					return &eventbridge.DescribeConnectionOutput{ConnectionState: types.ConnectionState(state),
						StateReason: aws.String("diagnostic")}, nil
				}}
				out, err := waitConnection(t.Context(), f, "test", operation, time.Minute, clock.clock())
				pending := operation == "create" && (state == "CREATING" || state == "AUTHORIZING") ||
					operation == "update" &&
						(state == "UPDATING" || state == "AUTHORIZING" || state == "DEAUTHORIZING") ||
					operation == "delete" && state == "DELETING"
				success := operation != "delete" &&
					(state == "AUTHORIZED" || state == "DEAUTHORIZED" || state == "ACTIVE")
				if pending || success {
					require.NoError(t, err)
					if pending {
						assert.Equal(t, []time.Duration{200 * time.Millisecond}, clock.delays)
					}
				} else {
					var unexpected *connectionUnexpectedStateError
					require.ErrorAs(t, err, &unexpected)
					assert.Equal(t, state, unexpected.State)
					require.ErrorContains(t, err, "diagnostic")
					assert.Equal(t, types.ConnectionState(state), out.ConnectionState)
				}
			})
		}
	}
}

func TestConnectionWaitMissing(t *testing.T) {
	for _, typed := range []bool{false, true} {
		for _, reset := range []bool{false, true} {
			clock := &connectionFakeClock{now: time.Now()}
			calls := 0
			f := &connectionFake{read: func(context.Context) (
				*eventbridge.DescribeConnectionOutput, error,
			) {
				calls++
				if reset && calls == 21 {
					return &eventbridge.DescribeConnectionOutput{ConnectionState: "AUTHORIZING"}, nil
				}
				if reset && calls == 42 {
					return &eventbridge.DescribeConnectionOutput{ConnectionState: "AUTHORIZED"}, nil
				}
				if typed {
					return nil, &types.ResourceNotFoundException{}
				}
				return nil, nil
			}}
			out, err := waitConnection(t.Context(), f, "test", "create", 20*time.Minute, clock.clock())
			if reset {
				require.NoError(t, err)
				assert.Equal(t, types.ConnectionStateAuthorized, out.ConnectionState)
			} else {
				var missing *connectionNotFoundError
				require.ErrorAs(t, err, &missing)
			}
			want := []time.Duration{200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond,
				1600 * time.Millisecond, 3200 * time.Millisecond, 6400 * time.Millisecond}
			checks := 21
			if reset {
				checks = 42
			}
			for i := 7; i < checks; i++ {
				want = append(want, 10*time.Second)
			}
			assert.Equal(t, want, clock.delays)
		}
	}
}

func TestConnectionWaitTerminationPrecedence(t *testing.T) {
	failure, cause := errors.New("callback failed"), errors.New("caller stopped")
	for _, expired := range []bool{false, true} {
		for _, cancelParent := range []bool{false, true} {
			for _, result := range []string{
				"deadline", "canceled", "ordinary", "target", "unexpected", "missing-delete",
			} {
				t.Run(fmt.Sprint(expired, cancelParent, result), func(t *testing.T) {
					clock := &connectionFakeClock{now: time.Now()}
					ctx, cancel := context.WithCancelCause(t.Context())
					defer cancel(nil)
					calls := 0
					f := &connectionFake{read: func(context.Context) (
						*eventbridge.DescribeConnectionOutput, error,
					) {
						calls++
						if calls == 1 {
							return &eventbridge.DescribeConnectionOutput{ConnectionState: "CREATING"}, nil
						}
						if expired {
							clock.now = clock.now.Add(time.Hour)
						}
						if cancelParent {
							cancel(cause)
						}
						switch result {
						case "deadline":
							return nil, fmt.Errorf("wrapped: %w", context.DeadlineExceeded)
						case "canceled":
							return nil, context.Canceled
						case "ordinary":
							return nil, failure
						case "target":
							return &eventbridge.DescribeConnectionOutput{ConnectionState: "AUTHORIZED"}, nil
						case "unexpected":
							return &eventbridge.DescribeConnectionOutput{ConnectionState: "FAILED_CONNECTIVITY"}, nil
						default:
							return nil, nil
						}
					}}
					operation := "create"
					if result == "missing-delete" {
						operation = "delete"
						// The first response must be pending for deletion.
						read := f.read
						f.read = func(ctx context.Context) (
							*eventbridge.DescribeConnectionOutput, error,
						) {
							out, err := read(ctx)
							if calls == 1 {
								out.ConnectionState = "DELETING"
							}
							return out, err
						}
					}
					out, err := waitConnection(ctx, f, "test", operation, time.Minute, clock.clock())
					switch result {
					case "deadline":
						assert.Nil(t, out)
						if expired {
							var timeout *connectionTimeoutError
							require.ErrorAs(t, err, &timeout)
							require.ErrorIs(t, timeout.LastError, context.DeadlineExceeded)
							assert.Equal(t, "CREATING", timeout.LastState)
						} else if cancelParent {
							require.ErrorIs(t, err, cause)
						} else {
							require.NoError(t, err)
						}
					case "canceled":
						require.ErrorIs(t, err, context.Canceled)
					case "ordinary":
						require.ErrorIs(t, err, failure)
					case "unexpected":
						var unexpected *connectionUnexpectedStateError
						require.ErrorAs(t, err, &unexpected)
					default:
						require.NoError(t, err)
					}
				})
			}
		}
	}
}

func TestConnectionWaitCancellationAfterSleep(t *testing.T) {
	for _, test := range []struct {
		name   string
		budget time.Duration
	}{
		{name: "budget remains", budget: time.Minute},
		{name: "budget exhausted", budget: 200 * time.Millisecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			cause := errors.New("caller stopped during sleep")
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			clock := &connectionFakeClock{now: time.Now()}
			clock.onSleep = func(time.Duration) error {
				cancel(cause)
				return nil
			}
			pending := &eventbridge.DescribeConnectionOutput{
				Name:            aws.String("test"),
				ConnectionArn:   aws.String("arn:aws:events:us-east-1:123456789012:connection/test/id"),
				ConnectionState: types.ConnectionStateCreating,
				StateReason:     aws.String("private pending reason"),
			}
			calls := 0
			f := &connectionFake{read: func(context.Context) (
				*eventbridge.DescribeConnectionOutput, error,
			) {
				calls++
				if calls == 1 {
					return pending, nil
				}
				return &eventbridge.DescribeConnectionOutput{
					ConnectionState: types.ConnectionStateAuthorized}, nil
			}}
			out, err := waitConnection(ctx, f, "test", "create", test.budget, clock.clock())
			assert.Equal(t, []any{
				&eventbridge.DescribeConnectionInput{Name: aws.String("test")},
			}, f.calls)
			assert.Equal(t, []time.Duration{200 * time.Millisecond}, clock.delays)
			if test.budget == time.Minute {
				assert.Equal(t, pending, out)
				require.ErrorIs(t, err, cause)
				assert.Same(t, cause, err)
			} else {
				assert.Nil(t, out)
				var timeout *connectionTimeoutError
				require.ErrorAs(t, err, &timeout)
				assert.Equal(t, &connectionTimeoutError{LastState: "CREATING"}, timeout)
				assert.EqualError(t, err,
					`wait for connection test create: connection wait timed out; last state "CREATING": <nil>`)
				assert.NotErrorIs(t, err, cause)
			}
		})
	}
}

func TestConnectionWaitCancellationAndOverrun(t *testing.T) {
	cause := errors.New("canceled by caller")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)
	f := &connectionFake{}
	out, err := waitConnection(ctx, f, "test", "create", time.Minute, realConnectionClock())
	require.ErrorIs(t, err, cause)
	assert.Nil(t, out)
	assert.Empty(t, f.calls)
	for _, exhausted := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(t.Context())
		clock := &connectionFakeClock{now: time.Now()}
		pending := &eventbridge.DescribeConnectionOutput{ConnectionState: "CREATING"}
		f := &connectionFake{read: func(context.Context) (
			*eventbridge.DescribeConnectionOutput, error,
		) {
			return pending, nil
		}}
		clock.onSleep = func(time.Duration) error {
			cancel(cause)
			if exhausted {
				clock.now = clock.now.Add(time.Hour)
			}
			return cause
		}
		out, err := waitConnection(ctx, f, "test", "create", time.Minute, clock.clock())
		if exhausted {
			var timeout *connectionTimeoutError
			require.ErrorAs(t, err, &timeout)
			assert.Nil(t, out)
		} else {
			require.ErrorIs(t, err, cause)
			assert.Equal(t, pending, out)
		}
		assert.Equal(t, []any{&eventbridge.DescribeConnectionInput{Name: aws.String("test")}}, f.calls)
	}
	clock := &connectionFakeClock{now: time.Now()}
	start := clock.now
	f = &connectionFake{read: func(ctx context.Context) (
		*eventbridge.DescribeConnectionOutput, error,
	) {
		clock.offsets = append(clock.offsets, clock.now.Sub(start))
		clock.now = clock.now.Add(2 * time.Minute)
		return &eventbridge.DescribeConnectionOutput{ConnectionState: "CREATING"}, nil
	}}
	_, err = waitConnection(t.Context(), f, "test", "create", time.Minute, clock.clock())
	var timeout *connectionTimeoutError
	require.ErrorAs(t, err, &timeout)
	assert.Equal(t, []time.Duration{0, 2*time.Minute + 200*time.Millisecond}, clock.offsets)
	assert.Equal(t, []time.Duration{200 * time.Millisecond}, clock.delays)
}
