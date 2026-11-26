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
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

func TestSecretPolicyPreparation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{` { "b": 2, "a": 1.0 } `, `{"a":1,"b":2}`},
		{`1e2`, `100`}, {`true`, `true`}, {`null`, `null`}, {`"text"`, `"text"`}, {``, ``},
	} {
		for _, flag := range []*bool{nil, aws.Bool(false), aws.Bool(true)} {
			for _, create := range []bool{false, true} {
				r := SecretPolicyResource{Policy: tc.input, BlockPublicPolicy: flag}
				got, err := r.preparePut("", create)
				require.NoError(t, err)
				expected := &secretsmanager.PutResourcePolicyInput{
					SecretId: aws.String(""), ResourcePolicy: aws.String(tc.want),
				}
				if !create || aws.ToBool(flag) {
					expected.BlockPublicPolicy = aws.Bool(aws.ToBool(flag))
				}
				require.Equal(t, expected, got)
			}
		}
	}
	for _, policy := range []string{`{`, `{} {}`, `1 2`, `1e1000`, `{"x":[1e1000]}`} {
		r := SecretPolicyResource{Policy: policy}
		_, err := r.preparePut("old", false)
		require.Error(t, err)
	}
}

type policyStub struct {
	calls   []string
	puts    []*secretsmanager.PutResourcePolicyInput
	gets    []string
	deletes []string
	put     func(context.Context, *secretsmanager.PutResourcePolicyInput) (
		*secretsmanager.PutResourcePolicyOutput, error)
	get func(context.Context, *secretsmanager.GetResourcePolicyInput) (
		*secretsmanager.GetResourcePolicyOutput, error)
	del func(context.Context) error
}

func (s *policyStub) PutResourcePolicy(ctx context.Context,
	in *secretsmanager.PutResourcePolicyInput, _ ...func(*secretsmanager.Options),
) (*secretsmanager.PutResourcePolicyOutput, error) {
	s.calls = append(s.calls, "put")
	s.puts = append(s.puts, in)
	if s.put != nil {
		return s.put(ctx, in)
	}
	return &secretsmanager.PutResourcePolicyOutput{ARN: in.SecretId}, nil
}

func (s *policyStub) GetResourcePolicy(ctx context.Context,
	in *secretsmanager.GetResourcePolicyInput, _ ...func(*secretsmanager.Options),
) (*secretsmanager.GetResourcePolicyOutput, error) {
	s.calls = append(s.calls, "get")
	s.gets = append(s.gets, aws.ToString(in.SecretId))
	if s.get != nil {
		return s.get(ctx, in)
	}
	return &secretsmanager.GetResourcePolicyOutput{}, nil
}

func (s *policyStub) DeleteResourcePolicy(ctx context.Context,
	in *secretsmanager.DeleteResourcePolicyInput, _ ...func(*secretsmanager.Options),
) (*secretsmanager.DeleteResourcePolicyOutput, error) {
	s.calls = append(s.calls, "delete")
	s.deletes = append(s.deletes, aws.ToString(in.SecretId))
	if s.del != nil {
		return nil, s.del(ctx)
	}
	return &secretsmanager.DeleteResourcePolicyOutput{}, nil
}

type policyClock struct {
	now    time.Time
	delays []time.Duration
}

func (c *policyClock) polling() policyPolling {
	return policyPolling{now: func() time.Time { return c.now },
		sleep: func(ctx context.Context, delay time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.delays = append(c.delays, delay)
			c.now = c.now.Add(delay)
			return nil
		}}
}

