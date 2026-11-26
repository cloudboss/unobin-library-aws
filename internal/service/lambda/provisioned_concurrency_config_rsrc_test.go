package lambda

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/lambda"
	types "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type concurrencyFake struct {
	calls          []any
	get            func(context.Context) (*sdk.GetProvisionedConcurrencyConfigOutput, error)
	alias          func() (*sdk.GetAliasOutput, error)
	putErr, delErr error
	deleteContext  context.Context
}

func (f *concurrencyFake) Options() sdk.Options { return sdk.Options{Region: "old-region"} }
func (f *concurrencyFake) PutProvisionedConcurrencyConfig(_ context.Context,
	in *sdk.PutProvisionedConcurrencyConfigInput, _ ...func(*sdk.Options),
) (*sdk.PutProvisionedConcurrencyConfigOutput, error) {
	f.calls = append(f.calls, in)
	return &sdk.PutProvisionedConcurrencyConfigOutput{
		AllocatedProvisionedConcurrentExecutions: aws.Int32(99)}, f.putErr
}
func (f *concurrencyFake) GetProvisionedConcurrencyConfig(ctx context.Context,
	in *sdk.GetProvisionedConcurrencyConfigInput, _ ...func(*sdk.Options),
) (*sdk.GetProvisionedConcurrencyConfigOutput, error) {
	f.calls = append(f.calls, in)
	if f.get != nil {
		return f.get(ctx)
	}
	return &sdk.GetProvisionedConcurrencyConfigOutput{
		Status:                                   types.ProvisionedConcurrencyStatusEnumReady,
		AllocatedProvisionedConcurrentExecutions: aws.Int32(3),
		AvailableProvisionedConcurrentExecutions: aws.Int32(8),
		RequestedProvisionedConcurrentExecutions: aws.Int32(9)}, nil
}
func (f *concurrencyFake) DeleteProvisionedConcurrencyConfig(ctx context.Context,
	in *sdk.DeleteProvisionedConcurrencyConfigInput, _ ...func(*sdk.Options),
) (*sdk.DeleteProvisionedConcurrencyConfigOutput, error) {
	f.calls = append(f.calls, in)
	f.deleteContext = ctx
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, f.delErr
}
func (f *concurrencyFake) GetAlias(_ context.Context, in *sdk.GetAliasInput,
	_ ...func(*sdk.Options),
) (*sdk.GetAliasOutput, error) {
	f.calls = append(f.calls, in)
	if f.alias != nil {
		return f.alias()
	}
	return &sdk.GetAliasOutput{}, nil
}

func concurrencyTestResource(f *concurrencyFake) *ProvisionedConcurrencyConfigResource {
	now := time.Now()
	return &ProvisionedConcurrencyConfigResource{
		FunctionName: "name", Qualifier: "1", ProvisionedConcurrentExecutions: 9,
		clientFor: func(context.Context, *awsCfg) (concurrencyClient, error) { return f, nil },
		clock: &concurrencyClock{now: func() time.Time { return now },
			sleep: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return ctx.Err() }},
	}
}

