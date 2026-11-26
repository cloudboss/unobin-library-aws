package iam

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/stretchr/testify/require"
)

type policyLookupFake struct {
	list    func(context.Context, *iam.ListPoliciesInput) (*iam.ListPoliciesOutput, error)
	get     func(context.Context, *iam.GetPolicyInput) (*iam.GetPolicyOutput, error)
	version func(context.Context, *iam.GetPolicyVersionInput) (*iam.GetPolicyVersionOutput, error)
}

func (f policyLookupFake) ListPolicies(ctx context.Context, in *iam.ListPoliciesInput,
	_ ...func(*iam.Options)) (*iam.ListPoliciesOutput, error) {
	return f.list(ctx, in)
}
func (f policyLookupFake) GetPolicy(ctx context.Context, in *iam.GetPolicyInput,
	_ ...func(*iam.Options)) (*iam.GetPolicyOutput, error) {
	return f.get(ctx, in)
}
func (f policyLookupFake) GetPolicyVersion(ctx context.Context, in *iam.GetPolicyVersionInput,
	_ ...func(*iam.Options)) (*iam.GetPolicyVersionOutput, error) {
	return f.version(ctx, in)
}

func TestPolicyDataSourceCanonical(t *testing.T) {
	var calls []string
	client := policyLookupFake{
		get: func(_ context.Context, in *iam.GetPolicyInput) (*iam.GetPolicyOutput, error) {
			require.Equal(t, &iam.GetPolicyInput{
				PolicyArn: aws.String("arn:aws:iam::aws:policy/lookup")}, in)
			calls = append(calls, "get")
			return &iam.GetPolicyOutput{Policy: &iamtypes.Policy{
				Arn: aws.String("canonical"), DefaultVersionId: aws.String("v7"),
				PolicyName: aws.String("remote"), Path: aws.String("/team/"),
				PolicyId: aws.String("ID"), Description: aws.String("desc"), AttachmentCount: aws.Int32(3),
				Tags: []iamtypes.Tag{{Key: aws.String("aws:system"), Value: aws.String("hidden")},
					{Key: aws.String("AWS:kept"), Value: aws.String("yes")}},
			}}, nil
		},
		version: func(_ context.Context, in *iam.GetPolicyVersionInput) (
			*iam.GetPolicyVersionOutput, error) {
			require.Equal(t, &iam.GetPolicyVersionInput{
				PolicyArn: aws.String("canonical"), VersionId: aws.String("v7")}, in)
			calls = append(calls, "version")
			return &iam.GetPolicyVersionOutput{PolicyVersion: &iamtypes.PolicyVersion{
				Document: aws.String(`%7B%22z%22%3A%22%2B+%252B%22%2C%22a%22%3A%5B2%2C1%5D%7D`)}}, nil
		},
	}
	got, err := (&PolicyDataSource{Arn: aws.String("arn:aws:iam::aws:policy/lookup")}).
		read(t.Context(), client, policyLookupClock{now: time.Now})
	require.NoError(t, err)
	require.Equal(t, &PolicyDataSourceOutput{Arn: "canonical", PolicyName: "remote", Path: "/team/",
		PolicyID: "ID", Description: "desc", AttachmentCount: 3,
		Document: `{"a":[2,1],"z":"+ %2B"}`, Tags: map[string]string{"AWS:kept": "yes"}}, got)
	require.Equal(t, []string{"get", "version"}, calls)
}

type policyFakeClock struct {
	elapsed time.Duration
	polls   []time.Duration
	waits   []time.Duration
	cancel  context.CancelFunc
}