func TestSecretPolicyCreateReadUpdateDelete(t *testing.T) {
	r := &SecretPolicyResource{SecretArn: "requested", Policy: `{"Statement":[]}`}
	client := &policyStub{}
	client.put = func(_ context.Context, in *secretsmanager.PutResourcePolicyInput,
	) (*secretsmanager.PutResourcePolicyOutput, error) {
		return &secretsmanager.PutResourcePolicyOutput{ARN: aws.String("persisted")}, nil
	}
	client.get = func(_ context.Context, in *secretsmanager.GetResourcePolicyInput,
	) (*secretsmanager.GetResourcePolicyOutput, error) {
		switch len(client.gets) {
		case 1:
			return &secretsmanager.GetResourcePolicyOutput{}, nil
		case 2:
			return nil, &types.ResourceNotFoundException{}
		case 3:
			return &secretsmanager.GetResourcePolicyOutput{}, nil
		}
		return &secretsmanager.GetResourcePolicyOutput{ResourcePolicy: aws.String(r.Policy)}, nil
	}
	clock := &policyClock{}
	out, err := r.createPolicy(t.Context(), client, clock.polling())
	require.NoError(t, err)
	require.Equal(t, &SecretPolicyResourceOutput{ARN: "persisted", Policy: r.Policy}, out)
	require.Equal(t, []string{"get", "put", "get", "get", "get"}, client.calls)
	require.Equal(t, []string{"requested", "persisted", "persisted", "persisted"}, client.gets)
	require.Equal(t, []time.Duration{500 * time.Millisecond}, clock.delays)
	require.Equal(t, []*secretsmanager.PutResourcePolicyInput{{
		SecretId: aws.String("requested"), ResourcePolicy: aws.String(r.Policy),
	}}, client.puts)
	prior := policyPrior{Inputs: SecretPolicyResource{SecretArn: "old-input"}, Outputs: out}
	require.Equal(t, "persisted", policyIdentity(prior))
	require.Equal(t, "old-input", policyIdentity(policyPrior{Inputs: prior.Inputs}))
	r.SecretArn = "new-input"
	client.calls = nil
	_, err = r.updatePolicy(t.Context(), client, policyIdentity(prior), clock.polling())
	require.NoError(t, err)
	require.Equal(t, []string{"put", "get"}, client.calls)
	require.Equal(t, &secretsmanager.PutResourcePolicyInput{
		SecretId: aws.String("persisted"), ResourcePolicy: aws.String(r.Policy),
		BlockPublicPolicy: aws.Bool(false),
	}, client.puts[1])
	client.calls = nil
	reads := 0
	client.get = func(context.Context, *secretsmanager.GetResourcePolicyInput,
	) (*secretsmanager.GetResourcePolicyOutput, error) {
		reads++
		if reads <= 2 {
			return &secretsmanager.GetResourcePolicyOutput{
				ResourcePolicy: aws.String(r.Policy)}, nil
		}
		return &secretsmanager.GetResourcePolicyOutput{}, nil
	}
	require.NoError(t, deleteSecretPolicy(t.Context(), client, policyIdentity(prior), clock.polling()))
	require.Equal(t, []string{"delete", "get", "get", "get"}, client.calls)
	require.Equal(t, []string{"persisted"}, client.deletes)
}

