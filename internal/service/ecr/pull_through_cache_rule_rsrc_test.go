package ecr

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

type pullCacheFake struct {
	calls                                 []any
	pages                                 []*ecr.DescribePullThroughCacheRulesOutput
	readErrors                            []error
	createError, updateError, deleteError error
	created                               *ecr.CreatePullThroughCacheRuleOutput
	cleanup                               func(context.Context)
	afterRead                             func()
}

func (f *pullCacheFake) CreatePullThroughCacheRule(_ context.Context,
	in *ecr.CreatePullThroughCacheRuleInput, _ ...func(*ecr.Options),
) (*ecr.CreatePullThroughCacheRuleOutput, error) {
	f.calls = append(f.calls, in)
	return f.created, f.createError
}
func (f *pullCacheFake) DescribePullThroughCacheRules(ctx context.Context,
	in *ecr.DescribePullThroughCacheRulesInput, _ ...func(*ecr.Options),
) (*ecr.DescribePullThroughCacheRulesOutput, error) {
	f.calls = append(f.calls, in)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var err error
	if len(f.readErrors) > 0 {
		err, f.readErrors = f.readErrors[0], f.readErrors[1:]
	}
	if len(f.pages) == 0 {
		return &ecr.DescribePullThroughCacheRulesOutput{}, err
	}
	page := f.pages[0]
	f.pages = f.pages[1:]
	if f.afterRead != nil {
		f.afterRead()
	}
	return page, err
}
func (f *pullCacheFake) UpdatePullThroughCacheRule(_ context.Context,
	in *ecr.UpdatePullThroughCacheRuleInput, _ ...func(*ecr.Options),
) (*ecr.UpdatePullThroughCacheRuleOutput, error) {
	f.calls = append(f.calls, in)
	return &ecr.UpdatePullThroughCacheRuleOutput{}, f.updateError
}
func (f *pullCacheFake) DeletePullThroughCacheRule(ctx context.Context,
	in *ecr.DeletePullThroughCacheRuleInput, _ ...func(*ecr.Options),
) (*ecr.DeletePullThroughCacheRuleOutput, error) {
	f.calls = append(f.calls, in)
	if f.cleanup != nil {
		f.cleanup(ctx)
	}
	return &ecr.DeletePullThroughCacheRuleOutput{}, f.deleteError
}
func pullCacheRule() types.PullThroughCacheRule {
	return types.PullThroughCacheRule{EcrRepositoryPrefix: aws.String("cache"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws"), RegistryId: aws.String("123456789012"),
		CredentialArn:            aws.String("arn:aws:secretsmanager:us-east-1:123456789012:secret:a"),
		CustomRoleArn:            aws.String("arn:aws:iam::123456789012:role/a"),
		UpstreamRepositoryPrefix: aws.String("ROOT")}
}
func pullCachePage(rules ...types.PullThroughCacheRule) *ecr.DescribePullThroughCacheRulesOutput {
	return &ecr.DescribePullThroughCacheRulesOutput{PullThroughCacheRules: rules}
}
func pullCacheOutput() *PullThroughCacheRuleResourceOutput {
	rule := pullCacheRule()
	return &PullThroughCacheRuleResourceOutput{ECRRepositoryPrefix: "cache",
		UpstreamRegistryURL: "public.ecr.aws", RegistryID: "123456789012", Region: "us-east-1",
		CredentialARN: rule.CredentialArn, CustomRoleARN: rule.CustomRoleArn,
		UpstreamRepositoryPrefix: rule.UpstreamRepositoryPrefix}
}
func TestPullCacheCreateIncompleteIdentityCleanup(t *testing.T) {
	denied := errors.New("cleanup denied")
	for _, tc := range []struct {
		name, missing string
		registry      *string
		noResponse    bool
		cancel        bool
		cleanupError  error
	}{
		{name: "prefix", missing: "prefix", registry: aws.String("123456789012")},
		{name: "registry", missing: "registry", registry: aws.String("123456789012")},
		{name: "region", missing: "region", registry: aws.String("123456789012")},
		{name: "unknown registry", missing: "registry"},
		{name: "empty registry", missing: "registry", registry: aws.String("")},
		{name: "nil response", missing: "prefix", noResponse: true},
		{name: "canceled cleanup failure", missing: "registry", cancel: true,
			registry: aws.String("123456789012"), cleanupError: denied},
		{name: "cleanup absent", missing: "prefix",
			cleanupError: fmt.Errorf("wrapped: %w", &types.PullThroughCacheRuleNotFoundException{})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rule := pullCacheRule()
			rule.EcrRepositoryPrefix = aws.String("describe-prefix")
			rule.RegistryId = aws.String("999999999999")
			region := "us-east-1"
			switch tc.missing {
			case "prefix":
				rule.EcrRepositoryPrefix = nil
			case "registry":
				rule.RegistryId = nil
			case "region":
				region = ""
			}
			f := &pullCacheFake{
				pages:       []*ecr.DescribePullThroughCacheRulesOutput{pullCachePage(rule)},
				created:     &ecr.CreatePullThroughCacheRuleOutput{RegistryId: tc.registry},
				deleteError: tc.cleanupError,
				cleanup: func(ctx context.Context) {
					require.NoError(t, ctx.Err())
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					require.InDelta(t, 120, time.Until(deadline).Seconds(), 1)
				},
			}
			if tc.noResponse {
				f.created = nil
			}
			if tc.cancel {
				f.afterRead = cancel
			}
			r := &PullThroughCacheRuleResource{
				ECRRepositoryPrefix: "cache", UpstreamRegistryURL: "public.ecr.aws"}
			out, err := r.createPullCache(ctx, f, region)
			require.ErrorContains(t, err, "saved identity requires prefix, registry-id and region")
			require.Nil(t, out)
			if tc.cleanupError == denied {
				require.ErrorIs(t, err, denied)
			} else if tc.cleanupError != nil {
				require.NotErrorIs(t, err, tc.cleanupError)
			}
			cleanup := &ecr.DeletePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("cache")}
			if !tc.noResponse && aws.ToString(tc.registry) != "" {
				cleanup.RegistryId = tc.registry
			}
			require.Equal(t, []any{&ecr.CreatePullThroughCacheRuleInput{
				EcrRepositoryPrefix: aws.String("cache"), UpstreamRegistryUrl: aws.String("public.ecr.aws")},
				&ecr.DescribePullThroughCacheRulesInput{EcrRepositoryPrefixes: []string{"cache"}},
				cleanup}, f.calls)
		})
	}
}

