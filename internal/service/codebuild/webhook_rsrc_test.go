package codebuild

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/codebuild/types"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookMinimalRequest(t *testing.T) {
	r := WebhookResource{ProjectName: "project"}
	assert.Equal(t, &sdk.CreateWebhookInput{ProjectName: aws.String("project")},
		r.prepareWebhook(nil))
}

type webhookFake struct {
	calls                                    []string
	createIn                                 *sdk.CreateWebhookInput
	updateIn                                 *sdk.UpdateWebhookInput
	deleteIn                                 *sdk.DeleteWebhookInput
	readIn                                   *sdk.BatchGetProjectsInput
	createOut                                *sdk.CreateWebhookOutput
	readOut                                  *sdk.BatchGetProjectsOutput
	createErr, readErr, updateErr, deleteErr error
	cleanup                                  func(context.Context)
}

func (c *webhookFake) CreateWebhook(ctx context.Context, in *sdk.CreateWebhookInput,
	_ ...func(*sdk.Options)) (*sdk.CreateWebhookOutput, error) {
	c.calls = append(c.calls, "create")
	c.createIn = in
	return c.createOut, c.createErr
}
func (c *webhookFake) BatchGetProjects(ctx context.Context, in *sdk.BatchGetProjectsInput,
	_ ...func(*sdk.Options)) (*sdk.BatchGetProjectsOutput, error) {
	c.calls = append(c.calls, "read")
	c.readIn = in
	return c.readOut, c.readErr
}
func (c *webhookFake) UpdateWebhook(ctx context.Context, in *sdk.UpdateWebhookInput,
	_ ...func(*sdk.Options)) (*sdk.UpdateWebhookOutput, error) {
	c.calls = append(c.calls, "update")
	c.updateIn = in
	return &sdk.UpdateWebhookOutput{Webhook: &types.Webhook{Secret: aws.String("ignore")}}, c.updateErr
}
func (c *webhookFake) DeleteWebhook(ctx context.Context, in *sdk.DeleteWebhookInput,
	_ ...func(*sdk.Options)) (*sdk.DeleteWebhookOutput, error) {
	c.calls = append(c.calls, "delete")
	c.deleteIn = in
	if c.cleanup != nil {
		c.cleanup(ctx)
	}
	return &sdk.DeleteWebhookOutput{}, c.deleteErr
}

func webhookResponse(w *types.Webhook) *sdk.BatchGetProjectsOutput {
	return &sdk.BatchGetProjectsOutput{Projects: []types.Project{{Webhook: w}}}
}

func TestWebhookCreateReadSecret(t *testing.T) {
	c := &webhookFake{
		createOut: &sdk.CreateWebhookOutput{Webhook: &types.Webhook{Secret: aws.String("saved")}},
		readOut:   webhookResponse(&types.Webhook{Secret: aws.String("ignore"), BuildType: "BUILD"}),
	}
	r := WebhookResource{ProjectName: "project", ManualCreation: aws.Bool(true)}
	out, err := r.createWebhook(t.Context(), c)
	require.NoError(t, err)
	assert.Equal(t, &WebhookResourceOutput{ProjectName: "project", ManualCreation: true,
		Secret: "saved", BuildType: "BUILD", FilterGroups: [][]WebhookFilterOutput{}}, out)
	assert.Equal(t, []string{"create", "read"}, c.calls)
	assert.Equal(t, &sdk.BatchGetProjectsInput{Names: []string{"project"}}, c.readIn)
}

