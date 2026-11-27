package ssm

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type documentFakeClock struct {
	time    time.Time
	probes  []time.Duration
	budgets []time.Duration
	sleeps  []time.Duration
	start   time.Time
	cancel  context.CancelFunc
}

func (f *documentFakeClock) clock() documentClock {
	f.start = time.Now()
	f.time = f.start
	return documentClock{now: func() time.Time { return f.time },
		sleep: func(ctx context.Context, d time.Duration) error {
			f.sleeps = append(f.sleeps, d)
			if f.cancel != nil {
				f.cancel()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			f.time = f.time.Add(d)
			return nil
		}}
}

func (f *documentFakeClock) probe(ctx context.Context) {
	f.probes = append(f.probes, f.time.Sub(f.start))
	deadline, ok := ctx.Deadline()
	if !ok {
		panic("missing request deadline")
	}
	f.budgets = append(f.budgets, time.Until(deadline).Round(time.Millisecond))
}

func TestDocumentWaitTiming(t *testing.T) {
	for _, terminal := range []string{"pending", "deadline", "Active", "error", "Failed"} {
		t.Run(terminal, func(t *testing.T) {
			f := &documentFakeClock{}
			clock := f.clock()
			apiErr := errors.New("api error")
			err := documentWait(t.Context(), false, func(ctx context.Context) (string, string, error) {
				f.probe(ctx)
				if f.time.Sub(f.start) >= 120*time.Second {
					switch terminal {
					case "deadline":
						return "", "", context.DeadlineExceeded
					case "Active":
						return "Active", "", nil
					case "error":
						return "", "", apiErr
					case "Failed":
						return "Failed", "bad document", nil
					}
				}
				return "Creating", "", nil
			}, clock)
			want := []time.Duration{0, 200 * time.Millisecond, 600 * time.Millisecond,
				1400 * time.Millisecond, 3 * time.Second, 6200 * time.Millisecond, 12600 * time.Millisecond}
			for d := 22600 * time.Millisecond; d <= 122600*time.Millisecond; d += 10 * time.Second {
				want = append(want, d)
			}
			switch terminal {
			case "pending":
				want = append(want, 132600*time.Millisecond)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, `last state "Creating"`)
			case "deadline":
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, `last state "Creating"`)
			case "Active":
				require.NoError(t, err)
			case "error":
				require.ErrorIs(t, err, apiErr)
			case "Failed":
				require.ErrorContains(t, err, "bad document")
			}
			require.Equal(t, want, f.probes)
			wantBudgets := make([]time.Duration, len(want))
			for i, at := range want {
				wantBudgets[i] = max(120*time.Second-at, 0)
			}
			require.Equal(t, wantBudgets, f.budgets)
			wantSleeps := []time.Duration{200 * time.Millisecond, 400 * time.Millisecond,
				800 * time.Millisecond, 1600 * time.Millisecond, 3200 * time.Millisecond,
				6400 * time.Millisecond}
			for len(wantSleeps) < len(want)-1 {
				wantSleeps = append(wantSleeps, 10*time.Second)
			}
			require.Equal(t, wantSleeps, f.sleeps)
		})
	}
}

func TestDocumentWaitCallbackBudget(t *testing.T) {
	f := &documentFakeClock{}
	clock := f.clock()
	err := documentWait(t.Context(), false, func(ctx context.Context) (string, string, error) {
		f.probe(ctx)
		f.time = f.time.Add(61 * time.Second)
		return "Updating", "", nil
	}, clock)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, []time.Duration{0, 61200 * time.Millisecond, 122600 * time.Millisecond}, f.probes)
	require.Equal(t, []time.Duration{120 * time.Second, 58800 * time.Millisecond, 0}, f.budgets)
	require.Equal(t, []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}, f.sleeps)
}