func (c *policyFakeClock) clock() policyLookupClock {
	return policyLookupClock{
		now: func() time.Time { return time.Unix(0, 0).Add(c.elapsed) },
		sleep: func(ctx context.Context, delay time.Duration) error {
			c.waits = append(c.waits, delay)
			if c.cancel != nil {
				c.cancel()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			c.elapsed += delay
			return nil
		},
	}
}

func policySuccessClient() policyLookupFake {
	return policyLookupFake{
		get: func(context.Context, *iam.GetPolicyInput) (*iam.GetPolicyOutput, error) {
			return &iam.GetPolicyOutput{Policy: &iamtypes.Policy{
				Arn: aws.String("canonical"), DefaultVersionId: aws.String("v2")}}, nil
		},
		version: func(context.Context, *iam.GetPolicyVersionInput) (*iam.GetPolicyVersionOutput, error) {
			return &iam.GetPolicyVersionOutput{PolicyVersion: &iamtypes.PolicyVersion{}}, nil
		},
	}
}

func TestPolicyDataSourceListPages(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source PolicyDataSource
		path   *string
	}{
		{name: "omitted"},
		{name: "empty ARN and name", source: PolicyDataSource{Arn: aws.String(""),
			PolicyName: aws.String("")}},
		{name: "path and exact name", source: PolicyDataSource{PolicyName: aws.String("Exact"),
			PathPrefix: aws.String("/team/")}, path: aws.String("/team/")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := policySuccessClient()
			var requests []*iam.ListPoliciesInput
			client.list = func(_ context.Context, in *iam.ListPoliciesInput) (
				*iam.ListPoliciesOutput, error) {
				saved := *in
				requests = append(requests, &saved)
				if in.Marker == nil {
					page := &iam.ListPoliciesOutput{IsTruncated: true, Marker: aws.String("next"),
						Policies: []iamtypes.Policy{{}}}
					if tc.source.PolicyName != nil && *tc.source.PolicyName != "" {
						page.Policies = append(page.Policies, iamtypes.Policy{PolicyName: aws.String("exact")})
					}
					return page, nil
				}
				return &iam.ListPoliciesOutput{Policies: []iamtypes.Policy{{PolicyName: aws.String("Exact"),
					Arn: aws.String("selected")}}}, nil
			}
			client.get = func(_ context.Context, in *iam.GetPolicyInput) (*iam.GetPolicyOutput, error) {
				require.Equal(t, &iam.GetPolicyInput{PolicyArn: aws.String("selected")}, in)
				return &iam.GetPolicyOutput{Policy: &iamtypes.Policy{}}, nil
			}
			clock := &policyFakeClock{}
			got, err := tc.source.read(t.Context(), client, clock.clock())
			require.NoError(t, err)
			require.Equal(t, &PolicyDataSourceOutput{Tags: map[string]string{}}, got)
			require.Equal(t, []*iam.ListPoliciesInput{{PathPrefix: tc.path},
				{PathPrefix: tc.path, Marker: aws.String("next")}}, requests)
			require.Empty(t, clock.waits)
		})
	}
}

func TestPolicyDataSourceSelectionRetry(t *testing.T) {
	for _, count := range []int{0, 2} {
		for _, recover := range []bool{false, true} {
			t.Run(fmt.Sprintf("matches=%d/recover=%v", count, recover), func(t *testing.T) {
				clock := &policyFakeClock{}
				client := policySuccessClient()
				client.list = func(ctx context.Context, in *iam.ListPoliciesInput) (
					*iam.ListPoliciesOutput, error) {
					_, hasDeadline := ctx.Deadline()
					require.False(t, hasDeadline)
					require.Equal(t, &iam.ListPoliciesInput{}, in)
					clock.polls = append(clock.polls, clock.elapsed)
					n := count
					if recover && clock.elapsed == 135500*time.Millisecond {
						n = 1
					}
					policies := make([]iamtypes.Policy, n)
					for i := range policies {
						policies[i].Arn = aws.String("selected")
					}
					return &iam.ListPoliciesOutput{Policies: policies}, nil
				}
				got, err := (&PolicyDataSource{}).read(t.Context(), client, clock.clock())
				if recover {
					require.NoError(t, err)
					require.Equal(t, "canonical", got.Arn)
				} else {
					require.Nil(t, got)
					if count == 0 {
						require.ErrorContains(t, err, "no matching")
					} else {
						require.ErrorContains(t, err, "multiple IAM policies matched: 2")
					}
				}
				require.Equal(t, policyExpectedPolls(), clock.polls)
				require.Equal(t, policyExpectedWaits(), clock.waits)
			})
		}
	}
}

func policyExpectedPolls() []time.Duration {
	return []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond,
		3500 * time.Millisecond, 7500 * time.Millisecond, 15500 * time.Millisecond,
		25500 * time.Millisecond, 35500 * time.Millisecond, 45500 * time.Millisecond,
		55500 * time.Millisecond, 65500 * time.Millisecond, 75500 * time.Millisecond,
		85500 * time.Millisecond, 95500 * time.Millisecond, 105500 * time.Millisecond,
		115500 * time.Millisecond, 125500 * time.Millisecond, 135500 * time.Millisecond}
}

