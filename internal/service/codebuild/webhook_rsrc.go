package codebuild

import (
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// WebhookResource manages a project's CodeBuild webhook without contacting its repository host.
// Manual creation returns metadata for a separately managed repository webhook.
// Scope configuration is sent only at creation. Secret is retained from the creation response.
// Omitted policy and roles retain remote settings on update. Outer filter groups form a set;
// each inner filter list preserves its order and duplicates.
type WebhookResource struct {
	ProjectName            string             `ub:"project-name"`
	BranchFilter           *string            `ub:"branch-filter"`
	BuildType              *string            `ub:"build-type"`
	FilterGroups           *[][]WebhookFilter `ub:"filter-groups"`
	ManualCreation         *bool              `ub:"manual-creation"`
	PullRequestBuildPolicy *WebhookPolicy     `ub:"pull-request-build-policy"`
	ScopeConfiguration     *WebhookScope      `ub:"scope-configuration"`
}

type WebhookFilter struct {
	Type                  string `ub:"type"`
	Pattern               string `ub:"pattern"`
	ExcludeMatchedPattern *bool  `ub:"exclude-matched-pattern"`
}

type WebhookPolicy struct {
	RequiresCommentApproval string    `ub:"requires-comment-approval"`
	ApproverRoles           *[]string `ub:"approver-roles"`
}

type WebhookScope struct {
	Name   string  `ub:"name"`
	Domain *string `ub:"domain"`
	Scope  string  `ub:"scope"`
}

type WebhookResourceOutput struct {
	ProjectName            string                  `ub:"project-name"`
	ManualCreation         bool                    `ub:"manual-creation"`
	BranchFilter           string                  `ub:"branch-filter"`
	BuildType              string                  `ub:"build-type"`
	FilterGroups           [][]WebhookFilterOutput `ub:"filter-groups"`
	PayloadUrl             string                  `ub:"payload-url"`
	PullRequestBuildPolicy *WebhookPolicyOutput    `ub:"pull-request-build-policy"`
	ScopeConfiguration     *WebhookScopeOutput     `ub:"scope-configuration"`
	Secret                 string                  `ub:"secret,sensitive"`
	Url                    string                  `ub:"url"`
}

type WebhookFilterOutput struct {
	Type                  string `ub:"type"`
	Pattern               string `ub:"pattern"`
	ExcludeMatchedPattern bool   `ub:"exclude-matched-pattern"`
}

type WebhookPolicyOutput struct {
	RequiresCommentApproval string   `ub:"requires-comment-approval"`
	ApproverRoles           []string `ub:"approver-roles"`
}

type WebhookScopeOutput struct {
	Name   string `ub:"name"`
	Domain string `ub:"domain"`
	Scope  string `ub:"scope"`
}

func (r *WebhookResource) ResourceDefinition() runtime.ResourceDefinition[
	WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
] {
	return runtime.ResourceDefinition[
		WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
	]{
		SchemaVersion: 1,
		Equality: []runtime.InputEqualityRule[WebhookResource]{
			runtime.EqualBy(runtime.InputField(func(r *WebhookResource) **bool {
				return &r.ManualCreation
			}), func(a, b *bool) bool { return value(a) == value(b) }),
			runtime.EqualBy(runtime.InputField(func(r *WebhookResource) **[][]WebhookFilter {
				return &r.FilterGroups
			}), func(a, b *[][]WebhookFilter) bool {
				return equal(webhookGroups(a), webhookGroups(b))
			}),
			runtime.EqualBy(runtime.InputField(func(r *WebhookResource) **WebhookPolicy {
				return &r.PullRequestBuildPolicy
			}), func(a, b *WebhookPolicy) bool {
				return webhookPolicyEqual(a, b)
			}),
		},
		Replace: runtime.Replacement[
			WebhookResource, *WebhookResourceOutput, *awscfg.Configuration,
		]{Fields: []runtime.AnyInputField[WebhookResource]{
			runtime.InputField(func(r *WebhookResource) *string { return &r.ProjectName }),
		}, Rules: []runtime.ReplacementRule[WebhookResource]{
			runtime.ReplaceWhen(runtime.InputField(func(r *WebhookResource) **bool {
				return &r.ManualCreation
			}), func(a, b *bool) bool { return value(a) != value(b) }),
		}},
		StableID: func(_ WebhookResource, out *WebhookResourceOutput) (string, error) {
			return webhookIdentity(out)
		},
	}
}

func (r WebhookResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.ProjectName))).Message("project-name is required"),
		constraint.AtMostOneOf(r.BranchFilter, r.FilterGroups).
			Message("branch-filter conflicts with filter-groups"),
		constraint.When(constraint.Present(r.BuildType)).
			Require(constraint.OneOf(r.BuildType, "BUILD", "BUILD_BATCH", "RUNNER_BUILDKITE_BUILD")).
			Message("build-type must be a supported webhook build type"),
		constraint.ForEach(r.FilterGroups, func(group []WebhookFilter) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.ForEach(group, func(filter WebhookFilter) []constraint.Constraint {
					return []constraint.Constraint{
						constraint.Must(constraint.Expr("input.value != null",
							constraint.Bind("value", filter.Type))).Message("filter type is required"),
						constraint.Must(constraint.Expr("input.value != null",
							constraint.Bind("value", filter.Pattern))).Message("filter pattern is required"),
						constraint.Must(constraint.OneOf(filter.Type,
							"EVENT", "BASE_REF", "HEAD_REF", "ACTOR_ACCOUNT_ID", "FILE_PATH",
							"COMMIT_MESSAGE", "WORKFLOW_NAME", "TAG_NAME", "RELEASE_NAME",
							"REPOSITORY_NAME", "ORGANIZATION_NAME")).
							Message("filter type must be a supported webhook filter type"),
					}
				}),
			}
		}),
		constraint.When(constraint.Present(r.PullRequestBuildPolicy)).
			Require(constraint.Expr("input.value != null",
				constraint.Bind("value", r.PullRequestBuildPolicy.RequiresCommentApproval))).
			Message("requires-comment-approval is required"),
		constraint.When(constraint.Present(r.PullRequestBuildPolicy)).
			Require(constraint.OneOf(r.PullRequestBuildPolicy.RequiresCommentApproval,
				"DISABLED", "ALL_PULL_REQUESTS", "FORK_PULL_REQUESTS")).
			Message("requires-comment-approval must be a supported approval mode"),
		constraint.ForEach(r.PullRequestBuildPolicy.ApproverRoles,
			func(role string) []constraint.Constraint {
				return []constraint.Constraint{
					constraint.Must(constraint.OneOf(role,
						"GITHUB_READ", "GITHUB_TRIAGE", "GITHUB_WRITE", "GITHUB_MAINTAIN", "GITHUB_ADMIN",
						"GITLAB_GUEST", "GITLAB_PLANNER", "GITLAB_REPORTER", "GITLAB_DEVELOPER",
						"GITLAB_MAINTAINER", "GITLAB_OWNER", "BITBUCKET_READ", "BITBUCKET_WRITE",
						"BITBUCKET_ADMIN")).Message("approver role must be a supported role"),
				}
			}),
		constraint.When(constraint.Present(r.ScopeConfiguration)).
			Require(constraint.Expr("input.value != null",
				constraint.Bind("value", r.ScopeConfiguration.Name))).Message("scope name is required"),
		constraint.When(constraint.Present(r.ScopeConfiguration)).
			Require(constraint.Expr("input.value != null",
				constraint.Bind("value", r.ScopeConfiguration.Scope))).Message("scope is required"),
		constraint.When(constraint.Present(r.ScopeConfiguration)).
			Require(constraint.OneOf(r.ScopeConfiguration.Scope,
				"GITHUB_ORGANIZATION", "GITHUB_GLOBAL", "GITLAB_GROUP")).
			Message("scope must be a supported webhook scope"),
	}
}
