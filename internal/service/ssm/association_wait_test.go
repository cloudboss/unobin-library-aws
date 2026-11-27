package ssm

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

type associationFakeClock struct {
	start, now time.Time
	probes     []time.Duration
	budgets    []time.Duration
	sleeps     []time.Duration
}

func (f *associationFakeClock) clock() associationClock {
	f.start = time.Now()
	f.now = f.start
	return associationClock{now: func() time.Time { return f.now },
		sleep: func(_ context.Context, delay time.Duration) error {
			f.sleeps = append(f.sleeps, delay)
			f.now = f.now.Add(delay)
			return nil
		}}
}

func (f *associationFakeClock) probe(ctx context.Context) {
	f.probes = append(f.probes, f.now.Sub(f.start))
	deadline, ok := ctx.Deadline()
	if !ok {
		panic("missing refresh deadline")
	}
	f.budgets = append(f.budgets, time.Until(deadline).Round(time.Millisecond))
}

func associationDescription(state string) *ssmtypes.AssociationDescription {
	return &ssmtypes.AssociationDescription{Overview: &ssmtypes.AssociationOverview{
		Status: aws.String(state), DetailedStatus: aws.String("failure detail")}}
}

func TestAssociationWaitNegativeTimeout(t *testing.T) {
	for _, terminal := range []string{"pending", "missing", "deadline", "Success", "error", "Failed"} {
		for _, terminalAt := range []int{1, 2} {
			t.Run(fmt.Sprint(terminal, terminalAt), func(t *testing.T) {
				f := &associationFakeClock{}
				apiErr := errors.New("API failure")
				err := waitAssociation(t.Context(), -time.Second, f.clock(),
					func(ctx context.Context) (*ssmtypes.AssociationDescription, error) {
						f.probe(ctx)
						require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
						if len(f.probes) == terminalAt {
							switch terminal {
							case "missing":
								return nil, nil
							case "deadline":
								return nil, context.DeadlineExceeded
							case "Success", "Failed":
								return associationDescription(terminal), nil
							case "error":
								return nil, apiErr
							}
						}
						return associationDescription("Pending"), nil
					})
				want := []time.Duration{0, 200 * time.Millisecond}
				if terminalAt == 1 && terminal != "pending" && terminal != "missing" {
					want = want[:1]
				}
				require.Equal(t, want, f.probes)
				require.Equal(t, make([]time.Duration, len(want)), f.budgets)
				switch terminal {
				case "Success":
					require.NoError(t, err)
				case "Failed":
					require.ErrorContains(t, err, "failure detail")
				case "error":
					require.ErrorIs(t, err, apiErr)
				default:
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
			})
		}
	}
}

func TestAssociationWaitTimingAndBudgets(t *testing.T) {
	for _, terminal := range []string{"Pending", "deadline", "Success", "error", "Failed"} {
		t.Run(terminal, func(t *testing.T) {
			f := &associationFakeClock{}
			apiErr := errors.New("API failure")
			err := waitAssociation(t.Context(), 120*time.Second, f.clock(),
				func(ctx context.Context) (*ssmtypes.AssociationDescription, error) {
					f.probe(ctx)
					if f.now.Sub(f.start) >= 120*time.Second {
						switch terminal {
						case "deadline":
							return nil, context.DeadlineExceeded
						case "error":
							return nil, apiErr
						case "Success", "Failed":
							return associationDescription(terminal), nil
						}
					}
					return associationDescription("Pending"), nil
				})
			want := []time.Duration{0, 200 * time.Millisecond, 600 * time.Millisecond,
				1400 * time.Millisecond, 3 * time.Second, 6200 * time.Millisecond,
				12600 * time.Millisecond}
			for at := 22600 * time.Millisecond; at <= 122600*time.Millisecond; at += 10 * time.Second {
				want = append(want, at)
			}
			if terminal == "Pending" {
				want = append(want, 132600*time.Millisecond)
			}
			require.Equal(t, want, f.probes)
			budgets := make([]time.Duration, len(want))
			for i, at := range want {
				budgets[i] = max(120*time.Second-at, 0)
			}
			require.Equal(t, budgets, f.budgets)
			sleeps := []time.Duration{200 * time.Millisecond, 400 * time.Millisecond,
				800 * time.Millisecond, 1600 * time.Millisecond, 3200 * time.Millisecond,
				6400 * time.Millisecond}
			for len(sleeps) < len(want)-1 {
				sleeps = append(sleeps, 10*time.Second)
			}
			require.Equal(t, sleeps, f.sleeps)
			switch terminal {
			case "Success":
				require.NoError(t, err)
			case "Failed":
				require.ErrorContains(t, err, "failure detail")
			case "error":
				require.ErrorIs(t, err, apiErr)
			default:
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, `last state "Pending"`)
			}
		})
	}
	f := &associationFakeClock{}
	err := waitAssociation(t.Context(), 120*time.Second, f.clock(),
		func(ctx context.Context) (*ssmtypes.AssociationDescription, error) {
			f.probe(ctx)
			f.now = f.now.Add(61 * time.Second)
			return associationDescription("Pending"), nil
		})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, []time.Duration{0, 61200 * time.Millisecond, 122600 * time.Millisecond}, f.probes)
	require.Equal(t, []time.Duration{120 * time.Second, 58800 * time.Millisecond, 0}, f.budgets)
}