func TestConcurrencyLifecycle(t *testing.T) {
	for _, name := range []string{"name", "arn:aws:lambda:us-east-1:123456789012:function:name:raw"} {
		t.Run(name, func(t *testing.T) {
			f := &concurrencyFake{}
			r := concurrencyTestResource(f)
			r.FunctionName = name
			out, err := r.Create(t.Context(), nil)
			require.NoError(t, err)
			assert.Equal(t, &ProvisionedConcurrencyConfigResourceOutput{
				FunctionName: name, Qualifier: "1", Region: "old-region",
				AllocatedProvisionedConcurrentExecutions: 3}, out)
			put := &sdk.PutProvisionedConcurrencyConfigInput{
				FunctionName: aws.String(name), Qualifier: aws.String("1"),
				ProvisionedConcurrentExecutions: aws.Int32(9)}
			get := &sdk.GetProvisionedConcurrencyConfigInput{
				FunctionName: aws.String(name), Qualifier: aws.String("1")}
			assert.Equal(t, []any{put, get, get}, f.calls)
			prior := concurrencyPrior{Inputs: *r, Outputs: out, Observed: out,
				Configuration: &awsCfg{Region: aws.String("prior-region")}}
			r.clientFor = func(_ context.Context, cfg *awsCfg) (concurrencyClient, error) {
				assert.Equal(t, "old-region", aws.ToString(cfg.Region))
				return f, nil
			}
			r.FunctionName, r.Qualifier, r.SkipDestroy = "new-name", "new-alias", true
			f.calls = nil
			_, err = r.Update(t.Context(), &awsCfg{Region: aws.String("new-region")}, prior)
			require.NoError(t, err)
			assert.Equal(t, []any{put, get, get}, f.calls)
			f.calls = nil
			_, err = r.Read(t.Context(), nil, prior)
			require.NoError(t, err)
			require.NoError(t, r.Delete(t.Context(), nil, prior))
			assert.Equal(t, []any{get, &sdk.DeleteProvisionedConcurrencyConfigInput{
				FunctionName: aws.String(name), Qualifier: aws.String("1")}}, f.calls)
			prior.Inputs.SkipDestroy = true
			f.calls = nil
			require.NoError(t, r.Delete(t.Context(), nil, prior))
			assert.Empty(t, f.calls)
			r.ProvisionedConcurrentExecutions = math.MaxInt32 + 1
			assert.Equal(t, int32(math.MinInt32),
				aws.ToInt32(r.prepareConcurrencyPut().ProvisionedConcurrentExecutions))
		})
	}
}

func TestConcurrencyAliasAndMissing(t *testing.T) {
	for _, qualifier := range []string{"1", "+1", "-1", "001"} {
		f := &concurrencyFake{}
		r := concurrencyTestResource(f)
		r.Qualifier = qualifier
		_, err := r.Create(t.Context(), nil)
		require.NoError(t, err)
		assert.IsType(t, &sdk.PutProvisionedConcurrencyConfigInput{}, f.calls[0])
	}
	for _, missing := range []error{nil, &types.ResourceNotFoundException{},
		fmt.Errorf("wrapped: %w", &types.ResourceNotFoundException{})} {
		f := &concurrencyFake{alias: func() (*sdk.GetAliasOutput, error) { return nil, missing }}
		r := concurrencyTestResource(f)
		r.Qualifier = "alias"
		_, err := r.Create(t.Context(), nil)
		require.ErrorContains(t, err, "21 consecutive missing")
		expected := make([]any, 21)
		for i := range expected {
			expected[i] = &sdk.GetAliasInput{
				FunctionName: aws.String("name"), Name: aws.String("alias")}
		}
		assert.Equal(t, expected, f.calls)
	}
	f := &concurrencyFake{}
	polls := 0
	f.alias = func() (*sdk.GetAliasOutput, error) {
		polls++
		if polls == 1 {
			return &sdk.GetAliasOutput{RoutingConfig: &types.AliasRoutingConfiguration{
				AdditionalVersionWeights: map[string]float64{"2": 0.5}}}, nil
		}
		return &sdk.GetAliasOutput{}, nil
	}
	r := concurrencyTestResource(f)
	r.Qualifier = "alias"
	_, err := r.Create(t.Context(), nil)
	require.NoError(t, err)
	alias := &sdk.GetAliasInput{FunctionName: aws.String("name"), Name: aws.String("alias")}
	assert.Equal(t, []any{alias, alias, r.prepareConcurrencyPut(),
		&sdk.GetProvisionedConcurrencyConfigInput{FunctionName: aws.String("name"),
			Qualifier: aws.String("alias")}, &sdk.GetProvisionedConcurrencyConfigInput{
			FunctionName: aws.String("name"), Qualifier: aws.String("alias")}}, f.calls)
}

