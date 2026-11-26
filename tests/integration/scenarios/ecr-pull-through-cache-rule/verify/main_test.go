package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/stretchr/testify/require"
)

type fakeDescribe struct {
	requests []*ecr.DescribePullThroughCacheRulesInput
	rules    []types.PullThroughCacheRule
	err      error
}

func (f *fakeDescribe) DescribePullThroughCacheRules(_ context.Context,
	in *ecr.DescribePullThroughCacheRulesInput, _ ...func(*ecr.Options),
) (*ecr.DescribePullThroughCacheRulesOutput, error) {
	f.requests = append(f.requests, in)
	return &ecr.DescribePullThroughCacheRulesOutput{PullThroughCacheRules: f.rules}, f.err
}
func TestVerifyRule(t *testing.T) {
	base := types.PullThroughCacheRule{EcrRepositoryPrefix: aws.String("unobin-it-cache"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws"), UpstreamRepositoryPrefix: aws.String("ROOT"),
		RegistryId: aws.String("123456789012")}
	denied := errors.New("denied")
	for _, tc := range []struct {
		name, phase string
		rule        *types.PullThroughCacheRule
		err         error
		want        string
	}{
		{name: "applied", phase: "applied", rule: &base},
		{name: "updated", phase: "updated", rule: &base, want: "custom role"},
		{name: "absent", phase: "destroyed"},
		{name: "typed absent", phase: "destroyed", err: &types.PullThroughCacheRuleNotFoundException{}},
		{name: "still present", phase: "destroyed", rule: &base, want: "remain"},
		{name: "missing", phase: "applied", want: "got 0"},
		{name: "denied", phase: "applied", err: denied, want: "denied"},
		{name: "unknown phase", phase: "unknown", rule: &base, want: "unknown phase"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDescribe{err: tc.err}
			if tc.rule != nil {
				f.rules = []types.PullThroughCacheRule{*tc.rule}
			}
			err := verifyRule(t.Context(), f, tc.phase)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, []*ecr.DescribePullThroughCacheRulesInput{
				{EcrRepositoryPrefixes: []string{"unobin-it-cache"}}}, f.requests)
		})
	}
	updated := base
	updated.CustomRoleArn = aws.String("arn:aws:iam::123456789012:role/unobin-it-pull-cache")
	require.NoError(t, verifyRule(t.Context(), &fakeDescribe{rules: []types.PullThroughCacheRule{
		updated}}, "updated"))
	updated.UpstreamRegistryUrl = aws.String("wrong")
	require.ErrorContains(t, verifyRule(t.Context(), &fakeDescribe{rules: []types.PullThroughCacheRule{
		updated}}, "updated"), "unexpected rule")
}
