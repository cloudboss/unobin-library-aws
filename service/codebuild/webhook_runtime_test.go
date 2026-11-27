package codebuild

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type webhookSeed struct{ NextValue map[string]any }
type webhookSeedOutput struct{ Value map[string]any }

func (s *webhookSeed) Run(context.Context, any) (*webhookSeedOutput, error) {
	return &webhookSeedOutput{Value: s.NextValue}, nil
}

type webhookCloud struct {
	mu               sync.Mutex
	endpoint         string
	webhook          map[string]any
	calls            []string
	requests         []map[string]any
	failure          string
	malformed        bool
	cleanupFails     bool
	multipleProjects bool
}

func newWebhookCloud(t *testing.T) *webhookCloud {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_PROFILE", "")
	c := &webhookCloud{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		action := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "CodeBuild_20161006.")
		var in map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		c.calls, c.requests = append(c.calls, action), append(c.requests, in)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if action == c.failure || action == "DeleteWebhook" && c.cleanupFails {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"__type":"InvalidInputException","message":"injected failure"}`)
			return
		}
		response := map[string]any{}
		switch action {
		case "CreateWebhook":
			c.webhook = maps.Clone(in)
			c.webhook["secret"] = "retained-secret"
			c.webhook["url"], c.webhook["payloadUrl"] = "url", "payload"
			if c.webhook["buildType"] == nil {
				c.webhook["buildType"] = "BUILD"
			}
			if !c.malformed {
				response["webhook"] = c.webhook
			}
		case "UpdateWebhook":
			for k, v := range in {
				if k == "pullRequestBuildPolicy" {
					policy := maps.Clone(v.(map[string]any))
					if observed, ok := c.webhook[k].(map[string]any); ok && policy["approverRoles"] == nil {
						if roles := observed["approverRoles"]; roles != nil {
							policy["approverRoles"] = roles
						}
					}
					// The response retains computed roles when the request omits them.
					v = maps.Clone(policy)
				}
				if k != "projectName" {
					c.webhook[k] = v
				}
			}
			if in["filterGroups"] != nil {
				delete(c.webhook, "branchFilter")
			} else {
				delete(c.webhook, "filterGroups")
			}
			response["webhook"] = map[string]any{"secret": "ignore"}
		case "BatchGetProjects":
			projects := []any{map[string]any{"webhook": c.webhook}}
			if c.multipleProjects {
				projects = append(projects, map[string]any{"webhook": c.webhook})
			}
			response["projects"] = projects
		case "DeleteWebhook":
			c.webhook = nil
		default:
			t.Errorf("unexpected action %s", action)
		}
		require.NoError(t, json.NewEncoder(w).Encode(response))
	}))
	t.Cleanup(server.Close)
	c.endpoint = server.URL
	return c
}
func (c *webhookCloud) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls := c.calls
	c.calls, c.requests = nil, nil
	return calls
}
func webhookLibraries(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.Schema = projectSchema(t)
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"resource.webhook": lib.Schema.Resources["webhook"].Constraints,
	}
	return map[string]*runtime.Library{"codebuild": lib,
		"test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[webhookSeed, *webhookSeedOutput, any](),
		}}}
}
func webhookExecutor(t *testing.T, fixture string, c *webhookCloud,
	libs map[string]*runtime.Library) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata/ub/webhook", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	doc, err := syntax.ParseSource(path, source)
	require.NoError(t, err)
	store, err := local.NewStore(t.TempDir(), "webhook", "test", encrypters.Noop{})
	require.NoError(t, err)
	body := &doc.Factory.Body
	return &runtime.Executor{
		DAG: runtime.BuildSyntaxDAG(*body, libs), Libraries: libs, SyntaxSource: body, Store: store,
		Inputs: map[string]any{"endpoint": c.endpoint, "value": map[string]any{
			"project-name": "project", "branch-filter": nil, "build-type": nil, "filter-groups": nil,
			"manual-creation": nil, "pull-request-build-policy": nil, "scope-configuration": nil,
		}},
	}
}
func webhookStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "resource.webhook" {
			return step
		}
	}
	t.Fatal("missing webhook plan step")
	return runtime.PlanStep{}
}
func webhookApply(t *testing.T, e *runtime.Executor, decision runtime.Decision) *runtime.PlanFile {
	t.Helper()
	saved := projectPlan(t, e)
	require.Equal(t, decision, webhookStep(t, saved).Decision)
	_, err := e.ApplyPlan(t.Context(), saved)
	require.NoError(t, err)
	return saved
}
func requireWebhookConstraint(t *testing.T, err error, message string) {
	t.Helper()
	require.ErrorContains(t, err, "resource.webhook: schema: constraints[")
	require.ErrorContains(t, err, message)
}
func TestWebhookNativeRegistration(t *testing.T) {
	c := newWebhookCloud(t)
	e := webhookExecutor(t, "evaluated", c, webhookLibraries(t))
	value := e.Inputs["value"].(map[string]any)
	value["project-name"] = nil
	_, err := e.Plan(t.Context())
	requireWebhookConstraint(t, err, "project-name is required")
	assert.Empty(t, c.take())
}

func TestWebhookNativePaths(t *testing.T) {
	libs := webhookLibraries(t)
	for _, tc := range []struct {
		name, field string
		invalid     any
		message     string
	}{
		{"project-null", "project-name", nil, "project-name is required"},
		{"build", "build-type", "build", "build-type must be a supported"},
		{"filter-type-null", "filter-groups", []any{[]any{map[string]any{
			"type": nil, "pattern": "x"}}}, "filter type is required"},
		{"filter-pattern-null", "filter-groups", []any{[]any{map[string]any{
			"type": "EVENT", "pattern": nil}}}, "filter pattern is required"},
		{"filter-enum", "filter-groups", []any{[]any{map[string]any{
			"type": "event", "pattern": "x"}}}, "filter type must be a supported"},
		{"policy-null", "pull-request-build-policy", map[string]any{
			"requires-comment-approval": nil}, "requires-comment-approval is required"},
		{"policy-enum", "pull-request-build-policy", map[string]any{
			"requires-comment-approval": "disabled"}, "requires-comment-approval must be a supported"},
		{"role-enum", "pull-request-build-policy", map[string]any{
			"requires-comment-approval": "DISABLED", "approver-roles": []any{"github_read"}},
			"approver role must be a supported"},
		{"scope-name-null", "scope-configuration", map[string]any{
			"name": nil, "scope": "GITHUB_GLOBAL"}, "scope name is required"},
		{"scope-null", "scope-configuration", map[string]any{
			"name": "", "scope": nil}, "scope is required"},
		{"scope-enum", "scope-configuration", map[string]any{
			"name": "", "scope": "github_global"}, "scope must be a supported"},
		{"empty-conflict", "filter-groups", []any{},
			"expected at most one to be set, got 2 (branch-filter, filter-groups)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newWebhookCloud(t)
			e := webhookExecutor(t, "evaluated", c, libs)
			value := e.Inputs["value"].(map[string]any)
			webhookApply(t, e, runtime.DecisionCreate)
			assert.Equal(t, []string{"CreateWebhook", "BatchGetProjects"}, c.take())
			saved := projectPlan(t, e)
			require.Equal(t, runtime.DecisionNoOp, webhookStep(t, saved).Decision)
			assert.Equal(t, []string{"secret"}, webhookStep(t, saved).SensitiveOutputs)
			c.take()
			value[tc.field] = tc.invalid
			if tc.name == "empty-conflict" {
				value["branch-filter"] = ""
			}
			_, err := e.ApplyPlan(t.Context(), saved)
			requireWebhookConstraint(t, err, tc.message)
			assert.Empty(t, c.take())
			_, err = e.Plan(t.Context())
			requireWebhookConstraint(t, err, tc.message)
			assert.Equal(t, []string{"BatchGetProjects"}, c.take())
			snapshot, err := e.Store.Current()
			require.NoError(t, err)
			historical := snapshot.Find("resource.webhook")
			historical.Inputs[tc.field] = tc.invalid
			if tc.name == "empty-conflict" {
				historical.Inputs["branch-filter"] = ""
			}
			revision, err := e.Store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, e.Store.SetCurrent(revision))
			_, err = e.Plan(t.Context())
			requireWebhookConstraint(t, err, tc.message)
			assert.Equal(t, []string{"BatchGetProjects"}, c.take())
			deferred := webhookExecutor(t, "deferred", c, libs)
			deferred.Store, deferred.Inputs["value"] = e.Store, maps.Clone(value)
			deferred.Inputs["value"].(map[string]any)["project-name"] = "replacement"
			if tc.field == "project-name" {
				deferred.Inputs["value"].(map[string]any)["project-name"] = nil
			}
			plan := projectPlan(t, deferred)
			require.Contains(t, webhookStep(t, plan).UnresolvedInputs, tc.field)
			c.take()
			_, err = deferred.ApplyPlan(t.Context(), plan)
			requireWebhookConstraint(t, err, tc.message)
			assert.Empty(t, c.take())
		})
	}
}

func TestWebhookNativeValidLifecycle(t *testing.T) {
	c := newWebhookCloud(t)
	libs := webhookLibraries(t)
	e := webhookExecutor(t, "evaluated", c, libs)
	value := e.Inputs["value"].(map[string]any)
	webhookApply(t, e, runtime.DecisionCreate)
	c.take()
	value["manual-creation"] = false
	webhookApply(t, e, runtime.DecisionNoOp)
	assert.Equal(t, []string{"BatchGetProjects"}, c.take())
	value["scope-configuration"] = map[string]any{"name": "", "scope": "GITHUB_GLOBAL"}
	webhookApply(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []string{"BatchGetProjects", "UpdateWebhook", "BatchGetProjects"}, c.take())
	value["manual-creation"] = true
	webhookApply(t, e, runtime.DecisionReplace)
	assert.Equal(t, []string{"BatchGetProjects", "BatchGetProjects", "DeleteWebhook", "CreateWebhook",
		"BatchGetProjects"}, c.take())
	value["project-name"] = "other"
	webhookApply(t, e, runtime.DecisionReplace)
	assert.Equal(t, []string{"BatchGetProjects", "BatchGetProjects", "DeleteWebhook", "CreateWebhook",
		"BatchGetProjects"}, c.take())
	deferred := webhookExecutor(t, "deferred", c, libs)
	deferred.Store, deferred.Inputs["value"] = e.Store, value
	plan := projectPlan(t, deferred)
	c.take()
	_, err := deferred.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	assert.Empty(t, c.take())
	snapshot, err := e.Store.Current()
	require.NoError(t, err)
	entry := snapshot.Find("resource.webhook")
	entry.Inputs["project-name"], entry.Inputs["build-type"] = nil, "historical-invalid"
	revision, err := e.Store.Write(snapshot)
	require.NoError(t, err)
	require.NoError(t, e.Store.SetCurrent(revision))
	e.Destroy = true
	webhookApply(t, e, runtime.DecisionDestroy)
	assert.Equal(t, []string{"BatchGetProjects", "BatchGetProjects", "DeleteWebhook"}, c.take())
}

func TestWebhookNativeCollectionSemanticsAndDrift(t *testing.T) {
	c := newWebhookCloud(t)
	e := webhookExecutor(t, "evaluated", c, webhookLibraries(t))
	value := e.Inputs["value"].(map[string]any)
	first := []any{map[string]any{"type": "HEAD_REF", "pattern": "main"},
		map[string]any{"type": "EVENT", "pattern": "PUSH"}}
	second := []any{map[string]any{"type": "HEAD_REF", "pattern": "release"}}
	value["filter-groups"] = []any{first, second, first}
	value["pull-request-build-policy"] = map[string]any{
		"requires-comment-approval": "ALL_PULL_REQUESTS",
		"approver-roles":            []any{"GITHUB_WRITE", "GITHUB_READ", "GITHUB_READ"},
	}
	webhookApply(t, e, runtime.DecisionCreate)
	assert.Equal(t, []any{firstGroupRequest(first), firstGroupRequest(second)},
		c.webhook["filterGroups"])
	assert.Equal(t, map[string]any{"requiresCommentApproval": "ALL_PULL_REQUESTS",
		"approverRoles": []any{"GITHUB_READ", "GITHUB_WRITE"}}, c.webhook["pullRequestBuildPolicy"])
	c.take()
	value["filter-groups"] = []any{second, first}
	value["pull-request-build-policy"].(map[string]any)["approver-roles"] =
		[]any{"GITHUB_READ", "GITHUB_WRITE"}
	webhookApply(t, e, runtime.DecisionNoOp)
	assert.Equal(t, []string{"BatchGetProjects"}, c.take())
	value["filter-groups"] = []any{[]any{first[1], first[0]}, second}
	webhookApply(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []string{"BatchGetProjects", "UpdateWebhook", "BatchGetProjects"}, c.take())
	c.webhook["filterGroups"] = []any{firstGroupRequest(second)}
	webhookApply(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []string{"BatchGetProjects", "UpdateWebhook", "BatchGetProjects"}, c.take())
	assert.Equal(t, []any{firstGroupRequest([]any{first[1], first[0]}), firstGroupRequest(second)},
		c.webhook["filterGroups"])
	c.webhook["url"] = "external"
	webhookApply(t, e, runtime.DecisionUpdate)
	assert.Equal(t, []string{"BatchGetProjects", "BatchGetProjects"}, c.take())
	webhookApply(t, e, runtime.DecisionNoOp)
	assert.Equal(t, []string{"BatchGetProjects"}, c.take())
}

func firstGroupRequest(group []any) []any {
	result := []any{}
	for _, item := range group {
		filter := item.(map[string]any)
		result = append(result, map[string]any{"type": filter["type"], "pattern": filter["pattern"],
			"excludeMatchedPattern": false})
	}
	return result
}

func TestWebhookNativeFailedCreateCleanup(t *testing.T) {
	libs := webhookLibraries(t)
	for _, mode := range []string{"read", "malformed", "cleanup-failure",
		"multiple-projects", "multiple-projects-cleanup-failure"} {
		t.Run(mode, func(t *testing.T) {
			c := newWebhookCloud(t)
			c.failure = "BatchGetProjects"
			if mode == "malformed" {
				c.failure, c.malformed = "", true
			}
			if strings.HasPrefix(mode, "multiple-projects") {
				c.failure, c.multipleProjects = "", true
			}
			c.cleanupFails = strings.HasSuffix(mode, "cleanup-failure")
			e := webhookExecutor(t, "evaluated", c, libs)
			saved := projectPlan(t, e)
			_, err := e.ApplyPlan(t.Context(), saved)
			require.Error(t, err)
			if mode == "malformed" {
				assert.ErrorContains(t, err, "create webhook returned no webhook")
				assert.Equal(t, []string{"CreateWebhook", "DeleteWebhook"}, c.take())
			} else {
				assert.ErrorContains(t, err, "reading CodeBuild Webhook (project)")
				assert.Equal(t, []string{"CreateWebhook", "BatchGetProjects", "DeleteWebhook"}, c.take())
			}
			if c.multipleProjects {
				assert.ErrorContains(t, err,
					"reading CodeBuild Webhook (project): too many results: wanted 1, got 2")
				assert.NotErrorIs(t, err, runtime.ErrNotFound)
			}
			if c.cleanupFails {
				assert.ErrorContains(t, err, "compensating delete webhook")
			} else {
				assert.Nil(t, c.webhook)
			}
			snapshot, err := e.Store.Current()
			assert.ErrorIs(t, err, state.ErrNoCurrent)
			assert.Nil(t, snapshot)
		})
	}
}

func TestWebhookEmptyPatternUsesSDKValidation(t *testing.T) {
	c := newWebhookCloud(t)
	e := webhookExecutor(t, "evaluated", c, webhookLibraries(t))
	e.Inputs["value"].(map[string]any)["filter-groups"] = []any{[]any{
		map[string]any{"type": "HEAD_REF", "pattern": ""}}}
	saved := projectPlan(t, e)
	_, err := e.ApplyPlan(t.Context(), saved)
	require.ErrorContains(t, err, "missing required field")
	require.ErrorContains(t, err, "Pattern")
	assert.Empty(t, c.take())
}

func TestWebhookExplicitRoleSets(t *testing.T) {
	libs := webhookLibraries(t)
	for _, approval := range []string{"ALL_PULL_REQUESTS", "DISABLED"} {
		t.Run(approval, func(t *testing.T) {
			c := newWebhookCloud(t)
			e := webhookExecutor(t, "evaluated", c, libs)
			value := e.Inputs["value"].(map[string]any)
			policy := map[string]any{"requires-comment-approval": approval, "approver-roles": nil}
			value["pull-request-build-policy"] = policy
			webhookApply(t, e, runtime.DecisionCreate)
			c.take()
			c.webhook["pullRequestBuildPolicy"].(map[string]any)["approverRoles"] =
				[]any{"GITHUB_READ"}
			webhookApply(t, e, runtime.DecisionUpdate)
			assert.Equal(t, []string{"BatchGetProjects", "BatchGetProjects"}, c.take())
			policy["approver-roles"] = []any{}
			webhookApply(t, e, runtime.DecisionUpdate)
			assert.Equal(t, []string{"BatchGetProjects", "UpdateWebhook", "BatchGetProjects"}, c.calls)
			assert.Equal(t, map[string]any{"projectName": "project", "branchFilter": "",
				"pullRequestBuildPolicy": map[string]any{"requiresCommentApproval": approval}}, c.requests[1])
			assert.Equal(t, map[string]any{"requiresCommentApproval": approval,
				"approverRoles": []any{"GITHUB_READ"}}, c.webhook["pullRequestBuildPolicy"])
			c.take()
			c.webhook["pullRequestBuildPolicy"].(map[string]any)["approverRoles"] =
				[]any{"GITHUB_TRIAGE"}
			webhookApply(t, e, runtime.DecisionUpdate)
			assert.Equal(t, []string{"BatchGetProjects", "UpdateWebhook", "BatchGetProjects"}, c.take())
			policy["approver-roles"] = nil
			value["build-type"] = "BUILD_BATCH"
			webhookApply(t, e, runtime.DecisionUpdate)
			expectedPolicy := map[string]any{"requiresCommentApproval": approval}
			if approval != "DISABLED" {
				expectedPolicy["approverRoles"] = []any{"GITHUB_TRIAGE"}
			}
			assert.Equal(t, expectedPolicy, c.requests[1]["pullRequestBuildPolicy"])
			c.take()
			policy["approver-roles"] = []any{"GITHUB_WRITE", "GITHUB_ADMIN"}
			webhookApply(t, e, runtime.DecisionUpdate)
			if approval == "DISABLED" {
				assert.Equal(t, map[string]any{"requiresCommentApproval": approval},
					c.requests[1]["pullRequestBuildPolicy"])
			}
			c.take()
			policy["approver-roles"] = []any{"GITHUB_ADMIN", "GITHUB_WRITE", "GITHUB_WRITE"}
			webhookApply(t, e, runtime.DecisionNoOp)
			assert.Equal(t, []string{"BatchGetProjects"}, c.take())
		})
	}
}

func TestWebhookNativeMultipleProjects(t *testing.T) {
	libs := webhookLibraries(t)
	for _, phase := range []string{"refresh", "post-update"} {
		t.Run(phase, func(t *testing.T) {
			c := newWebhookCloud(t)
			e := webhookExecutor(t, "evaluated", c, libs)
			webhookApply(t, e, runtime.DecisionCreate)
			c.take()
			if phase == "refresh" {
				c.multipleProjects = true
				plan := projectPlan(t, e)
				step := webhookStep(t, plan)
				assert.Equal(t, runtime.DecisionCreate, step.Decision)
				assert.Empty(t, step.ObservedOutputs)
				assert.Equal(t, []string{"BatchGetProjects"}, c.take())
				return
			}
			e.Inputs["value"].(map[string]any)["branch-filter"] = "updated"
			plan := projectPlan(t, e)
			require.Equal(t, runtime.DecisionUpdate, webhookStep(t, plan).Decision)
			assert.Equal(t, []string{"BatchGetProjects"}, c.take())
			c.multipleProjects = true
			_, err := e.ApplyPlan(t.Context(), plan)
			assert.ErrorIs(t, err, runtime.ErrNotFound)
			assert.Equal(t, []string{"UpdateWebhook", "BatchGetProjects"}, c.calls)
			assert.Equal(t, []map[string]any{
				{"projectName": "project", "branchFilter": "updated"},
				{"names": []any{"project"}},
			}, c.requests)
		})
	}
}
