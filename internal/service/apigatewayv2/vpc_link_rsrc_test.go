package apigatewayv2

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVpcLinkRequest(t *testing.T) {
	tags := map[string]string{"aws:system": "keep", "empty": ""}
	r := VpcLinkResource{
		Name: "test", SecurityGroupIds: []string{"sg-b", "", "sg-a", "sg-b"},
		SubnetIds: []string{"subnet-b", "subnet-a", "subnet-b"}, Tags: &tags,
	}
	assert.Equal(t, &apigatewayv2.CreateVpcLinkInput{
		Name: aws.String("test"), SecurityGroupIds: []string{"sg-a", "sg-b"},
		SubnetIds: []string{"subnet-a", "subnet-b"}, Tags: map[string]string{"empty": ""},
	}, r.prepareVpcLinkRequest())
	assert.Equal(t, &apigatewayv2.CreateVpcLinkInput{
		Name: aws.String(""), SecurityGroupIds: []string{}, SubnetIds: []string{},
	},
		(&VpcLinkResource{}).prepareVpcLinkRequest())
}

func TestVpcLinkSetMembershipRetainsEmptyMember(t *testing.T) {
	require.False(t, vpcLinkSetsEqual([]string{}, []string{""}))
	require.True(t, vpcLinkSetsEqual([]string{"", "a", "a"}, []string{"a", ""}))
	require.Equal(t, []string{"", "a"}, vpcLinkSet([]string{"a", "", "a"}))
}

func TestVpcLinkWaitStates(t *testing.T) {
	boom := errors.New("read failed")
	for _, tc := range []struct {
		name     string
		deleting bool
		states   []string
		fail     error
		want     string
	}{
		{name: "available first", states: []string{"AVAILABLE"}},
		{name: "pending", states: []string{"PENDING", "AVAILABLE"}},
		{name: "missing reset", states: append(append(
			make([]string, 20), "PENDING"), append(make([]string, 20), "AVAILABLE")...)},
		{name: "missing threshold", states: make([]string, 21), want: "21 consecutive"},
		{name: "failed", states: []string{"FAILED"}, want: "FAILED: status detail"},
		{name: "inactive", states: []string{"INACTIVE"}, want: "INACTIVE: status detail"},
		{name: "api failure", fail: boom, want: "read failed"},
		{name: "delete absent", deleting: true, states: []string{""}},
		{name: "delete waiting", deleting: true, states: []string{"DELETING", ""}},
		{name: "delete unexpected", deleting: true, states: []string{"AVAILABLE"},
			want: "AVAILABLE: status detail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			clock := vpcLinkClock{now: func() time.Time { return now },
				sleep: func(_ context.Context, delay time.Duration) error {
					now = now.Add(delay)
					return nil
				}}
			calls := 0
			err := waitVpcLink(t.Context(), "id", tc.deleting, 10*time.Minute, clock,
				func(context.Context) (*apigatewayv2.GetVpcLinkOutput, error) {
					if tc.fail != nil {
						return nil, tc.fail
					}
					require.Less(t, calls, len(tc.states))
					state := tc.states[calls]
					calls++
					if state == "" {
						if calls%2 == 0 {
							return nil, &types.NotFoundException{}
						}
						return nil, nil
					}
					return &apigatewayv2.GetVpcLinkOutput{
						VpcLinkStatus:        types.VpcLinkStatus(state),
						VpcLinkStatusMessage: aws.String("status detail"),
					}, nil
				})
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
			if tc.fail != nil {
				require.ErrorIs(t, err, tc.fail)
			}
		})
	}
}