func TestWebhookFullRequestAndProjection(t *testing.T) {
	roles := []string{"GITHUB_WRITE", "GITHUB_READ", "GITHUB_READ"}
	filters := [][]WebhookFilter{
		{}, {{Type: "HEAD_REF", Pattern: "[", ExcludeMatchedPattern: aws.Bool(true)},
			{Type: "EVENT", Pattern: "PUSH"}, {Type: "EVENT", Pattern: "PUSH"}},
		{{Type: "HEAD_REF", Pattern: "[", ExcludeMatchedPattern: aws.Bool(true)},
			{Type: "EVENT", Pattern: "PUSH"}, {Type: "EVENT", Pattern: "PUSH"}},
	}
	r := WebhookResource{ProjectName: "strange name /", BranchFilter: aws.String(""),
		BuildType: aws.String("BUILD_BATCH"), FilterGroups: &filters, ManualCreation: aws.Bool(false),
		PullRequestBuildPolicy: &WebhookPolicy{RequiresCommentApproval: "ALL_PULL_REQUESTS",
			ApproverRoles: &roles},
		ScopeConfiguration: &WebhookScope{Name: "", Domain: aws.String(""), Scope: "GITHUB_GLOBAL"},
	}
	expectedFilters := [][]types.WebhookFilter{{
		{Type: "HEAD_REF", Pattern: aws.String("["), ExcludeMatchedPattern: aws.Bool(true)},
		{Type: "EVENT", Pattern: aws.String("PUSH"), ExcludeMatchedPattern: aws.Bool(false)},
		{Type: "EVENT", Pattern: aws.String("PUSH"), ExcludeMatchedPattern: aws.Bool(false)},
	}}
	in := r.prepareWebhook(nil)
	assert.Equal(t, &sdk.CreateWebhookInput{
		ProjectName: aws.String("strange name /"), BuildType: "BUILD_BATCH",
		FilterGroups: expectedFilters,
		PullRequestBuildPolicy: &types.PullRequestBuildPolicy{
			RequiresCommentApproval: "ALL_PULL_REQUESTS",
			ApproverRoles:           []types.PullRequestBuildApproverRole{"GITHUB_READ", "GITHUB_WRITE"}},
		ScopeConfiguration: &types.ScopeConfiguration{Name: aws.String(""), Scope: "GITHUB_GLOBAL"},
	}, in)
	saved := &WebhookResourceOutput{ProjectName: "persisted", Secret: "saved", ManualCreation: true}
	out := webhookOutput(&types.Webhook{
		BranchFilter: aws.String("branch"), BuildType: "BUILD_BATCH", FilterGroups: expectedFilters,
		PayloadUrl: aws.String("payload"), Url: aws.String("url"), Secret: aws.String("ignore"),
		ScopeConfiguration: in.ScopeConfiguration,
		PullRequestBuildPolicy: &types.PullRequestBuildPolicy{
			RequiresCommentApproval: "FORK_PULL_REQUESTS",
			ApproverRoles: []types.PullRequestBuildApproverRole{
				"GITHUB_WRITE", "", "GITHUB_READ", "GITHUB_READ"}},
	}, saved)
	assert.Equal(t, &WebhookResourceOutput{
		ProjectName: "persisted", Secret: "saved", ManualCreation: true,
		BranchFilter: "branch", BuildType: "BUILD_BATCH", PayloadUrl: "payload", Url: "url",
		FilterGroups: [][]WebhookFilterOutput{{
			{Type: "HEAD_REF", Pattern: "[", ExcludeMatchedPattern: true},
			{Type: "EVENT", Pattern: "PUSH"}, {Type: "EVENT", Pattern: "PUSH"}}},
		ScopeConfiguration: &WebhookScopeOutput{Scope: "GITHUB_GLOBAL"},
		PullRequestBuildPolicy: &WebhookPolicyOutput{RequiresCommentApproval: "FORK_PULL_REQUESTS",
			ApproverRoles: []string{"GITHUB_READ", "GITHUB_WRITE"}},
	}, out)
	filters = [][]WebhookFilter{{{Type: "EVENT", Pattern: ""}}}
	assert.Equal(t, [][]types.WebhookFilter{{{Type: "EVENT", ExcludeMatchedPattern: aws.Bool(false)}}},
		r.prepareWebhook(nil).FilterGroups)
}