func TestConcurrencyAbsenceAndErrors(t *testing.T) {
	other := errors.New("unrelated")
	for _, failure := range []error{nil, &types.ResourceNotFoundException{},
		&types.ProvisionedConcurrencyConfigNotFoundException{},
		fmt.Errorf("wrapped: %w", &types.ProvisionedConcurrencyConfigNotFoundException{}), other} {
		f := &concurrencyFake{get: func(context.Context) (*sdk.GetProvisionedConcurrencyConfigOutput,
			error) {
			return nil, failure
		}, delErr: failure}
		_, err := readConcurrency(t.Context(), f, "name", "1")
		if failure == other {
			assert.ErrorIs(t, err, other)
		} else {
			assert.ErrorIs(t, err, runtime.ErrNotFound)
		}
		err = deleteConcurrency(t.Context(), f, "name", "1")
		if failure == other {
			assert.ErrorIs(t, err, other)
		} else {
			require.NoError(t, err)
		}
		r := concurrencyTestResource(f)
		f.calls = nil
		_, err = r.Create(t.Context(), nil)
		if failure == other {
			assert.ErrorIs(t, err, other)
		} else {
			require.ErrorContains(t, err, "21 consecutive missing")
		}
		expected := []any{r.prepareConcurrencyPut()}
		attempts := 21
		if failure == other {
			attempts = 1
		}
		for range attempts {
			expected = append(expected, &sdk.GetProvisionedConcurrencyConfigInput{
				FunctionName: aws.String("name"), Qualifier: aws.String("1"),
			})
		}
		expected = append(expected, &sdk.DeleteProvisionedConcurrencyConfigInput{
			FunctionName: aws.String("name"), Qualifier: aws.String("1"),
		})
		assert.Equal(t, expected, f.calls)
	}
}

func TestConcurrencyWaitTiming(t *testing.T) {
	for _, initial := range []time.Duration{0, 5 * time.Second} {
		r := concurrencyTestResource(&concurrencyFake{})
		var sleeps []time.Duration
		original := r.clock.sleep
		r.clock.sleep = func(ctx context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return original(ctx, d)
		}
		polls := 0
		require.NoError(t, r.waitConcurrency(t.Context(), initial,
			func(context.Context) (bool, bool, error) { polls++; return polls == 10, polls < 9, nil }))
		want := []time.Duration{200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond,
			1600 * time.Millisecond, 3200 * time.Millisecond, 6400 * time.Millisecond,
			10 * time.Second, 10 * time.Second, 10 * time.Second}
		if initial != 0 {
			want = append([]time.Duration{initial}, want...)
		}
		assert.Equal(t, want, sleeps)
	}
	r := concurrencyTestResource(&concurrencyFake{})
	polls := 0
	require.NoError(t, r.waitConcurrency(t.Context(), 0,
		func(context.Context) (bool, bool, error) {
			polls++
			return polls == 42, polls != 21 && polls != 42, nil
		}))
	assert.Equal(t, 42, polls)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, r.waitConcurrency(ctx, 0,
		func(context.Context) (bool, bool, error) {
			t.Fatal("canceled probe")
			return false, false, nil
		}),
		context.Canceled)
	assert.ErrorIs(t, concurrencySleep(ctx, time.Hour), context.Canceled)
}

func TestConcurrencyCreateCleanup(t *testing.T) {
	for _, stage := range []string{"FAILED", "UNKNOWN", "final", "canceled", "put"} {
		t.Run(stage, func(t *testing.T) {
			original, cleanup := errors.New("original"), errors.New("cleanup")
			f := &concurrencyFake{delErr: cleanup}
			r := concurrencyTestResource(f)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			polls := 0
			f.get = func(context.Context) (*sdk.GetProvisionedConcurrencyConfigOutput, error) {
				polls++
				switch stage {
				case "FAILED", "UNKNOWN":
					return &sdk.GetProvisionedConcurrencyConfigOutput{
						Status:       types.ProvisionedConcurrencyStatusEnum(stage),
						StatusReason: aws.String("reason"),
					}, nil
				case "canceled":
					cancel()
					return nil, original
				case "final":
					if polls == 1 {
						return &sdk.GetProvisionedConcurrencyConfigOutput{
							Status: types.ProvisionedConcurrencyStatusEnumReady}, nil
					}
				}
				return nil, original
			}
			if stage == "put" {
				f.putErr = original
			}
			out, err := r.Create(ctx, nil)
			assert.Nil(t, out)
			if stage == "FAILED" || stage == "UNKNOWN" {
				require.ErrorContains(t, err, "reason")
			} else {
				assert.ErrorIs(t, err, original)
			}
			if stage == "put" {
				assert.Equal(t, []any{r.prepareConcurrencyPut()}, f.calls)
				return
			}
			assert.ErrorIs(t, err, cleanup)
			require.NotNil(t, f.deleteContext)
			deadline, ok := f.deleteContext.Deadline()
			assert.True(t, ok)
			assert.WithinDuration(t, time.Now().Add(30*time.Second), deadline, time.Second)
		})
	}
}