func policyExpectedWaits() []time.Duration {
	return []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second,
		8 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second,
		10 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second,
		10 * time.Second, 10 * time.Second, 10 * time.Second}
}

func TestPolicyDataSourceVersionRetry(t *testing.T) {
	for _, failure := range []string{"nil response", "nil member", "NoSuchEntity"} {
		for _, recover := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/recover=%v", failure, recover), func(t *testing.T) {
				clock := &policyFakeClock{}
				client := policySuccessClient()
				calls := []string{}
				client.list = func(context.Context, *iam.ListPoliciesInput) (*iam.ListPoliciesOutput, error) {
					calls = append(calls, "list")
					if clock.elapsed < 135500*time.Millisecond {
						return nil, nil
					}
					return &iam.ListPoliciesOutput{Policies: []iamtypes.Policy{{Arn: aws.String("selected")}}}, nil
				}
				client.get = func(_ context.Context, in *iam.GetPolicyInput) (*iam.GetPolicyOutput, error) {
					calls = append(calls, "get")
					require.Equal(t, &iam.GetPolicyInput{PolicyArn: aws.String("selected")}, in)
					return &iam.GetPolicyOutput{Policy: &iamtypes.Policy{
						Arn: aws.String("canonical"), DefaultVersionId: aws.String("v9")}}, nil
				}
				missing := &iamtypes.NoSuchEntityException{Message: aws.String("not propagated")}
				client.version = func(ctx context.Context, in *iam.GetPolicyVersionInput) (
					*iam.GetPolicyVersionOutput, error) {
					_, deadline := ctx.Deadline()
					require.False(t, deadline)
					require.Equal(t, &iam.GetPolicyVersionInput{PolicyArn: aws.String("canonical"),
						VersionId: aws.String("v9")}, in)
					calls = append(calls, "version")
					clock.polls = append(clock.polls, clock.elapsed-135500*time.Millisecond)
					if recover && clock.elapsed == 271*time.Second {
						return &iam.GetPolicyVersionOutput{PolicyVersion: &iamtypes.PolicyVersion{}}, nil
					}
					switch failure {
					case "nil response":
						return nil, nil
					case "nil member":
						return &iam.GetPolicyVersionOutput{}, nil
					default:
						return nil, missing
					}
				}
				got, err := (&PolicyDataSource{}).read(t.Context(), client, clock.clock())
				if recover {
					require.NoError(t, err)
					require.Equal(t, "canonical", got.Arn)
				} else {
					require.Nil(t, got)
					require.ErrorContains(t, err, `get policy version "v9" for policy "canonical"`)
					if failure == "NoSuchEntity" {
						require.ErrorIs(t, err, missing)
					}
				}
				require.Equal(t, policyExpectedPolls(), clock.polls)
				require.Equal(t, append(policyExpectedWaits(), policyExpectedWaits()...), clock.waits)
				want := []string{}
				for range policyExpectedPolls() {
					want = append(want, "list")
				}
				want = append(want, "get")
				for range policyExpectedPolls() {
					want = append(want, "version")
				}
				require.Equal(t, want, calls)
			})
		}
	}
}