func TestWebhookUpdateRequests(t *testing.T) {
	branch := WebhookResource{ProjectName: "persisted", BranchFilter: aws.String("old")}
	groupValues := [][]WebhookFilter{{{Type: "EVENT", Pattern: "PUSH"}}}
	groups := WebhookResource{ProjectName: "persisted", FilterGroups: &groupValues}
	emptyValues := [][]WebhookFilter{{}, {}}
	empty := WebhookResource{ProjectName: "persisted", FilterGroups: &emptyValues}
	none := WebhookResource{ProjectName: "persisted"}
	for _, tc := range []struct {
		name            string
		before, desired WebhookResource
		expected        *sdk.UpdateWebhookInput
	}{
		{"branch-to-groups", branch, groups, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
			FilterGroups: groups.prepareWebhook(nil).FilterGroups}},
		{"groups-to-branch", groups, branch, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
			BranchFilter: aws.String("old")}},
		{"groups-to-none", groups, none, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
			BranchFilter: aws.String("")}},
		{"branch-to-none", branch, none, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
			BranchFilter: aws.String("")}},
		{"empty-groups", branch, empty, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
			BranchFilter: aws.String("")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := &WebhookResourceOutput{ProjectName: "persisted", Secret: "saved"}
			c := &webhookFake{readOut: webhookResponse(&types.Webhook{})}
			out, err := tc.desired.updateWebhook(t.Context(), c, runtime.Prior[
				WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
			]{Inputs: tc.before, Outputs: saved})
			require.NoError(t, err)
			assert.Equal(t, tc.expected, c.updateIn)
			assert.Equal(t, []string{"update", "read"}, c.calls)
			assert.Equal(t, "saved", out.Secret)
		})
	}
}

func TestWebhookComputedPolicyAndBuildRemoval(t *testing.T) {
	observed := &WebhookResourceOutput{ProjectName: "persisted", BuildType: "BUILD_BATCH",
		PullRequestBuildPolicy: &WebhookPolicyOutput{RequiresCommentApproval: "ALL_PULL_REQUESTS",
			ApproverRoles: []string{"GITHUB_WRITE", "GITHUB_READ"}}}
	for _, tc := range []struct {
		name     string
		desired  *WebhookPolicy
		expected *types.PullRequestBuildPolicy
	}{
		{"omitted", nil, &types.PullRequestBuildPolicy{RequiresCommentApproval: "ALL_PULL_REQUESTS",
			ApproverRoles: []types.PullRequestBuildApproverRole{"GITHUB_READ", "GITHUB_WRITE"}}},
		{"inherited-roles", &WebhookPolicy{RequiresCommentApproval: "FORK_PULL_REQUESTS"},
			&types.PullRequestBuildPolicy{RequiresCommentApproval: "FORK_PULL_REQUESTS",
				ApproverRoles: []types.PullRequestBuildApproverRole{"GITHUB_READ", "GITHUB_WRITE"}}},
		{"disabled", &WebhookPolicy{RequiresCommentApproval: "DISABLED",
			ApproverRoles: &[]string{"GITHUB_READ"}},
			&types.PullRequestBuildPolicy{RequiresCommentApproval: "DISABLED"}},
		{"explicit-empty", &WebhookPolicy{RequiresCommentApproval: "ALL_PULL_REQUESTS",
			ApproverRoles: &[]string{}},
			&types.PullRequestBuildPolicy{RequiresCommentApproval: "ALL_PULL_REQUESTS"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := WebhookResource{ProjectName: "desired", PullRequestBuildPolicy: tc.desired}
			c := &webhookFake{readOut: webhookResponse(&types.Webhook{})}
			_, err := r.updateWebhook(t.Context(), c, runtime.Prior[
				WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
			]{Inputs: WebhookResource{ProjectName: "desired", BuildType: aws.String("BUILD_BATCH")},
				Outputs: observed})
			require.NoError(t, err)
			assert.Equal(t, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
				BranchFilter: aws.String(""), PullRequestBuildPolicy: tc.expected}, c.updateIn)
		})
	}
	assert.Nil(t, (WebhookResource{}).prepareWebhook(nil).PullRequestBuildPolicy)
}