func TestVpcLinkWaitBudgetAndGrace(t *testing.T) {
	for _, callbackTime := range []time.Duration{0, 601 * time.Second} {
		t.Run(callbackTime.String(), func(t *testing.T) {
			start := time.Now()
			now := start
			var probes, sleeps, budgets []time.Duration
			clock := vpcLinkClock{now: func() time.Time { return now },
				sleep: func(_ context.Context, d time.Duration) error {
					sleeps = append(sleeps, d)
					now = now.Add(d)
					return nil
				}}
			err := waitVpcLink(t.Context(), "id", false, 10*time.Minute, clock,
				func(ctx context.Context) (*apigatewayv2.GetVpcLinkOutput, error) {
					probes = append(probes, now.Sub(start))
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					budgets = append(budgets, time.Until(deadline))
					if len(probes) == 1 {
						now = now.Add(callbackTime)
					}
					return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: "PENDING"}, nil
				})
			require.ErrorContains(t, err, "timed out")
			require.InDelta(t, float64(10*time.Minute), float64(budgets[0]), float64(time.Second))
			if callbackTime == 0 {
				wantProbes := []time.Duration{0}
				wantSleeps := []time.Duration{}
				delay := 200 * time.Millisecond
				for wantProbes[len(wantProbes)-1] < 600*time.Second {
					wantSleeps = append(wantSleeps, delay)
					wantProbes = append(wantProbes, wantProbes[len(wantProbes)-1]+delay)
					delay = min(delay*2, 10*time.Second)
				}
				wantSleeps = append(wantSleeps, delay)
				wantProbes = append(wantProbes, wantProbes[len(wantProbes)-1]+delay)
				require.Equal(t, wantProbes, probes)
				require.Equal(t, wantSleeps, sleeps)
				require.Equal(t, 612600*time.Millisecond, probes[len(probes)-1])
			} else {
				require.Equal(t, []time.Duration{0, 601200 * time.Millisecond}, probes)
				require.Equal(t, []time.Duration{200 * time.Millisecond}, sleeps)
			}
			require.LessOrEqual(t, budgets[len(budgets)-1], time.Duration(0))
			for i, budget := range budgets {
				want := max(time.Duration(0), 10*time.Minute-probes[i])
				require.InDelta(t, float64(want), float64(budget), float64(time.Second))
			}
		})
	}
}

func TestVpcLinkWaitClientSleepCancellation(t *testing.T) {
	for _, deleting := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		client := vpcLinkFake{get: func(context.Context, *apigatewayv2.GetVpcLinkInput) (
			*apigatewayv2.GetVpcLinkOutput, error,
		) {
			calls++
			time.AfterFunc(10*time.Millisecond, cancel)
			status := types.VpcLinkStatusPending
			if deleting {
				status = types.VpcLinkStatusDeleting
			}
			return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: status}, nil
		}}
		start := time.Now()
		err := waitVpcLinkClient(ctx, client, "id", deleting)
		cancel()
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, calls)
		require.Less(t, time.Since(start), 200*time.Millisecond)
	}
}

func TestVpcLinkDeleteWaitTimeout(t *testing.T) {
	now := time.Now()
	var sleeps []time.Duration
	clock := vpcLinkClock{now: func() time.Time { return now },
		sleep: func(_ context.Context, delay time.Duration) error {
			sleeps = append(sleeps, delay)
			now = now.Add(delay)
			return nil
		}}
	err := waitVpcLink(t.Context(), "id", true, 0, clock,
		func(context.Context) (*apigatewayv2.GetVpcLinkOutput, error) {
			return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: "DELETING",
				VpcLinkStatusMessage: aws.String("waiting for ENI")}, nil
		})
	require.ErrorContains(t, err, "timed out")
	require.ErrorContains(t, err, "DELETING: waiting for ENI")
	require.Equal(t, []time.Duration{200 * time.Millisecond}, sleeps)
}