func TestConcurrencyReadyAndFinalObservation(t *testing.T) {
	f := &concurrencyFake{}
	polls := 0
	f.get = func(context.Context) (*sdk.GetProvisionedConcurrencyConfigOutput, error) {
		polls++
		status := types.ProvisionedConcurrencyStatusEnumReady
		if polls == 1 {
			status = types.ProvisionedConcurrencyStatusEnumInProgress
		}
		return &sdk.GetProvisionedConcurrencyConfigOutput{Status: status,
			AllocatedProvisionedConcurrentExecutions: aws.Int32(int32(polls)),
			AvailableProvisionedConcurrentExecutions: aws.Int32(8),
			RequestedProvisionedConcurrentExecutions: aws.Int32(9)}, nil
	}
	r := concurrencyTestResource(f)
	out, err := r.Create(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, int64(3), out.AllocatedProvisionedConcurrentExecutions)
	get := &sdk.GetProvisionedConcurrencyConfigInput{
		FunctionName: aws.String("name"), Qualifier: aws.String("1")}
	assert.Equal(t, []any{r.prepareConcurrencyPut(), get, get, get}, f.calls)
	sentinel := errors.New("alias lookup")
	f = &concurrencyFake{alias: func() (*sdk.GetAliasOutput, error) { return nil, sentinel }}
	r = concurrencyTestResource(f)
	r.Qualifier = "alias"
	_, err = r.Create(t.Context(), nil)
	assert.ErrorIs(t, err, sentinel)
	assert.Equal(t, []any{&sdk.GetAliasInput{
		FunctionName: aws.String("name"), Name: aws.String("alias")}}, f.calls)
}

func TestConcurrencyRefreshBudget(t *testing.T) {
	for _, initial := range []time.Duration{0, 5 * time.Second} {
		for _, callerBudget := range []time.Duration{0, time.Minute} {
			t.Run(fmt.Sprintf("initial=%s/caller=%s", initial, callerBudget), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := &ProvisionedConcurrencyConfigResource{}
					ctx := t.Context()
					budget := 15 * time.Minute
					if callerBudget > 0 {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, callerBudget)
						defer cancel()
						budget = callerBudget
					}
					start := time.Now()
					err := r.waitConcurrency(ctx, initial,
						func(refresh context.Context) (bool, bool, error) {
							deadline, ok := refresh.Deadline()
							require.True(t, ok)
							assert.Equal(t, start.Add(budget), deadline)
							assert.Equal(t, budget-initial, time.Until(deadline))
							time.Sleep(31 * time.Second)
							require.NoError(t, refresh.Err())
							return true, false, nil
						})
					require.NoError(t, err)
				})
			})
		}
	}
}