func TestWebhookReadClassification(t *testing.T) {
	boom := errors.New("lookup failure")
	rawAbsent := &types.ResourceNotFoundException{Message: aws.String("missing")}
	for _, tc := range []struct {
		name     string
		response *sdk.BatchGetProjectsOutput
		callErr  error
		missing  bool
	}{
		{name: "nil", missing: true},
		{name: "zero", response: &sdk.BatchGetProjectsOutput{}, missing: true},
		{name: "no-webhook", response: webhookResponse(nil), missing: true},
		{name: "two", response: &sdk.BatchGetProjectsOutput{Projects: []types.Project{{}, {}}},
			missing: true},
		{name: "raw-not-found", callErr: rawAbsent},
		{name: "error", callErr: boom},
		{name: "one", response: &sdk.BatchGetProjectsOutput{Projects: []types.Project{
			{Webhook: &types.Webhook{Secret: aws.String("ignore")}}},
			ProjectsNotFound: []string{"persisted"}}},
	} {
		for _, created := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/created=%t", tc.name, created), func(t *testing.T) {
				c := &webhookFake{readOut: tc.response, readErr: tc.callErr}
				out, err := readWebhook(t.Context(), c,
					&WebhookResourceOutput{ProjectName: "persisted"}, created)
				if tc.name == "one" {
					require.NoError(t, err)
					assert.Equal(t, &WebhookResourceOutput{ProjectName: "persisted",
						FilterGroups: [][]WebhookFilterOutput{}}, out)
				} else if tc.missing && !created {
					assert.ErrorIs(t, err, runtime.ErrNotFound)
				} else {
					require.Error(t, err)
					assert.NotErrorIs(t, err, runtime.ErrNotFound)
					if tc.callErr != nil {
						assert.ErrorIs(t, err, tc.callErr)
					}
					if tc.name == "two" {
						assert.ErrorContains(t, err, "too many results: wanted 1, got 2")
					}
				}
				assert.Equal(t, []string{"read"}, c.calls)
				assert.Equal(t, &sdk.BatchGetProjectsInput{Names: []string{"persisted"}}, c.readIn)
			})
		}
	}
}

func TestWebhookDeleteAndIdentity(t *testing.T) {
	for _, callErr := range []error{nil,
		fmt.Errorf("wrapped: %w", &types.ResourceNotFoundException{}), errors.New("missing")} {
		c := &webhookFake{deleteErr: callErr}
		err := deleteWebhook(t.Context(), c, &WebhookResourceOutput{ProjectName: "persisted"})
		if callErr != nil && callErr.Error() == "missing" {
			assert.ErrorIs(t, err, callErr)
			assert.ErrorContains(t, err, "deleting CodeBuild Webhook (persisted)")
		} else {
			require.NoError(t, err)
		}
		assert.Equal(t, []string{"delete"}, c.calls)
		assert.Equal(t, &sdk.DeleteWebhookInput{ProjectName: aws.String("persisted")}, c.deleteIn)
	}
	for _, saved := range []*WebhookResourceOutput{nil, {}} {
		c := &webhookFake{}
		_, err := readWebhook(t.Context(), c, saved, false)
		require.ErrorContains(t, err, "webhook has no persisted project name")
		require.ErrorContains(t, deleteWebhook(t.Context(), c, saved),
			"webhook has no persisted project name")
		assert.Empty(t, c.calls)
	}
}

func TestWebhookAcceptedCreateCleanup(t *testing.T) {
	original, cleanupErr := errors.New("lookup failed"), errors.New("delete failed")
	for _, malformed := range []string{"read", "nil-response", "nil-webhook"} {
		for _, cancelCaller := range []bool{false, true} {
			ctx, cancel := context.WithCancel(t.Context())
			if cancelCaller {
				cancel()
			}
			c := &webhookFake{createOut: &sdk.CreateWebhookOutput{Webhook: &types.Webhook{}},
				readErr: original, deleteErr: cleanupErr,
				cleanup: func(ctx context.Context) {
					require.NoError(t, ctx.Err())
					deadline, ok := ctx.Deadline()
					require.True(t, ok)
					assert.WithinDuration(t, time.Now().Add(2*time.Minute), deadline, time.Second)
				}}
			if malformed == "nil-response" {
				c.createOut = nil
			}
			if malformed == "nil-webhook" {
				c.createOut = &sdk.CreateWebhookOutput{}
			}
			r := WebhookResource{ProjectName: "accepted"}
			_, err := r.createWebhook(ctx, c)
			cancel()
			require.ErrorIs(t, err, cleanupErr)
			if malformed == "read" {
				assert.ErrorIs(t, err, original)
				assert.Equal(t, []string{"create", "read", "delete"}, c.calls)
			} else {
				assert.ErrorContains(t, err, "create webhook returned no webhook")
				assert.Equal(t, []string{"create", "delete"}, c.calls)
			}
			assert.Equal(t, &sdk.DeleteWebhookInput{ProjectName: aws.String("accepted")}, c.deleteIn)
		}
	}
	c := &webhookFake{createErr: original}
	_, err := (WebhookResource{ProjectName: "rejected"}).createWebhook(t.Context(), c)
	assert.ErrorIs(t, err, original)
	assert.ErrorContains(t, err, "creating CodeBuild Webhook (rejected)")
	assert.Equal(t, []string{"create"}, c.calls)
}