func TestPolicyDataSourceErrors(t *testing.T) {
	denied := errors.New("denied")
	for _, phase := range []string{"list", "page", "get", "nil metadata", "nil policy", "version"} {
		t.Run(phase, func(t *testing.T) {
			client := policySuccessClient()
			clock := &policyFakeClock{}
			var calls []string
			client.list = func(_ context.Context, in *iam.ListPoliciesInput) (
				*iam.ListPoliciesOutput, error) {
				calls = append(calls, "list")
				if phase == "page" && in.Marker == nil {
					return &iam.ListPoliciesOutput{IsTruncated: true, Marker: aws.String("later")}, nil
				}
				return nil, denied
			}
			client.get = func(context.Context, *iam.GetPolicyInput) (*iam.GetPolicyOutput, error) {
				calls = append(calls, "get")
				switch phase {
				case "nil metadata":
					return nil, nil
				case "nil policy":
					return &iam.GetPolicyOutput{}, nil
				case "get":
					return nil, denied
				}
				return &iam.GetPolicyOutput{Policy: &iamtypes.Policy{Arn: aws.String("canonical")}}, nil
			}
			client.version = func(context.Context, *iam.GetPolicyVersionInput) (
				*iam.GetPolicyVersionOutput, error) {
				calls = append(calls, "version")
				return nil, denied
			}
			source := &PolicyDataSource{Arn: aws.String("arn:aws:iam::aws:policy/test")}
			want := []string{"get"}
			switch phase {
			case "list", "page":
				source.Arn = nil
				want = []string{"list"}
				if phase == "page" {
					want = append(want, "list")
				}
			case "version":
				want = append(want, "version")
			}
			got, err := source.read(t.Context(), client, clock.clock())
			require.Error(t, err)
			require.Nil(t, got)
			if strings.HasPrefix(phase, "nil") {
				require.ErrorContains(t, err, "no policy returned")
			} else {
				require.ErrorIs(t, err, denied)
			}
			if source.Arn != nil && phase != "version" {
				require.ErrorContains(t, err, *source.Arn)
			}
			require.Equal(t, want, calls)
			require.Empty(t, clock.waits)
		})
	}
}

func TestPolicyDataSourceDocuments(t *testing.T) {
	for _, tc := range []struct{ value, want, failure string }{
		{value: "", want: ""}, {value: "%20null%20", want: "null"},
		{value: "%20%09%0A", want: ""}, {value: "\u00a0\u2003\n", want: ""},
		{value: "%20%09%7B%7D%0A", want: "{}"}, {value: "\u00a0{}\u2003", want: "{}"},
		{value: "%20%7B+%7D%09", want: "{}"},
		{value: "%20%7B%22b%22%3A1%2C%22a%22%3A2%7D%0A", want: `{"a":2,"b":1}`},
		{value: "%20%5B2%2C1%5D%0A", want: "[2,1]"},
		{value: "12", want: "12"}, {value: "true", want: "true"},
		{value: "%22text%22", want: `"text"`},
		{value: `%7B%22b%22%3A1%2C%22a%22%3A2%7D`, want: `{"a":2,"b":1}`},
		{value: "\u00a0{\"a\":1}\u2003", failure: "normalize document"},
		{value: "\u00a0{ }\u2003", failure: "normalize document"},
		{value: "%XY", failure: "decode document"}, {value: "%257B%257D", failure: "normalize document"},
		{value: "{", failure: "normalize document"}, {value: "{}+{}", failure: "normalize document"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			client := policySuccessClient()
			client.version = func(context.Context, *iam.GetPolicyVersionInput) (
				*iam.GetPolicyVersionOutput, error) {
				return &iam.GetPolicyVersionOutput{PolicyVersion: &iamtypes.PolicyVersion{
					Document: aws.String(tc.value)}}, nil
			}
			got, err := (&PolicyDataSource{Arn: aws.String("arn:aws:iam::aws:policy/test")}).
				read(t.Context(), client, (&policyFakeClock{}).clock())
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)
				require.ErrorContains(t, err, "canonical")
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, &PolicyDataSourceOutput{Arn: "canonical", Document: tc.want,
				Tags: map[string]string{}}, got)
		})
	}
}

func TestPolicyDataSourceARNPreparation(t *testing.T) {
	for _, value := range []string{"bad", "arn::iam::aws:resource", "arn:aws2:iam::aws:r",
		"arn:aws:iam:useast1:aws:r", "arn:aws:iam::123:r", "arn:aws:iam::aws:"} {
		t.Run(value, func(t *testing.T) {
			got, err := (&PolicyDataSource{Arn: aws.String(value)}).read(t.Context(),
				policyLookupFake{}, (&policyFakeClock{}).clock())
			require.ErrorContains(t, err, "must be a valid ARN")
			require.Nil(t, got)
		})
	}
	for _, value := range []string{"", "arn:aws:s3:::bucket", "arn:aws-us-gov:ec2:us-gov-west-1:aws:r",
		"arn:aws:other:us-east-1:aws-managed:r", "arn:aws:other::third-party:r",
		"arn:aws:other::partner-managed:r", "arn:aws:other::aws-marketplace:r",
		"arn:aws:other::cw1234567890:r", "arn:aws:other::123456789012:r"} {
		t.Run(value, func(t *testing.T) {
			request, err := (&PolicyDataSource{Arn: aws.String(value)}).prepareLookup()
			require.NoError(t, err)
			require.Equal(t, &iam.ListPoliciesInput{}, request)
		})
	}
}