func TestPullCachePrepare(t *testing.T) {
	r := &PullThroughCacheRuleResource{ECRRepositoryPrefix: "cache", UpstreamRegistryURL: ""}
	in, err := r.preparePullCache("cache")
	require.NoError(t, err)
	require.Equal(t, &ecr.CreatePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("cache"),
		UpstreamRegistryUrl: aws.String("")}, in)
	for _, value := range []string{"", "arn:aws::::resource", "arn:aws-custom:custom::aws-managed:x:y",
		"arn:aws:other:us-iso-east-1:cwabcdefghij:é", "arn:aws:iam::123456789012:role/a"} {
		t.Run(value, func(t *testing.T) {
			r.CredentialARN = aws.String(value)
			r.CustomRoleARN = aws.String(value)
			in, err := r.preparePullCache("saved")
			require.NoError(t, err)
			require.Equal(t, "saved", aws.ToString(in.EcrRepositoryPrefix))
			if value == "" {
				require.Nil(t, in.CredentialArn)
				require.Nil(t, in.CustomRoleArn)
			} else {
				require.Equal(t, value, *in.CredentialArn)
				require.Equal(t, value, *in.CustomRoleArn)
			}
		})
	}
	for _, value := range []string{" arn:aws::::x", "arn:other::::x", "arn:aws:s:BAD::x",
		"arn:aws:s::123:x", "arn:aws:s:::"} {
		for _, field := range []string{"credential", "role"} {
			r.CredentialARN = nil
			r.CustomRoleARN = nil
			if field == "credential" {
				r.CredentialARN = aws.String(value)
			} else {
				r.CustomRoleARN = aws.String(value)
			}
			_, err := r.preparePullCache("cache")
			require.Error(t, err)
		}
	}
}
func TestPullCacheReadPagination(t *testing.T) {
	first := pullCachePage()
	first.NextToken = aws.String("one")
	second := pullCachePage()
	second.NextToken = aws.String("one")
	third := pullCachePage(pullCacheRule())
	third.NextToken = aws.String("")
	f := &pullCacheFake{pages: []*ecr.DescribePullThroughCacheRulesOutput{first, second, third}}
	out, err := readPullCache(t.Context(), f, "cache", "us-east-1", true)
	require.NoError(t, err)
	require.Equal(t, pullCacheOutput(), out)
	require.Equal(t, []any{&ecr.DescribePullThroughCacheRulesInput{
		EcrRepositoryPrefixes: []string{"cache"}}, &ecr.DescribePullThroughCacheRulesInput{
		EcrRepositoryPrefixes: []string{"cache"}, NextToken: aws.String("one")},
		&ecr.DescribePullThroughCacheRulesInput{EcrRepositoryPrefixes: []string{"cache"},
			NextToken: aws.String("one")}}, f.calls)
	rule := pullCacheRule()
	rule.CredentialArn = nil
	rule.CustomRoleArn = nil
	rule.UpstreamRepositoryPrefix = nil
	out, err = readPullCache(t.Context(),
		&pullCacheFake{pages: []*ecr.DescribePullThroughCacheRulesOutput{
			pullCachePage(rule)}}, "cache", "eu-west-1", true)
	require.NoError(t, err)
	require.Equal(t, &PullThroughCacheRuleResourceOutput{ECRRepositoryPrefix: "cache",
		UpstreamRegistryURL: "public.ecr.aws", RegistryID: "123456789012", Region: "eu-west-1"}, out)
}
func TestPullCacheReadErrors(t *testing.T) {
	cause := errors.New("read denied")
	for _, established := range []bool{true, false} {
		for _, tc := range []struct {
			name   string
			pages  []*ecr.DescribePullThroughCacheRulesOutput
			errs   []error
			absent bool
			cause  error
		}{
			{name: "empty", absent: true},
			{name: "typed", errs: []error{fmt.Errorf("wrapped: %w",
				&types.PullThroughCacheRuleNotFoundException{})}, absent: true},
			{name: "multiple", pages: []*ecr.DescribePullThroughCacheRulesOutput{
				{PullThroughCacheRules: []types.PullThroughCacheRule{pullCacheRule()},
					NextToken: aws.String("next")},
				pullCachePage(pullCacheRule())}, absent: true},
			{name: "second page error", pages: []*ecr.DescribePullThroughCacheRulesOutput{
				{NextToken: aws.String("next")}}, errs: []error{nil, cause}, cause: cause},
		} {
			t.Run(fmt.Sprintf("%s/%v", tc.name, established), func(t *testing.T) {
				f := &pullCacheFake{pages: tc.pages, readErrors: tc.errs}
				_, err := readPullCache(t.Context(), f, "cache", "us-east-1", established)
				require.Error(t, err)
				if tc.absent && established {
					require.ErrorIs(t, err, runtime.ErrNotFound)
				} else {
					require.NotErrorIs(t, err, runtime.ErrNotFound)
					require.ErrorContains(t, err, "cache")
				}
				if tc.cause != nil {
					require.ErrorIs(t, err, tc.cause)
				}
				if tc.name == "multiple" && !established {
					require.ErrorContains(t, err, "2")
				}
			})
		}
	}
}
func TestPullCacheCreateAndCleanup(t *testing.T) {
	r := &PullThroughCacheRuleResource{
		ECRRepositoryPrefix: "cache", UpstreamRegistryURL: "public.ecr.aws"}
	f := &pullCacheFake{
		pages: []*ecr.DescribePullThroughCacheRulesOutput{pullCachePage(pullCacheRule())}}
	out, err := r.createPullCache(t.Context(), f, "us-east-1")
	require.NoError(t, err)
	require.Equal(t, pullCacheOutput(), out)
	require.Equal(t, []any{&ecr.CreatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("cache"),
		UpstreamRegistryUrl: aws.String("public.ecr.aws")}, &ecr.DescribePullThroughCacheRulesInput{
		EcrRepositoryPrefixes: []string{"cache"}}}, f.calls)
	denied := errors.New("denied")
	for _, registry := range []string{"", "123456789012"} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		f = &pullCacheFake{
			created:     &ecr.CreatePullThroughCacheRuleOutput{RegistryId: aws.String(registry)},
			deleteError: denied, cleanup: func(ctx context.Context) {
				require.NoError(t, ctx.Err())
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 120, time.Until(deadline).Seconds(), 1)
			}}
		_, err = r.createPullCache(ctx, f, "us-east-1")
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, denied)
		deletion := f.calls[2].(*ecr.DeletePullThroughCacheRuleInput)
		expected := &ecr.DeletePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("cache")}
		if registry != "" {
			expected.RegistryId = aws.String(registry)
		}
		require.Equal(t, expected, deletion)
	}
	for _, cause := range []error{denied, &types.PullThroughCacheRuleAlreadyExistsException{}} {
		f = &pullCacheFake{createError: cause}
		_, err = r.createPullCache(t.Context(), f, "us-east-1")
		require.ErrorIs(t, err, cause)
		require.Equal(t, []any{&ecr.CreatePullThroughCacheRuleInput{
			EcrRepositoryPrefix: aws.String("cache"),
			UpstreamRegistryUrl: aws.String("public.ecr.aws")}}, f.calls)
	}
	f = &pullCacheFake{deleteError: &types.PullThroughCacheRuleNotFoundException{}}
	_, err = r.createPullCache(t.Context(), f, "us-east-1")
	require.Error(t, err)
	require.NotErrorIs(t, err, runtime.ErrNotFound)
}
func TestPullCacheUpdate(t *testing.T) {
	for _, observed := range []bool{false, true} {
		for _, mode := range []string{
			"credential", "role", "remove-nil", "remove-empty", "drift", "computed",
		} {
			t.Run(fmt.Sprintf("%s/%v", mode, observed), func(t *testing.T) {
				old := PullThroughCacheRuleResource{
					ECRRepositoryPrefix: "cache", CredentialARN: pullCacheRule().CredentialArn,
					CustomRoleARN: pullCacheRule().CustomRoleArn}
				r := old
				current := pullCacheOutput()
				switch mode {
				case "credential":
					r.CredentialARN = aws.String("arn:aws::::new")
				case "role":
					r.CustomRoleARN = aws.String("arn:aws::::new")
				case "remove-nil":
					r.CredentialARN = nil
					r.CustomRoleARN = nil
				case "remove-empty":
					r.CredentialARN = aws.String("")
					r.CustomRoleARN = aws.String("")
				case "drift":
					current.CredentialARN = aws.String("arn:aws::::drift")
				case "computed":
					r.CredentialARN = nil
					r.CustomRoleARN = nil
					old = r
				}
				prior := pullCachePrior{Inputs: old, Outputs: current}
				if observed {
					prior.Outputs = pullCacheOutput()
					prior.Observed = current
				}
				f := &pullCacheFake{
					pages: []*ecr.DescribePullThroughCacheRulesOutput{pullCachePage(pullCacheRule())}}
				out, err := r.updatePullCache(t.Context(), f, prior)
				require.NoError(t, err)
				if mode == "computed" {
					require.Equal(t, current, out)
					require.Empty(t, f.calls)
					return
				}
				require.Equal(t, pullCacheOutput(), out)
				request := &ecr.UpdatePullThroughCacheRuleInput{EcrRepositoryPrefix: aws.String("cache")}
				if mode != "remove-nil" && mode != "remove-empty" {
					request.CredentialArn = r.CredentialARN
					request.CustomRoleArn = r.CustomRoleARN
				}
				require.Equal(t, []any{request, &ecr.DescribePullThroughCacheRulesInput{
					EcrRepositoryPrefixes: []string{"cache"}}}, f.calls)
			})
		}
	}
}
func TestPullCacheDelete(t *testing.T) {
	for _, cause := range []error{nil, fmt.Errorf("wrapped: %w",
		&types.PullThroughCacheRuleNotFoundException{}), errors.New("denied")} {
		f := &pullCacheFake{deleteError: cause}
		err := deletePullCache(t.Context(), f, pullCacheOutput())
		if cause != nil && cause.Error() == "denied" {
			require.ErrorIs(t, err, cause)
		} else {
			require.NoError(t, err)
		}
		require.Equal(t, []any{&ecr.DeletePullThroughCacheRuleInput{
			EcrRepositoryPrefix: aws.String("cache"),
			RegistryId:          aws.String("123456789012")}}, f.calls)
	}
}