func TestDocumentWaitStates(t *testing.T) {
	for _, tc := range []struct {
		name     string
		states   []string
		deleting bool
		want     error
		message  string
	}{
		{name: "absence limit", states: make([]string, 21), want: runtime.ErrNotFound},
		{name: "absence reset", states: append(append(make([]string, 20), "Creating"),
			append(make([]string, 20), "Active")...)},
		{name: "delete", states: []string{"Deleting", ""}, deleting: true},
		{name: "unexpected", states: []string{"Deleting"}, message: "unexpected"},
		{name: "failed", states: []string{"Failed"}, message: "reason"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &documentFakeClock{}
			clock := f.clock()
			// State sequences test consecutive observations independently from elapsed time.
			clock.now = func() time.Time { return f.start }
			var seen []string
			err := documentWait(t.Context(), tc.deleting,
				func(context.Context) (string, string, error) {
					state := tc.states[len(seen)]
					seen = append(seen, state)
					return state, "reason", nil
				}, clock)
			require.Equal(t, tc.states, seen)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			} else if tc.message != "" {
				require.ErrorContains(t, err, tc.message)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDocumentWaitCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &documentFakeClock{cancel: cancel}
	clock := f.clock()
	calls := 0
	err := documentWait(ctx, false, func(context.Context) (string, string, error) {
		calls++
		return "Creating", "", nil
	}, clock)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls)
	for _, terminal := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		f := &documentFakeClock{}
		err := documentWait(ctx, false, func(context.Context) (string, string, error) {
			cancel()
			if terminal {
				return "Active", "", nil
			}
			return "", "", context.Canceled
		}, f.clock())
		if terminal {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, context.Canceled)
		}
	}
}

func TestDocumentWaitCallerDeadlineAndTerminalCallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	f := &documentFakeClock{}
	clock := f.clock()
	err := documentWait(ctx, false, func(request context.Context) (string, string, error) {
		deadline, ok := request.Deadline()
		require.True(t, ok)
		require.InDelta(t, 5*time.Second, time.Until(deadline), float64(10*time.Millisecond))
		return "Active", "", nil
	}, clock)
	require.NoError(t, err)
	for _, terminal := range []string{"Active", "api", "pending"} {
		t.Run(terminal, func(t *testing.T) {
			f := &documentFakeClock{}
			apiErr := errors.New("late callback error")
			calls := 0
			err := documentWait(t.Context(), false, func(context.Context) (string, string, error) {
				calls++
				f.time = f.time.Add(121 * time.Second)
				switch terminal {
				case "Active":
					return "Active", "", nil
				case "api":
					return "", "", apiErr
				default:
					return "Updating", "", nil
				}
			}, f.clock())
			switch terminal {
			case "Active":
				require.NoError(t, err)
				require.Equal(t, 1, calls)
			case "api":
				require.ErrorIs(t, err, apiErr)
				require.Equal(t, 1, calls)
			default:
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Equal(t, 2, calls)
			}
		})
	}
}

func TestDocumentWaitCallerInterruption(t *testing.T) {
	for _, tc := range []struct {
		name      string
		before    bool
		sleep     bool
		expired   bool
		callback  error
		cause     error
		operation bool
	}{
		{name: "pre-canceled", before: true, cause: errors.New("stopped before poll")},
		{name: "sleep cause", sleep: true, cause: errors.New("stopped during sleep")},
		{name: "early caller deadline", callback: context.DeadlineExceeded,
			cause: errors.New("caller deadline cause")},
		{name: "coincident sleep", sleep: true, expired: true,
			cause: errors.New("caller stopped at expiry"), operation: true},
		{name: "coincident callback", expired: true, callback: context.DeadlineExceeded,
			cause: errors.New("caller deadline at expiry"), operation: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			ctx, cancel := context.WithCancelCause(parent)
			defer cancel(nil)
			f := &documentFakeClock{}
			clock := f.clock()
			if tc.before {
				cancel(tc.cause)
			}
			if tc.sleep {
				clock.sleep = func(context.Context, time.Duration) error {
					if tc.expired {
						f.time = f.time.Add(2 * time.Minute)
					}
					cancel(tc.cause)
					return ctx.Err()
				}
			}
			calls := 0
			err := documentWait(ctx, false, func(context.Context) (string, string, error) {
				calls++
				if tc.expired && !tc.sleep {
					f.time = f.time.Add(2 * time.Minute)
				}
				if !tc.sleep {
					cancel(tc.cause)
				}
				return "Creating", "", tc.callback
			}, clock)
			if tc.operation {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, "wait for document")
			} else {
				require.ErrorIs(t, err, tc.cause)
				require.NotContains(t, err.Error(), "wait for document")
			}
			if tc.before {
				require.Zero(t, calls)
			} else {
				require.Equal(t, 1, calls)
			}
		})
	}
}