func TestPolicyDataSourceCancellation(t *testing.T) {
	for _, phase := range []string{"list", "version"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clock := &policyFakeClock{cancel: cancel}
			client := policySuccessClient()
			source := &PolicyDataSource{}
			if phase == "list" {
				client.list = func(context.Context, *iam.ListPoliciesInput) (*iam.ListPoliciesOutput, error) {
					return nil, nil
				}
			} else {
				source.Arn = aws.String("arn:aws:iam::aws:policy/test")
				client.version = func(context.Context, *iam.GetPolicyVersionInput) (
					*iam.GetPolicyVersionOutput, error) {
					return nil, nil
				}
			}
			got, err := source.read(ctx, client, clock.clock())
			require.ErrorIs(t, err, context.Canceled)
			require.Nil(t, got)
			require.Equal(t, []time.Duration{500 * time.Millisecond}, clock.waits)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, sleepPolicyLookup(ctx, time.Hour), context.Canceled)
	require.NoError(t, sleepPolicyLookup(t.Context(), 0))
}

func TestPolicyDataSourcePageCardinality(t *testing.T) {
	clock := &policyFakeClock{}
	client := policySuccessClient()
	var requests []*iam.ListPoliciesInput
	client.list = func(_ context.Context, in *iam.ListPoliciesInput) (
		*iam.ListPoliciesOutput, error) {
		saved := *in
		requests = append(requests, &saved)
		return &iam.ListPoliciesOutput{
			Policies:    []iamtypes.Policy{{PolicyName: aws.String("Exact"), Arn: aws.String("same")}},
			IsTruncated: in.Marker == nil, Marker: aws.String("next"),
		}, nil
	}
	got, err := (&PolicyDataSource{PolicyName: aws.String("Exact")}).
		read(t.Context(), client, clock.clock())
	require.Nil(t, got)
	require.ErrorContains(t, err, "multiple IAM policies matched: 2")
	var want []*iam.ListPoliciesInput
	for range policyExpectedPolls() {
		want = append(want, &iam.ListPoliciesInput{}, &iam.ListPoliciesInput{Marker: aws.String("next")})
	}
	require.Equal(t, want, requests)
}

func TestPolicyDataSourceMetadataDoesNotRetry(t *testing.T) {
	clock := &policyFakeClock{}
	client := policySuccessClient()
	missing := &iamtypes.NoSuchEntityException{Message: aws.String("metadata missing")}
	calls := []string{}
	client.get = func(_ context.Context, in *iam.GetPolicyInput) (*iam.GetPolicyOutput, error) {
		require.Equal(t, &iam.GetPolicyInput{PolicyArn: aws.String("arn:aws:s3:::bucket")}, in)
		calls = append(calls, "get")
		return nil, missing
	}
	got, err := (&PolicyDataSource{Arn: aws.String("arn:aws:s3:::bucket")}).
		read(t.Context(), client, clock.clock())
	require.Nil(t, got)
	require.ErrorIs(t, err, missing)
	require.ErrorContains(t, err, `get policy "arn:aws:s3:::bucket"`)
	require.Equal(t, []string{"get"}, calls)
	require.Empty(t, clock.waits)
}

func TestPolicyLookupSlowAttemptAndCanceledContext(t *testing.T) {
	clock := &policyFakeClock{}
	sentinel := errors.New("pending")
	err := retryPolicyLookup(t.Context(), clock.clock(), func() (bool, error) {
		clock.polls = append(clock.polls, clock.elapsed)
		clock.elapsed += 130 * time.Second
		return true, sentinel
	})
	require.ErrorIs(t, err, sentinel)
	require.Equal(t, []time.Duration{0, 130500 * time.Millisecond}, clock.polls)
	require.Equal(t, []time.Duration{500 * time.Millisecond}, clock.waits)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = retryPolicyLookup(ctx, clock.clock(), func() (bool, error) {
		t.Fatal("canceled lookup invoked an API")
		return false, nil
	})
	require.ErrorIs(t, err, context.Canceled)
}