func TestPullCacheSavedIdentity(t *testing.T) {
	for _, field := range []string{"nil", "prefix", "registry", "region"} {
		t.Run(field, func(t *testing.T) {
			saved := pullCacheOutput()
			switch field {
			case "nil":
				saved = nil
			case "prefix":
				saved.ECRRepositoryPrefix = ""
			case "registry":
				saved.RegistryID = ""
			case "region":
				saved.Region = ""
			}
			f := &pullCacheFake{}
			require.Error(t, deletePullCache(t.Context(), f, saved))
			require.Empty(t, f.calls)
			r := &PullThroughCacheRuleResource{ECRRepositoryPrefix: "desired"}
			prior := pullCachePrior{Outputs: saved}
			_, err := r.Read(t.Context(), nil, prior)
			require.ErrorContains(t, err, "saved identity")
			_, err = r.Update(t.Context(), nil, prior)
			require.ErrorContains(t, err, "saved identity")
			require.ErrorContains(t, r.Delete(t.Context(), nil, prior), "saved identity")
		})
	}
}
func TestPullCacheMutationErrorsAndParserPreflight(t *testing.T) {
	cause := errors.New("update denied")
	r := &PullThroughCacheRuleResource{CredentialARN: aws.String("arn:aws::::new")}
	f := &pullCacheFake{updateError: cause}
	_, err := r.updatePullCache(t.Context(), f, pullCachePrior{Outputs: pullCacheOutput()})
	require.ErrorIs(t, err, cause)
	require.ErrorContains(t, err, "updating ECR Pull Through Cache Rule (cache)")
	require.Equal(t, []any{&ecr.UpdatePullThroughCacheRuleInput{
		EcrRepositoryPrefix: aws.String("cache"),
		CredentialArn:       aws.String("arn:aws::::new")}}, f.calls)
	r.CredentialARN = aws.String("bad")
	f = &pullCacheFake{}
	_, err = r.createPullCache(t.Context(), f, "us-east-1")
	require.Error(t, err)
	_, err = r.updatePullCache(t.Context(), f, pullCachePrior{Outputs: pullCacheOutput()})
	require.Error(t, err)
	require.Empty(t, f.calls)
	rule := pullCacheRule()
	r.CredentialARN = rule.CredentialArn
	f = &pullCacheFake{}
	_, err = r.updatePullCache(t.Context(), f, pullCachePrior{Outputs: pullCacheOutput()})
	require.ErrorIs(t, err, runtime.ErrNotFound)
}