func TestSecretPolicyMissingAndEmpty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		out     *secretsmanager.GetResourcePolicyOutput
		err     error
		missing bool
	}{
		{name: "nil", missing: true},
		{name: "not found", err: &types.ResourceNotFoundException{}, missing: true},
		{name: "marked", err: &types.InvalidRequestException{
			Message: aws.String("You can't perform this operation on the secret " +
				"because it was marked for deletion")}, missing: true},
		{name: "short marked", err: &types.InvalidRequestException{
			Message: aws.String("because it was marked for deletion")}},
		{name: "misleading marked", err: &types.InvalidRequestException{
			Message: aws.String("cannot do this because it was marked for deletion")}},
		{name: "wrong type marked", err: &types.MalformedPolicyDocumentException{
			Message: aws.String("You can't perform this operation on the secret " +
				"because it was marked for deletion")}},
		{name: "other invalid", err: &types.InvalidRequestException{
			Message: aws.String("because it was deleted")}},
		{name: "nil policy", out: &secretsmanager.GetResourcePolicyOutput{}},
		{name: "empty policy", out: &secretsmanager.GetResourcePolicyOutput{
			ResourcePolicy: aws.String("")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &policyStub{get: func(context.Context, *secretsmanager.GetResourcePolicyInput,
			) (*secretsmanager.GetResourcePolicyOutput, error) {
				return tc.out, tc.err
			}}
			out, err := readSecretPolicy(t.Context(), stub, "id", "")
			if tc.missing {
				require.ErrorIs(t, err, runtime.ErrNotFound)
			} else if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
				require.Equal(t,
					&SecretPolicyResourceOutput{ARN: "id", Policy: ""}, out)
			}
			clock := &policyClock{}
			err = deleteSecretPolicy(t.Context(), stub, "id", clock.polling())
			if tc.err != nil && !tc.missing {
				require.ErrorIs(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			if tc.missing || tc.err == nil {
				attempts := 0
				stub.get = func(context.Context, *secretsmanager.GetResourcePolicyInput,
				) (*secretsmanager.GetResourcePolicyOutput, error) {
					attempts++
					if attempts == 1 {
						return &secretsmanager.GetResourcePolicyOutput{}, nil
					}
					if attempts == 2 {
						return tc.out, tc.err
					}
					return &secretsmanager.GetResourcePolicyOutput{}, nil
				}
				_, err = (&SecretPolicyResource{SecretArn: "id"}).createPolicy(
					t.Context(), stub, clock.polling())
				require.NoError(t, err)
				if tc.missing {
					require.Equal(t, 4, attempts)
				} else {
					require.Equal(t, 3, attempts)
				}
			}
			if tc.err != nil {
				stub.calls = nil
				stub.del = func(context.Context) error { return tc.err }
				err := deleteSecretPolicy(t.Context(), stub, "id", clock.polling())
				if tc.missing {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, tc.err)
				}
				require.Equal(t, []string{"delete"}, stub.calls)
			}
		})
	}
	for _, err := range []error{&types.ResourceNotFoundException{}, &types.InvalidRequestException{
		Message: aws.String("You can't perform this operation on the secret " +
			"because it was marked for deletion")}} {
		stub := &policyStub{del: func(context.Context) error { return err }}
		clock := &policyClock{}
		require.NoError(t, deleteSecretPolicy(t.Context(), stub, "id", clock.polling()))
		require.Equal(t, []string{"delete"}, stub.calls)
	}
	denied := errors.New("denied")
	stub := &policyStub{del: func(context.Context) error { return denied }}
	clock := &policyClock{}
	require.ErrorIs(t, deleteSecretPolicy(t.Context(), stub, "id", clock.polling()), denied)
	require.Equal(t, []string{"delete"}, stub.calls)
}

func TestSecretPolicyEquivalenceAndComparisonErrors(t *testing.T) {
	for _, tc := range []struct {
		left, right string
		equal       bool
	}{
		{``, `{}`, true},
		{`{"Statement":{"Effect":"Allow","Action":"a","Resource":"*"}}`,
			`{"Statement":[{"Resource":["*"],"Action":["a"],"Effect":"Allow"}]}`, true},
		{`{"Statement":[{"Action":["b","a"],"Principal":{"AWS":"123456789012"}},` +
			`{"Action":"c"}]}`, `{"Statement":[{"Action":"c"},` +
			`{"Action":["a","b"],"Principal":{"AWS":"arn:aws:iam::123456789012:root"}}]}`, true},
		{`{"Statement":{"Action":"a"}}`, `{"Statement":{"Action":"b"}}`, false},
	} {
		require.Equal(t, tc.equal, secretPoliciesEqual(tc.left, tc.right))
		got, err := observedSecretPolicy(tc.left, tc.right)
		require.NoError(t, err)
		want := tc.right
		if tc.equal {
			want = tc.left
		}
		normalized, err := normalizeSecretPolicy(want)
		require.NoError(t, err)
		if tc.equal {
			normalized = tc.left
		}
		require.Equal(t, normalized, got)
	}
	got, err := observedSecretPolicy(`{"Statement":42}`, `{}`)
	require.NoError(t, err)
	require.Equal(t, `{}`, got)
	for _, tc := range []struct{ old, remote, want string }{
		{`{`, ` {}`, `{}`}, {`{}`, `{"Statement":42}`, `{"Statement":42}`},
		{` `, ` 1e2 `, `100`}, {`{`, " \n ", ``},
		{`{"Statement":42}`, `{"Statement":[]}`, `{"Statement":[]}`},
		{` { "Statement": [] } `, `{}`, ` { "Statement": [] } `},
	} {
		got, err := observedSecretPolicy(tc.old, tc.remote)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
	for _, pair := range [][2]string{
		{`{}`, `{`}, {`{}`, `1e1000`}, {``, `{"x":1e1000}`},
		{`{`, `{"Statement":[]}`}, {`{"Statement":[]}`, `{"Statement":42}`},
	} {
		_, err := observedSecretPolicy(pair[0], pair[1])
		require.Error(t, err)
	}
}

func TestSecretPolicyPutRetry(t *testing.T) {
	for _, tc := range []struct {
		err   error
		retry bool
	}{
		{&types.MalformedPolicyDocumentException{Message: aws.String(
			"This resource policy contains an unsupported principal")}, true},
		{&types.MalformedPolicyDocumentException{Message: aws.String("other")}, false},
		{&types.InvalidRequestException{Message: aws.String(
			"This resource policy contains an unsupported principal")}, false},
		{errors.New("access denied"), false},
	} {
		stub := &policyStub{}
		stub.put = func(context.Context, *secretsmanager.PutResourcePolicyInput,
		) (*secretsmanager.PutResourcePolicyOutput, error) {
			if len(stub.puts) == 1 {
				return nil, tc.err
			}
			return &secretsmanager.PutResourcePolicyOutput{ARN: aws.String("id")}, nil
		}
		clock := &policyClock{}
		in := &secretsmanager.PutResourcePolicyInput{SecretId: aws.String("id")}
		_, err := putSecretPolicy(t.Context(), stub, in, clock.polling())
		if tc.retry {
			require.NoError(t, err)
			require.Equal(t, []*secretsmanager.PutResourcePolicyInput{in, in}, stub.puts)
			require.Equal(t, []time.Duration{500 * time.Millisecond}, clock.delays)
		} else {
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, []*secretsmanager.PutResourcePolicyInput{in}, stub.puts)
			require.Empty(t, clock.delays)
		}
	}
}