func TestDocumentWaitPostSleepCancellation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		deleting bool
		elapsed  time.Duration
	}{
		{name: "Active remaining", elapsed: 200 * time.Millisecond},
		{name: "Active at expiry", elapsed: 2 * time.Minute},
		{name: "delete remaining", deleting: true, elapsed: 200 * time.Millisecond},
		{name: "delete after expiry", deleting: true, elapsed: 121 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			cause := errors.New("caller stopped during successful sleep")
			f := &documentFakeClock{}
			clock := f.clock()
			clock.sleep = func(_ context.Context, delay time.Duration) error {
				f.sleeps = append(f.sleeps, delay)
				f.time = f.start.Add(tc.elapsed)
				cancel(cause)
				return nil
			}
			pending, terminal := "Updating", "Active"
			if tc.deleting {
				pending, terminal = "Deleting", ""
			}
			calls := 0
			err := documentWait(ctx, tc.deleting,
				func(request context.Context) (string, string, error) {
					f.probe(request)
					calls++
					if calls == 1 {
						return pending, "", nil
					}
					return terminal, "", nil
				}, clock)
			assert.Equal(t, 1, calls)
			assert.Equal(t, []time.Duration{0}, f.probes)
			assert.Equal(t, []time.Duration{2 * time.Minute}, f.budgets)
			assert.Equal(t, []time.Duration{200 * time.Millisecond}, f.sleeps)
			require.Equal(t, tc.elapsed, f.time.Sub(f.start))
			if tc.elapsed >= 2*time.Minute {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.NotErrorIs(t, err, cause)
				require.EqualError(t, err,
					fmt.Sprintf("wait for document (last state %q): %s",
						pending, context.DeadlineExceeded))
			} else {
				require.ErrorIs(t, err, cause)
				require.Same(t, cause, err)
			}
		})
	}
}

func TestDocumentWaitCallbackInterruptionPrecedence(t *testing.T) {
	for _, expired := range []bool{false, true} {
		for _, result := range []string{"canceled", "wrapped canceled", "api", "Active", "both"} {
			t.Run(fmt.Sprintf("expired=%t result=%s", expired, result), func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				cause := errors.New("custom caller cause")
				callbackErr := context.Canceled
				switch result {
				case "wrapped canceled":
					callbackErr = fmt.Errorf("callback canceled: %w", context.Canceled)
				case "api":
					callbackErr = errors.New("callback API failure")
				case "Active":
					callbackErr = nil
				case "both":
					callbackErr = errors.Join(context.Canceled, context.DeadlineExceeded)
				}
				f := &documentFakeClock{}
				calls := 0
				err := documentWait(ctx, false, func(context.Context) (string, string, error) {
					calls++
					if calls == 1 {
						return "Updating", "", nil
					}
					if expired {
						f.time = f.start.Add(2 * time.Minute)
					}
					cancel(cause)
					return "Active", "", callbackErr
				}, f.clock())
				switch result {
				case "Active":
					require.NoError(t, err)
				case "both":
					if expired {
						require.ErrorIs(t, err, callbackErr)
						require.ErrorContains(t, err, `last state "Updating"`)
					} else {
						require.ErrorIs(t, err, cause)
					}
				default:
					require.Same(t, callbackErr, err)
				}
				require.Equal(t, 2, calls)
			})
		}
	}
}