func TestWebhookManagedDriftAndFallback(t *testing.T) {
	desired := WebhookResource{ProjectName: "persisted", BranchFilter: aws.String("managed"),
		BuildType: aws.String("BUILD"), PullRequestBuildPolicy: &WebhookPolicy{
			RequiresCommentApproval: "ALL_PULL_REQUESTS", ApproverRoles: &[]string{"GITHUB_READ"}}}
	saved := webhookOutput(&types.Webhook{BranchFilter: aws.String("managed"), BuildType: "BUILD",
		PullRequestBuildPolicy: desired.prepareWebhook(nil).PullRequestBuildPolicy},
		&WebhookResourceOutput{ProjectName: "persisted", Secret: "saved"})
	for _, field := range []string{"branch", "build", "approval", "roles", "computed"} {
		for _, fallback := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fallback=%t", field, fallback), func(t *testing.T) {
				observed := *saved
				policy := *saved.PullRequestBuildPolicy
				observed.PullRequestBuildPolicy = &policy
				switch field {
				case "branch":
					observed.BranchFilter = "external"
				case "build":
					observed.BuildType = "BUILD_BATCH"
				case "approval":
					policy.RequiresCommentApproval = "FORK_PULL_REQUESTS"
				case "roles":
					policy.ApproverRoles = []string{"GITHUB_WRITE"}
				case "computed":
					observed.Url, observed.PayloadUrl = "external", "external"
				}
				prior := runtime.Prior[WebhookResource, *WebhookResourceOutput, *awscfg.Configuration]{
					Inputs: desired, Outputs: saved, Observed: &observed}
				if fallback {
					prior.Outputs, prior.Observed = &observed, nil
				}
				c := &webhookFake{readOut: webhookResponse(&types.Webhook{})}
				out, err := desired.updateWebhook(t.Context(), c, prior)
				require.NoError(t, err)
				assert.Equal(t, "saved", out.Secret)
				if field == "computed" {
					assert.Equal(t, []string{"read"}, c.calls)
					assert.Nil(t, c.updateIn)
				} else {
					assert.Equal(t, []string{"update", "read"}, c.calls)
					assert.Equal(t, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
						BranchFilter: aws.String("managed"), BuildType: "BUILD",
						PullRequestBuildPolicy: desired.prepareWebhook(nil).PullRequestBuildPolicy}, c.updateIn)
				}
			})
		}
	}
	groups := [][]WebhookFilter{{{Type: "EVENT", Pattern: "PUSH"}}}
	desired.BranchFilter, desired.FilterGroups = nil, &groups
	current := &WebhookResourceOutput{ProjectName: "persisted", BuildType: "BUILD",
		FilterGroups: [][]WebhookFilterOutput{
			{{Type: "EVENT", Pattern: "PULL_REQUEST_CREATED"}}},
		PullRequestBuildPolicy: saved.PullRequestBuildPolicy}
	assert.True(t, desired.webhookChanged(desired, current))
}

func TestWebhookScopeOnlyAndErrors(t *testing.T) {
	desired := WebhookResource{ProjectName: "persisted",
		ScopeConfiguration: &WebhookScope{Name: "new", Scope: "GITHUB_GLOBAL"}}
	remote := &types.Webhook{ScopeConfiguration: &types.ScopeConfiguration{
		Name: aws.String("old"), Domain: aws.String("remote"), Scope: "GITHUB_ORGANIZATION"}}
	c := &webhookFake{readOut: webhookResponse(remote)}
	out, err := desired.updateWebhook(t.Context(), c, runtime.Prior[
		WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
	]{Inputs: WebhookResource{ProjectName: "persisted"},
		Outputs: &WebhookResourceOutput{ProjectName: "persisted"}})
	require.NoError(t, err)
	assert.Equal(t, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
		BranchFilter: aws.String("")}, c.updateIn)
	assert.Equal(t, &WebhookScopeOutput{Name: "old", Domain: "remote", Scope: "GITHUB_ORGANIZATION"},
		out.ScopeConfiguration)
	c.calls, c.updateErr = nil, errors.New("update failed")
	_, err = desired.updateWebhook(t.Context(), c, runtime.Prior[
		WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
	]{Outputs: &WebhookResourceOutput{ProjectName: "persisted"}})
	assert.ErrorIs(t, err, c.updateErr)
	assert.ErrorContains(t, err, "updating CodeBuild Webhook (persisted)")
	assert.Equal(t, []string{"update"}, c.calls)
}