func TestVpcLinkWaitErrorsAndCancellation(t *testing.T) {
	for _, mode := range []string{"deadline", "cancel callback", "cancel sleep"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Now()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clock := vpcLinkClock{now: func() time.Time { return now },
				sleep: func(ctx context.Context, _ time.Duration) error {
					if mode == "cancel sleep" {
						cancel()
						return ctx.Err()
					}
					return nil
				}}
			calls := 0
			err := waitVpcLink(ctx, "id", false, 10*time.Minute, clock,
				func(context.Context) (*apigatewayv2.GetVpcLinkOutput, error) {
					calls++
					if mode == "cancel callback" {
						cancel()
					}
					if calls == 2 {
						return nil, context.DeadlineExceeded
					}
					return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: "PENDING",
						VpcLinkStatusMessage: aws.String("last detail")}, nil
				})
			if mode == "deadline" {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, "last status PENDING: last detail")
			} else {
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

type vpcLinkFake struct {
	vpcLinkClient
	create func(context.Context, *apigatewayv2.CreateVpcLinkInput) (
		*apigatewayv2.CreateVpcLinkOutput, error,
	)
	get    func(context.Context, *apigatewayv2.GetVpcLinkInput) (*apigatewayv2.GetVpcLinkOutput, error)
	delete func(context.Context, *apigatewayv2.DeleteVpcLinkInput) (
		*apigatewayv2.DeleteVpcLinkOutput, error,
	)
}

func (f vpcLinkFake) CreateVpcLink(ctx context.Context, in *apigatewayv2.CreateVpcLinkInput,
	_ ...func(*apigatewayv2.Options)) (*apigatewayv2.CreateVpcLinkOutput, error) {
	return f.create(ctx, in)
}
func (f vpcLinkFake) GetVpcLink(ctx context.Context, in *apigatewayv2.GetVpcLinkInput,
	_ ...func(*apigatewayv2.Options)) (*apigatewayv2.GetVpcLinkOutput, error) {
	return f.get(ctx, in)
}
func (f vpcLinkFake) DeleteVpcLink(ctx context.Context, in *apigatewayv2.DeleteVpcLinkInput,
	_ ...func(*apigatewayv2.Options)) (*apigatewayv2.DeleteVpcLinkOutput, error) {
	return f.delete(ctx, in)
}

func TestVpcLinkCreateCleanupAndMalformedIdentity(t *testing.T) {
	for _, mode := range []string{
		"wait", "read", "absent read", "cancel", "cleanup", "cleanup wait", "nil", "empty",
	} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			boom, cleanupError := errors.New("read failed"), errors.New("cleanup failed")
			var calls []string
			reads := 0
			deleted := false
			client := vpcLinkFake{
				create: func(context.Context, *apigatewayv2.CreateVpcLinkInput) (
					*apigatewayv2.CreateVpcLinkOutput, error,
				) {
					calls = append(calls, "create")
					if mode == "nil" {
						return nil, nil
					}
					if mode == "empty" {
						return &apigatewayv2.CreateVpcLinkOutput{}, nil
					}
					return &apigatewayv2.CreateVpcLinkOutput{VpcLinkId: aws.String("accepted")}, nil
				},
				get: func(_ context.Context, in *apigatewayv2.GetVpcLinkInput) (
					*apigatewayv2.GetVpcLinkOutput, error,
				) {
					require.Equal(t, "accepted", aws.ToString(in.VpcLinkId))
					calls = append(calls, "get")
					if deleted {
						if mode == "cleanup wait" {
							return nil, cleanupError
						}
						return nil, &types.NotFoundException{}
					}
					reads++
					if (mode == "read" || mode == "absent read") && reads == 1 {
						return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: "AVAILABLE"}, nil
					}
					if mode == "absent read" {
						return nil, nil
					}
					if mode == "cancel" {
						cancel()
						return nil, ctx.Err()
					}
					return nil, boom
				},
				delete: func(ctx context.Context, in *apigatewayv2.DeleteVpcLinkInput) (
					*apigatewayv2.DeleteVpcLinkOutput, error,
				) {
					require.NoError(t, ctx.Err())
					_, bounded := ctx.Deadline()
					require.True(t, bounded)
					require.Equal(t, "accepted", aws.ToString(in.VpcLinkId))
					calls = append(calls, "delete")
					if mode == "cleanup" {
						return nil, cleanupError
					}
					deleted = true
					return &apigatewayv2.DeleteVpcLinkOutput{}, nil
				},
			}
			out, err := (&VpcLinkResource{Name: "desired"}).createVpcLink(ctx, client, "us-east-1")
			require.Nil(t, out)
			require.Error(t, err)
			want := []string{"create", "get", "delete", "get"}
			switch mode {
			case "nil", "empty":
				want = []string{"create"}
			case "read", "absent read":
				want = []string{"create", "get", "get", "delete", "get"}
			case "cleanup":
				want = []string{"create", "get", "delete"}
				require.ErrorIs(t, err, cleanupError)
			case "cleanup wait":
				require.ErrorIs(t, err, cleanupError)
			}
			if mode != "nil" && mode != "empty" && mode != "cancel" && mode != "absent read" {
				require.ErrorIs(t, err, boom)
			}
			if mode == "absent read" {
				require.ErrorIs(t, err, runtime.ErrNotFound)
			}
			if mode == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			}
			require.Equal(t, want, calls)
		})
	}
}