func TestSecretPolicyPollingFinalAttempt(t *testing.T) {
	for _, operation := range []string{"put", "visibility", "delete"} {
		for _, outcome := range []string{"success", "timeout", "cancel"} {
			t.Run(operation+"/"+outcome, func(t *testing.T) {
				clock := &policyClock{}
				poll := clock.polling()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var times []time.Duration
				ready := func() bool {
					times = append(times, clock.now.Sub(time.Time{}))
					return outcome == "success" && clock.now.Sub(time.Time{}) ==
						135500*time.Millisecond
				}
				sleep := poll.sleep
				poll.sleep = func(ctx context.Context, delay time.Duration) error {
					if outcome == "cancel" && clock.now.Sub(time.Time{}) ==
						125500*time.Millisecond {
						cancel()
					}
					return sleep(ctx, delay)
				}
				client := &policyStub{}
				var err error
				switch operation {
				case "put":
					client.put = func(context.Context, *secretsmanager.PutResourcePolicyInput,
					) (*secretsmanager.PutResourcePolicyOutput, error) {
						if ready() {
							return &secretsmanager.PutResourcePolicyOutput{ARN: aws.String("id")}, nil
						}
						return nil, &types.MalformedPolicyDocumentException{Message: aws.String(
							"This resource policy contains an unsupported principal")}
					}
					_, err = putSecretPolicy(ctx, client, &secretsmanager.PutResourcePolicyInput{}, poll)
				case "visibility":
					cleanup, visible := false, false
					client.del = func(context.Context) error { cleanup = true; return nil }
					client.get = func(context.Context, *secretsmanager.GetResourcePolicyInput,
					) (*secretsmanager.GetResourcePolicyOutput, error) {
						if len(client.gets) == 1 || cleanup || visible {
							return &secretsmanager.GetResourcePolicyOutput{}, nil
						}
						visible = ready()
						if visible {
							return &secretsmanager.GetResourcePolicyOutput{}, nil
						}
						return nil, &types.ResourceNotFoundException{}
					}
					_, err = (&SecretPolicyResource{SecretArn: "id"}).createPolicy(ctx, client, poll)
				case "delete":
					client.get = func(context.Context, *secretsmanager.GetResourcePolicyInput,
					) (*secretsmanager.GetResourcePolicyOutput, error) {
						if ready() {
							return &secretsmanager.GetResourcePolicyOutput{}, nil
						}
						return &secretsmanager.GetResourcePolicyOutput{ResourcePolicy: aws.String("{}")}, nil
					}
					err = deleteSecretPolicy(ctx, client, "id", poll)
				}
				switch outcome {
				case "success":
					require.NoError(t, err)
				case "timeout":
					require.ErrorContains(t, err, "timed out")
				case "cancel":
					require.ErrorIs(t, err, context.Canceled)
				}
				want := []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond,
					3500 * time.Millisecond, 7500 * time.Millisecond}
				last := 135500 * time.Millisecond
				if outcome == "cancel" {
					last = 125500 * time.Millisecond
				}
				for elapsed := 15500 * time.Millisecond; elapsed <= last; elapsed += 10 * time.Second {
					want = append(want, elapsed)
				}
				require.Equal(t, want, times)
			})
		}
	}
}