func TestAssociationWaitAbsenceAndStates(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		states        []string
		missing       bool
	}{
		{name: "absence limit", states: make([]string, 21), missing: true},
		{name: "absence reset", states: append(append(make([]string, 20), "Pending"),
			append(make([]string, 20), "Success")...)},
		{name: "unknown", states: []string{"InProgress"}, message: "unexpected"},
		{name: "blank present", states: []string{"present"}, message: "unexpected"},
		{name: "failed", states: []string{"Failed"}, message: "failure detail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &associationFakeClock{}
			clock := f.clock()
			clock.now = func() time.Time { return f.start }
			var seen []string
			err := waitAssociation(t.Context(), time.Hour, clock,
				func(context.Context) (*ssmtypes.AssociationDescription, error) {
					state := tc.states[len(seen)]
					seen = append(seen, state)
					if state == "" {
						if len(seen)%2 == 0 {
							return &ssmtypes.AssociationDescription{}, nil
						}
						return nil, nil
					}
					if state == "present" {
						return &ssmtypes.AssociationDescription{Overview: &ssmtypes.AssociationOverview{}}, nil
					}
					return associationDescription(state), nil
				})
			require.Equal(t, tc.states, seen)
			if tc.missing {
				require.ErrorIs(t, err, runtime.ErrNotFound)
			} else if tc.message != "" {
				require.ErrorContains(t, err, tc.message)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestAssociationWaitCauseSelection(t *testing.T) {
	cause := errors.New("caller cause")
	for _, expired := range []bool{false, true} {
		for _, when := range []string{"before", "sleep nil", "sleep error", "refresh deadline"} {
			t.Run(fmt.Sprint(expired, when), func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				f := &associationFakeClock{}
				clock := f.clock()
				timeout := time.Hour
				if expired {
					timeout = -time.Second
				}
				if when == "before" {
					cancel(cause)
				}
				clock.sleep = func(_ context.Context, delay time.Duration) error {
					f.sleeps = append(f.sleeps, delay)
					cancel(cause)
					if when == "sleep error" {
						return context.Canceled
					}
					return nil
				}
				err := waitAssociation(ctx, timeout, clock,
					func(ctx context.Context) (*ssmtypes.AssociationDescription, error) {
						f.probe(ctx)
						if when == "refresh deadline" {
							cancel(cause)
							return nil, fmt.Errorf("refresh: %w", context.DeadlineExceeded)
						}
						return associationDescription("Pending"), nil
					})
				if expired {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.ErrorIs(t, err, cause)
				}
				if when == "before" {
					require.Empty(t, f.probes)
				} else {
					require.Equal(t, []time.Duration{0}, f.probes)
				}
			})
		}
	}
	for _, returned := range []error{context.DeadlineExceeded, context.Canceled} {
		f := &associationFakeClock{}
		err := waitAssociation(t.Context(), time.Hour, f.clock(),
			func(context.Context) (*ssmtypes.AssociationDescription, error) { return nil, returned })
		if returned == context.DeadlineExceeded {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, context.Canceled)
		}
	}
}

func TestAssociationWaitRefreshTermination(t *testing.T) {
	for _, expired := range []bool{false, true} {
		for _, terminal := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			f := &associationFakeClock{}
			budget := time.Hour
			if expired {
				budget = -time.Second
			}
			err := waitAssociation(ctx, budget, f.clock(),
				func(context.Context) (*ssmtypes.AssociationDescription, error) {
					cancel()
					if terminal {
						return associationDescription("Success"), nil
					}
					return nil, context.Canceled
				})
			if terminal {
				require.NoError(t, err)
			} else {
				require.Equal(t, context.Canceled, err)
			}
			cancel()
		}
	}
}