func TestVpcLinkReadIdentityAndAbsence(t *testing.T) {
	for _, mode := range []string{"found", "nil", "missing", "error"} {
		t.Run(mode, func(t *testing.T) {
			client := vpcLinkFake{get: func(_ context.Context, in *apigatewayv2.GetVpcLinkInput) (
				*apigatewayv2.GetVpcLinkOutput, error,
			) {
				require.Equal(t, "saved", aws.ToString(in.VpcLinkId))
				switch mode {
				case "nil":
					return nil, nil
				case "missing":
					return nil, &types.NotFoundException{}
				case "error":
					return nil, errors.New("denied")
				}
				return &apigatewayv2.GetVpcLinkOutput{
					VpcLinkId: aws.String("different"), Name: aws.String("observed"),
					SecurityGroupIds: []string{"b", "a", "b"}, SubnetIds: []string{"s"},
					Tags: map[string]string{"aws:system": "ignore", "empty": ""},
				}, nil
			}}
			out, err := readVpcLink(t.Context(), client, "cn-north-1", "saved")
			switch mode {
			case "found":
				require.NoError(t, err)
				require.Equal(t, &VpcLinkResourceOutput{VpcLinkId: "saved",
					Arn: "arn:aws-cn:apigateway:cn-north-1::/vpclinks/saved", Name: "observed",
					SecurityGroupIds: []string{"a", "b"}, SubnetIds: []string{"s"},
					Tags: map[string]string{"empty": ""}}, out)
			case "error":
				require.ErrorContains(t, err, "denied")
			default:
				require.ErrorIs(t, err, runtime.ErrNotFound)
			}
		})
	}
}

func TestVpcLinkWaitAvailable(t *testing.T) {
	now := time.Now()
	var sleeps []time.Duration
	clock := vpcLinkClock{now: func() time.Time { return now },
		sleep: func(_ context.Context, delay time.Duration) error {
			sleeps = append(sleeps, delay)
			now = now.Add(delay)
			return nil
		}}
	calls := 0
	err := waitVpcLink(context.Background(), "id", false, 10*time.Minute, clock,
		func(context.Context) (*apigatewayv2.GetVpcLinkOutput, error) {
			calls++
			status := "PENDING"
			if calls == 4 {
				status = "AVAILABLE"
			}
			return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: types.VpcLinkStatus(status)}, nil
		})
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{200 * time.Millisecond, 400 * time.Millisecond,
		800 * time.Millisecond}, sleeps)
}

func TestVpcLinkDeleteMissingAndFailure(t *testing.T) {
	for _, failure := range []error{&types.NotFoundException{}, errors.New("denied")} {
		client := vpcLinkFake{delete: func(_ context.Context, in *apigatewayv2.DeleteVpcLinkInput) (
			*apigatewayv2.DeleteVpcLinkOutput, error,
		) {
			require.Equal(t, "saved", aws.ToString(in.VpcLinkId))
			return nil, failure
		}}
		err := deleteVpcLink(t.Context(), client, "saved")
		if isNotFound(failure) {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, failure)
		}
	}
}

func TestVpcLinkConflictRetries(t *testing.T) {
	for _, tc := range []struct {
		err   error
		retry bool
	}{
		{&types.ConflictException{Message: aws.String("try again later")}, true},
		{errors.New("concurrent modification. Please try again later."), true},
		{&types.ConflictException{Message: aws.String("name already exists")}, false},
		{errors.New("try again later"), false},
		{errors.New("other"), false},
	} {
		require.Equal(t, tc.retry, conflictRetryable(tc.err))
	}
	var calls []string
	client := vpcLinkFake{
		create: func(context.Context, *apigatewayv2.CreateVpcLinkInput) (
			*apigatewayv2.CreateVpcLinkOutput, error,
		) {
			calls = append(calls, "create")
			if len(calls) == 1 {
				return nil, &types.ConflictException{Message: aws.String("try again later")}
			}
			return &apigatewayv2.CreateVpcLinkOutput{VpcLinkId: aws.String("saved")}, nil
		},
		get: func(context.Context, *apigatewayv2.GetVpcLinkInput) (
			*apigatewayv2.GetVpcLinkOutput, error,
		) {
			calls = append(calls, "get")
			return &apigatewayv2.GetVpcLinkOutput{VpcLinkStatus: "AVAILABLE"}, nil
		},
	}
	_, err := (&VpcLinkResource{Name: "name"}).createVpcLink(t.Context(), client, "us-east-1")
	require.NoError(t, err)
	require.Equal(t, []string{"create", "create", "get", "get"}, calls)
}
