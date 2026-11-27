package codebuild

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/codebuild/types"
)

func webhookGroups(groups *[][]WebhookFilter) [][]types.WebhookFilter {
	var result [][]types.WebhookFilter
	for _, group := range value(groups) {
		if len(group) == 0 {
			continue
		}
		filters := make([]types.WebhookFilter, 0, len(group))
		for _, filter := range group {
			filters = append(filters, types.WebhookFilter{
				Type: types.WebhookFilterType(filter.Type), Pattern: optional(&filter.Pattern),
				ExcludeMatchedPattern: aws.Bool(value(filter.ExcludeMatchedPattern)),
			})
		}
		result = append(result, filters)
	}
	return setOrder(result)
}

// Omitted policy values inherit the latest observation during updates.
func (r WebhookResource) prepareWebhook(current *WebhookResourceOutput) *sdk.CreateWebhookInput {
	in := &sdk.CreateWebhookInput{
		ProjectName: aws.String(r.ProjectName), BranchFilter: optional(r.BranchFilter),
		BuildType:    types.WebhookBuildType(value(r.BuildType)),
		FilterGroups: webhookGroups(r.FilterGroups),
	}
	if value(r.ManualCreation) {
		in.ManualCreation = aws.Bool(true)
	}
	policy := r.PullRequestBuildPolicy
	if current != nil && current.PullRequestBuildPolicy != nil {
		observed := current.PullRequestBuildPolicy
		if policy == nil {
			policy = &WebhookPolicy{RequiresCommentApproval: observed.RequiresCommentApproval}
		} else {
			clone := *policy
			policy = &clone
		}
		if policy.ApproverRoles == nil {
			policy.ApproverRoles = &observed.ApproverRoles
		}
	}
	if policy != nil {
		in.PullRequestBuildPolicy = &types.PullRequestBuildPolicy{
			RequiresCommentApproval: types.PullRequestBuildCommentApproval(policy.RequiresCommentApproval),
		}
		if policy.RequiresCommentApproval != "DISABLED" {
			for _, role := range setOrder(value(policy.ApproverRoles)) {
				in.PullRequestBuildPolicy.ApproverRoles = append(in.PullRequestBuildPolicy.ApproverRoles,
					types.PullRequestBuildApproverRole(role))
			}
		}
	}
	if r.ScopeConfiguration != nil {
		scope := r.ScopeConfiguration
		in.ScopeConfiguration = &types.ScopeConfiguration{
			Name: aws.String(scope.Name), Scope: types.WebhookScopeType(scope.Scope),
			Domain: optional(scope.Domain),
		}
	}
	return in
}

func webhookOutput(w *types.Webhook, saved *WebhookResourceOutput) *WebhookResourceOutput {
	out := &WebhookResourceOutput{
		ProjectName: saved.ProjectName, Secret: saved.Secret, ManualCreation: saved.ManualCreation,
		BranchFilter: aws.ToString(w.BranchFilter), BuildType: string(w.BuildType),
		PayloadUrl: aws.ToString(w.PayloadUrl), Url: aws.ToString(w.Url),
		FilterGroups: [][]WebhookFilterOutput{},
	}
	for _, group := range w.FilterGroups {
		filters := []WebhookFilterOutput{}
		for _, filter := range group {
			filters = append(filters, WebhookFilterOutput{
				Type: string(filter.Type), Pattern: aws.ToString(filter.Pattern),
				ExcludeMatchedPattern: aws.ToBool(filter.ExcludeMatchedPattern),
			})
		}
		out.FilterGroups = append(out.FilterGroups, filters)
	}
	out.FilterGroups = setOrder(out.FilterGroups)
	if w.PullRequestBuildPolicy != nil {
		out.PullRequestBuildPolicy = &WebhookPolicyOutput{
			RequiresCommentApproval: string(w.PullRequestBuildPolicy.RequiresCommentApproval),
			ApproverRoles:           []string{},
		}
		for _, role := range w.PullRequestBuildPolicy.ApproverRoles {
			if role != "" {
				out.PullRequestBuildPolicy.ApproverRoles = append(out.PullRequestBuildPolicy.ApproverRoles,
					string(role))
			}
		}
		out.PullRequestBuildPolicy.ApproverRoles = setOrder(out.PullRequestBuildPolicy.ApproverRoles)
	}
	if w.ScopeConfiguration != nil {
		scope := w.ScopeConfiguration
		out.ScopeConfiguration = &WebhookScopeOutput{
			Name: aws.ToString(scope.Name), Domain: aws.ToString(scope.Domain), Scope: string(scope.Scope),
		}
	}
	return out
}

func (r WebhookResource) webhookChanged(
	before WebhookResource, current *WebhookResourceOutput,
) bool {
	desired, previous := r.prepareWebhook(nil), before.prepareWebhook(nil)
	desired.ManualCreation, previous.ManualCreation = nil, nil
	if !equal(desired, previous) ||
		!webhookPolicyEqual(r.PullRequestBuildPolicy, before.PullRequestBuildPolicy) {
		return true
	}
	if current == nil {
		return true
	}
	in := r.prepareWebhook(current)
	if r.BranchFilter != nil || r.FilterGroups != nil ||
		before.BranchFilter != nil || before.FilterGroups != nil {
		filters := [][]WebhookFilter{}
		for _, group := range current.FilterGroups {
			items := []WebhookFilter{}
			for _, f := range group {
				items = append(items, WebhookFilter{Type: f.Type, Pattern: f.Pattern,
					ExcludeMatchedPattern: aws.Bool(f.ExcludeMatchedPattern)})
			}
			filters = append(filters, items)
		}
		if !equal(in.FilterGroups, webhookGroups(&filters)) ||
			len(in.FilterGroups) == 0 && value(r.BranchFilter) != current.BranchFilter {
			return true
		}
	}
	if r.BuildType != nil && *r.BuildType != current.BuildType {
		return true
	}
	if r.PullRequestBuildPolicy != nil {
		policy, remote := r.PullRequestBuildPolicy, current.PullRequestBuildPolicy
		if remote == nil || policy.RequiresCommentApproval != remote.RequiresCommentApproval {
			return true
		}
		if policy.ApproverRoles != nil &&
			!equal(setOrder(*policy.ApproverRoles), setOrder(remote.ApproverRoles)) {
			return true
		}
	}
	return false
}

// Role presence remains significant when request conversion omits the role list.
func webhookPolicyEqual(a, b *WebhookPolicy) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.RequiresCommentApproval == b.RequiresCommentApproval &&
		(a.ApproverRoles == nil) == (b.ApproverRoles == nil) &&
		equal(setOrder(value(a.ApproverRoles)), setOrder(value(b.ApproverRoles)))
}