func TestConcurrencyWaitDeadlineTransitions(t *testing.T) {
	for _, tc := range []struct {
		name          string
		initial       time.Duration
		callbackDelay time.Duration
		result        string
		wantTimes     []time.Duration
		wantEnd       time.Duration
	}{
		{name: "sleep pending", initial: 5 * time.Second, result: "pending",
			wantTimes: []time.Duration{907600 * time.Millisecond, 917600 * time.Millisecond},
			wantEnd:   917600 * time.Millisecond},
		{name: "sleep deadline error", initial: 5 * time.Second, result: "deadline",
			wantTimes: []time.Duration{907600 * time.Millisecond},
			wantEnd:   907600 * time.Millisecond},
		{name: "sleep ready", initial: 5 * time.Second, result: "ready",
			wantTimes: []time.Duration{907600 * time.Millisecond},
			wantEnd:   907600 * time.Millisecond},
		{name: "grace ready", initial: 5 * time.Second, result: "grace ready",
			wantTimes: []time.Duration{907600 * time.Millisecond, 917600 * time.Millisecond},
			wantEnd:   917600 * time.Millisecond},
		{name: "exact deadline pending", callbackDelay: 15 * time.Minute, result: "pending",
			wantTimes: []time.Duration{900200 * time.Millisecond},
			wantEnd:   900200 * time.Millisecond},
		{name: "callback pending", callbackDelay: 901 * time.Second, result: "pending",
			wantTimes: []time.Duration{901200 * time.Millisecond},
			wantEnd:   901200 * time.Millisecond},
		{name: "callback deadline error", callbackDelay: 901 * time.Second, result: "deadline",
			wantEnd: 901 * time.Second},
		{name: "callback ready", callbackDelay: 901 * time.Second, result: "ready",
			wantEnd: 901 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &ProvisionedConcurrencyConfigResource{}
				start := time.Now()
				var expiredTimes []time.Duration
				polls := 0
				err := r.waitConcurrency(t.Context(), tc.initial,
					func(ctx context.Context) (bool, bool, error) {
						polls++
						if time.Since(start) >= 15*time.Minute {
							expiredTimes = append(expiredTimes, time.Since(start))
							assert.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
							deadline, ok := ctx.Deadline()
							require.True(t, ok)
							assert.Equal(t, time.Now(), deadline)
						} else {
							require.NoError(t, ctx.Err())
						}
						if tc.callbackDelay > 0 && polls == 1 {
							time.Sleep(tc.callbackDelay)
						}
						if time.Since(start) < 15*time.Minute {
							return false, false, nil
						}
						switch tc.result {
						case "deadline":
							require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
							return false, false, ctx.Err()
						case "ready":
							return true, false, nil
						case "grace ready":
							return len(expiredTimes) == 2, false, nil
						default:
							return false, false, nil
						}
					})
				if tc.result == "ready" || tc.result == "grace ready" {
					require.NoError(t, err)
				} else {
					assert.ErrorIs(t, err, context.DeadlineExceeded)
				}
				assert.Equal(t, tc.wantTimes, expiredTimes)
				assert.Equal(t, tc.wantEnd, time.Since(start))
			})
		})
	}
}

func TestConcurrencyWaitCancellation(t *testing.T) {
	for _, tc := range []struct {
		stage    string
		initial  time.Duration
		cancelAt time.Duration
	}{
		{stage: "initial", initial: 5 * time.Second, cancelAt: 2 * time.Second},
		{stage: "backoff", cancelAt: 100 * time.Millisecond},
		{stage: "grace", cancelAt: 903600 * time.Millisecond},
		{stage: "refresh", cancelAt: time.Second},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := &ProvisionedConcurrencyConfigResource{}
				start := time.Now()
				go func() {
					time.Sleep(tc.cancelAt)
					cancel()
				}()
				var polls []time.Duration
				err := r.waitConcurrency(ctx, tc.initial,
					func(refresh context.Context) (bool, bool, error) {
						polls = append(polls, time.Since(start))
						if tc.stage == "refresh" {
							<-refresh.Done()
							return false, false, refresh.Err()
						}
						return false, false, nil
					})
				assert.ErrorIs(t, err, context.Canceled)
				assert.Equal(t, tc.cancelAt, time.Since(start))
				switch tc.stage {
				case "initial":
					assert.Empty(t, polls)
				case "grace":
					require.NotEmpty(t, polls)
					assert.Equal(t, 902600*time.Millisecond, polls[len(polls)-1])
				default:
					assert.Equal(t, []time.Duration{0}, polls)
				}
			})
		})
	}
}