func TestWebhookPostUpdateReadClassification(t *testing.T) {
	rawAbsent := &types.ResourceNotFoundException{Message: aws.String("missing")}
	for _, tc := range []struct {
		name     string
		response *sdk.BatchGetProjectsOutput
		callErr  error
	}{
		{name: "nil"},
		{name: "zero", response: &sdk.BatchGetProjectsOutput{}},
		{name: "no-webhook", response: webhookResponse(nil)},
		{name: "two", response: &sdk.BatchGetProjectsOutput{Projects: []types.Project{{}, {}}}},
		{name: "raw-not-found", callErr: rawAbsent},
		{name: "error", callErr: errors.New("lookup failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := WebhookResource{ProjectName: "desired", BranchFilter: aws.String("updated")}
			c := &webhookFake{readOut: tc.response, readErr: tc.callErr}
			out, err := r.updateWebhook(t.Context(), c, runtime.Prior[
				WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
			]{Inputs: WebhookResource{ProjectName: "desired"},
				Outputs: &WebhookResourceOutput{ProjectName: "persisted", Secret: "saved"}})
			assert.Nil(t, out)
			if tc.callErr != nil {
				assert.ErrorIs(t, err, tc.callErr)
				assert.NotErrorIs(t, err, runtime.ErrNotFound)
				assert.ErrorContains(t, err, "reading CodeBuild Webhook (persisted)")
			} else {
				assert.ErrorIs(t, err, runtime.ErrNotFound)
			}
			assert.Equal(t, []string{"update", "read"}, c.calls)
			assert.Equal(t, &sdk.UpdateWebhookInput{ProjectName: aws.String("persisted"),
				BranchFilter: aws.String("updated")}, c.updateIn)
			assert.Equal(t, &sdk.BatchGetProjectsInput{Names: []string{"persisted"}}, c.readIn)
		})
	}
}

func TestWebhookPostCreateReadErrors(t *testing.T) {
	rawAbsent := &types.ResourceNotFoundException{Message: aws.String("missing")}
	for _, tc := range []struct {
		name     string
		response *sdk.BatchGetProjectsOutput
		callErr  error
	}{
		{name: "two", response: &sdk.BatchGetProjectsOutput{Projects: []types.Project{{}, {}}}},
		{name: "raw-not-found", callErr: rawAbsent},
		{name: "error", callErr: errors.New("lookup failed")},
	} {
		for _, cleanupErr := range []error{nil, errors.New("delete failed")} {
			t.Run(fmt.Sprintf("%s/cleanup-error=%t", tc.name, cleanupErr != nil), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				c := &webhookFake{
					createOut: &sdk.CreateWebhookOutput{Webhook: &types.Webhook{}},
					readOut:   tc.response, readErr: tc.callErr, deleteErr: cleanupErr,
					cleanup: func(ctx context.Context) {
						require.NoError(t, ctx.Err())
						deadline, ok := ctx.Deadline()
						require.True(t, ok)
						assert.WithinDuration(t, time.Now().Add(2*time.Minute), deadline, time.Second)
					},
				}
				out, err := (WebhookResource{ProjectName: "accepted"}).createWebhook(ctx, c)
				assert.Nil(t, out)
				require.Error(t, err)
				assert.NotErrorIs(t, err, runtime.ErrNotFound)
				assert.ErrorContains(t, err, "reading CodeBuild Webhook (accepted):")
				if tc.callErr != nil {
					assert.ErrorIs(t, err, tc.callErr)
				} else {
					assert.ErrorContains(t, err,
						"reading CodeBuild Webhook (accepted): too many results: wanted 1, got 2")
				}
				if cleanupErr != nil {
					assert.ErrorIs(t, err, cleanupErr)
					assert.ErrorContains(t, err, "compensating delete webhook:")
				}
				assert.Equal(t, []string{"create", "read", "delete"}, c.calls)
				assert.Equal(t, &sdk.BatchGetProjectsInput{Names: []string{"accepted"}}, c.readIn)
				assert.Equal(t, &sdk.DeleteWebhookInput{ProjectName: aws.String("accepted")}, c.deleteIn)
			})
		}
	}
}