func TestSecretPolicyPolling(t *testing.T) {
	clock := &policyClock{}
	var times []time.Time
	err := clock.polling().run(t.Context(), "test", func() (bool, error) {
		times = append(times, clock.now)
		return false, nil
	})
	require.ErrorContains(t, err, "timed out")
	expected := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second,
		4 * time.Second, 8 * time.Second}
	for elapsed := 15500 * time.Millisecond; elapsed < 130*time.Second; elapsed += 10 * time.Second {
		expected = append(expected, 10*time.Second)
	}
	require.Equal(t, expected, clock.delays)
	require.Equal(t, time.Time{}, times[0])
	require.Equal(t, time.Time{}.Add(135500*time.Millisecond), times[len(times)-1])
	expectedTimes := []time.Time{{}}
	for _, delay := range expected {
		expectedTimes = append(expectedTimes, expectedTimes[len(expectedTimes)-1].Add(delay))
	}
	require.Equal(t, expectedTimes, times)
	clock = &policyClock{}
	calls := 0
	err = clock.polling().run(t.Context(), "grace", func() (bool, error) {
		calls++
		if calls == 1 {
			clock.now = clock.now.Add(3 * time.Minute)
			return false, nil
		}
		return true, nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	require.Equal(t, []time.Duration{500 * time.Millisecond}, clock.delays)
	terminal := errors.New("terminal")
	err = clock.polling().run(t.Context(), "test", func() (bool, error) { return false, terminal })
	require.ErrorIs(t, err, terminal)
	ctx, cancel := context.WithCancel(t.Context())
	err = clock.polling().run(ctx, "cancel", func() (bool, error) { cancel(); return false, nil })
	require.ErrorIs(t, err, context.Canceled)
	calls = 0
	err = clock.polling().run(ctx, "cancel", func() (bool, error) { calls++; return true, nil })
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, calls)
	require.ErrorIs(t, defaultPolicyPolling().sleep(ctx, time.Hour), context.Canceled)
}

func TestSecretPolicyCreateCompensation(t *testing.T) {
	for _, previous := range []string{"", `{"Statement":{"Action":"old"}}`} {
		for _, failure := range []string{"identity", "visibility", "read", "json", "cancel"} {
			for _, cleanupFails := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/%t", previous, failure, cleanupFails), func(t *testing.T) {
					original := errors.New("initial failure")
					cleanup := errors.New("cleanup failure")
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					stub := &policyStub{}
					stub.put = func(ctx context.Context, in *secretsmanager.PutResourcePolicyInput,
					) (*secretsmanager.PutResourcePolicyOutput, error) {
						if len(stub.puts) > 1 {
							require.NoError(t, ctx.Err())
							_, bounded := ctx.Deadline()
							require.True(t, bounded)
							if cleanupFails {
								return nil, cleanup
							}
						}
						if failure == "identity" {
							return nil, nil
						}
						return &secretsmanager.PutResourcePolicyOutput{ARN: aws.String("id")}, nil
					}
					stub.get = func(context.Context, *secretsmanager.GetResourcePolicyInput,
					) (*secretsmanager.GetResourcePolicyOutput, error) {
						n := len(stub.gets)
						if n == 1 {
							return &secretsmanager.GetResourcePolicyOutput{
								ResourcePolicy: aws.String(previous)}, nil
						}
						if len(stub.deletes) > 0 {
							return &secretsmanager.GetResourcePolicyOutput{}, nil
						}
						if failure == "cancel" {
							cancel()
							return nil, context.Canceled
						}
						if failure == "visibility" || (failure == "read" && n == 3) {
							return nil, original
						}
						if failure == "json" && n == 3 {
							return &secretsmanager.GetResourcePolicyOutput{
								ResourcePolicy: aws.String("{")}, nil
						}
						return &secretsmanager.GetResourcePolicyOutput{}, nil
					}
					stub.del = func(ctx context.Context) error {
						require.NoError(t, ctx.Err())
						_, bounded := ctx.Deadline()
						require.True(t, bounded)
						if cleanupFails {
							return cleanup
						}
						return nil
					}
					clock := &policyClock{}
					_, err := (&SecretPolicyResource{SecretArn: "id", Policy: `{}`}).createPolicy(
						ctx, stub, clock.polling())
					require.Error(t, err)
					switch failure {
					case "visibility", "read":
						require.ErrorIs(t, err, original)
					case "cancel":
						require.ErrorIs(t, err, context.Canceled)
					case "identity":
						require.ErrorContains(t, err, "missing ARN")
					case "json":
						require.ErrorContains(t, err, "unexpected end of JSON input")
					}
					if cleanupFails {
						require.ErrorIs(t, err, cleanup)
					}
					if previous != "" {
						require.Equal(t, &secretsmanager.PutResourcePolicyInput{
							SecretId: aws.String("id"), ResourcePolicy: aws.String(previous)}, stub.puts[1])
					} else {
						require.Equal(t, []string{"id"}, stub.deletes)
					}
				})
			}
		}
	}
}

func TestSecretPolicyImmediateFailures(t *testing.T) {
	failure := errors.New("denied")
	for _, phase := range []string{"prepare", "snapshot", "put", "update-read", "delete-timeout"} {
		t.Run(phase, func(t *testing.T) {
			r := &SecretPolicyResource{SecretArn: "id", Policy: `{}`}
			stub := &policyStub{}
			clock := &policyClock{}
			switch phase {
			case "prepare":
				r.Policy = "{"
			case "snapshot", "update-read":
				stub.get = func(context.Context,
					*secretsmanager.GetResourcePolicyInput,
				) (*secretsmanager.GetResourcePolicyOutput, error) {
					return nil, failure
				}
			case "put":
				stub.put = func(context.Context, *secretsmanager.PutResourcePolicyInput,
				) (*secretsmanager.PutResourcePolicyOutput, error) {
					return nil, failure
				}
			case "delete-timeout":
				stub.get = func(context.Context, *secretsmanager.GetResourcePolicyInput,
				) (*secretsmanager.GetResourcePolicyOutput, error) {
					return &secretsmanager.GetResourcePolicyOutput{
						ResourcePolicy: aws.String(`{}`)}, nil
				}
			}
			var err error
			switch phase {
			case "update-read":
				_, err = r.updatePolicy(t.Context(), stub, "persisted", clock.polling())
			case "delete-timeout":
				err = deleteSecretPolicy(t.Context(), stub, "persisted", clock.polling())
			default:
				_, err = r.createPolicy(t.Context(), stub, clock.polling())
			}
			require.Error(t, err)
			switch phase {
			case "prepare":
				require.Empty(t, stub.calls)
			case "snapshot":
				require.Equal(t, []string{"get"}, stub.calls)
			case "put":
				require.Equal(t, []string{"get", "put"}, stub.calls)
			case "update-read":
				require.Equal(t, []string{"put", "get"}, stub.calls)
			case "delete-timeout":
				require.ErrorContains(t, err, "timed out")
			}
		})
	}
}

func TestSecretPolicyEmptyInputsReachAPI(t *testing.T) {
	client := &policyStub{put: func(context.Context, *secretsmanager.PutResourcePolicyInput,
	) (*secretsmanager.PutResourcePolicyOutput, error) {
		return &secretsmanager.PutResourcePolicyOutput{ARN: aws.String("returned")}, nil
	}}
	clock := &policyClock{}
	out, err := (&SecretPolicyResource{}).createPolicy(t.Context(), client, clock.polling())
	require.NoError(t, err)
	require.Equal(t, &SecretPolicyResourceOutput{ARN: "returned", Policy: ""}, out)
	require.Equal(t, []*secretsmanager.PutResourcePolicyInput{{
		SecretId: aws.String(""), ResourcePolicy: aws.String(""),
	}}, client.puts)
	require.Equal(t, []string{"get", "put", "get", "get"}, client.calls)
}
