package eks_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/check"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/cfg"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/eks"
	awseks "github.com/cloudboss/unobin-library-aws/service/eks"
)

const authAddress = "data-source.auth"
const authRule = "data-source.auth: schema: constraints[0] (predicate): name is required"

type authSeed struct {
	Echo any `ub:"echo"`
}

type authConsumerConfiguration struct {
	Token string `ub:"token,allow-nonpersistent"`
	check func(string)
}

type authConsumer struct{}
type authConsumerOutput struct{ Ready bool }

func (*authConsumer) Create(
	_ context.Context, cfg *authConsumerConfiguration,
) (*authConsumerOutput, error) {
	cfg.check(cfg.Token)
	return &authConsumerOutput{Ready: true}, nil
}

func (*authConsumer) Read(
	_ context.Context, cfg *authConsumerConfiguration,
	prior runtime.Prior[authConsumer, *authConsumerOutput, *authConsumerConfiguration],
) (*authConsumerOutput, error) {
	cfg.check(cfg.Token)
	return prior.Outputs, nil
}

func (*authConsumer) Update(
	_ context.Context, cfg *authConsumerConfiguration,
	_ runtime.Prior[authConsumer, *authConsumerOutput, *authConsumerConfiguration],
) (*authConsumerOutput, error) {
	cfg.check(cfg.Token)
	return &authConsumerOutput{Ready: true}, nil
}

func (*authConsumer) Delete(
	_ context.Context, cfg *authConsumerConfiguration,
	_ runtime.Prior[authConsumer, *authConsumerOutput, *authConsumerConfiguration],
) error {
	cfg.check(cfg.Token)
	return nil
}

func (r *authSeed) Run(context.Context, *awscfg.Configuration) (map[string]any, error) {
	return map[string]any{"value": r.Echo}, nil
}

type authInvocation struct {
	runtime.DataSourceRegistration
	calls  int
	tokens []string
}

func (r *authInvocation) Read(ctx context.Context, receiver, cfg any) (any, error) {
	r.calls++
	out, err := r.DataSourceRegistration.Read(ctx, receiver, cfg)
	if err == nil {
		r.tokens = append(r.tokens, out.(*svc.ClusterAuthDataSourceOutput).Token)
	}
	return out, err
}

func clusterAuthEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "example-key")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "example-secret")
	t.Setenv("AWS_SESSION_TOKEN", "session-token")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("UNOBIN_EKS_AUTH_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
}

func clusterAuthExecutor(t *testing.T, fixture string) (
	*runtime.Executor, *local.Store, *authInvocation,
) {
	t.Helper()
	clusterAuthEnvironment(t)
	lib := runtime.LibraryWithPath(awseks.Library(),
		"github.com/cloudboss/unobin-library-aws//service/eks")
	lib.Schema = readLibrarySchema(t)
	// Exercise the extracted native rule independently of structural null checking.
	lib.Schema.DataSources["cluster-auth"].EvaluatedInputs = nil
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"data-source.cluster-auth": lib.Schema.DataSources["cluster-auth"].Constraints,
	}
	invocation := &authInvocation{DataSourceRegistration: lib.DataSources["cluster-auth"]}
	lib.DataSources["cluster-auth"] = invocation
	libs := map[string]*runtime.Library{
		"eks": lib,
		"test": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[authSeed, map[string]any, *awscfg.Configuration](),
		}},
	}
	libs["consumer"] = &runtime.Library{
		Compatibility: runtime.LibraryCompatibility{RequiredAPI: "1.2"},
		Configuration: &cfg.ConfigurationType[*authConsumerConfiguration]{
			New: func() *authConsumerConfiguration { return &authConsumerConfiguration{} },
		},
		Resources: map[string]runtime.ResourceRegistration{
			"item": runtime.MakeResource(runtime.ResourceDefinition[
				authConsumer, *authConsumerOutput, *authConsumerConfiguration,
			]{SchemaVersion: 1}),
		},
	}
	path := filepath.Join("testdata", "ub", "cluster-auth", fixture, "factory.ub")
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	checker := check.NewSyntax(body, libs, nil, "")
	require.NoError(t, checker.References(nil).Err())
	require.NoError(t, checker.LiteralConstraints().Err())
	enc, err := encrypters.NewEnvKey("UNOBIN_EKS_AUTH_KEY")
	require.NoError(t, err)
	store, err := local.NewStore(t.TempDir(), "cluster-auth", "test", enc)
	require.NoError(t, err)
	return &runtime.Executor{
		DAG: checker.DAG(), SyntaxSource: &body, Libraries: libs, Store: store,
		Factory: state.FactoryInfo{Name: "cluster-auth", Version: "v0", ContentRevision: "test"},
	}, store, invocation
}

func savedAuthPlan(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	encoded, err := runtime.EncodePlan(plan)
	require.NoError(t, err)
	saved, err := runtime.DecodePlan(encoded)
	require.NoError(t, err)
	return saved
}

func authStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == authAddress {
			return step
		}
	}
	t.Fatal("cluster-auth data source absent")
	return runtime.PlanStep{}
}

func authInputs() map[string]any {
	return map[string]any{
		"endpoint": "https://sts.invalid", "name": "", "region": nil,
	}
}

func assertAuthNotSaved(t *testing.T, store *local.Store, invocation *authInvocation) {
	t.Helper()
	snapshot, err := store.Current()
	require.NoError(t, err)
	assert.Nil(t, snapshot.Find(authAddress))
	encoded, err := state.EncodeSnapshot(snapshot)
	require.NoError(t, err)
	for _, token := range invocation.tokens {
		assert.NotContains(t, string(encoded), token)
	}
}

func TestClusterAuthTemporaryPlanApplyAndRefresh(t *testing.T) {
	executor, store, invocation := clusterAuthExecutor(t, "evaluated")
	for i := range 2 {
		executor.Inputs = authInputs()
		plan := savedAuthPlan(t, executor)
		step := authStep(t, plan)
		assert.Equal(t, runtime.DecisionRead, step.Decision)
		assert.True(t, step.Nonpersistent)
		assert.Nil(t, step.ObservedOutputs)
		assert.Equal(t, []string{"token"}, step.SensitiveOutputs)
		assert.Equal(t, 2*i+1, invocation.calls)
		encoded, err := json.Marshal(plan)
		require.NoError(t, err)
		for _, token := range invocation.tokens {
			assert.NotContains(t, string(encoded), token)
		}

		executor.Inputs = nil
		out, err := executor.ApplyPlan(t.Context(), plan)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"name": ""}, out.Outputs)
		assert.Equal(t, 2*i+2, invocation.calls)
		assertAuthNotSaved(t, store, invocation)
	}
	executor.Inputs = authInputs()
	_, err := executor.Refresh(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 4, invocation.calls)
	assertAuthNotSaved(t, store, invocation)
}

func TestClusterAuthNativeNameRequired(t *testing.T) {
	executor, store, invocation := clusterAuthExecutor(t, "evaluated")
	executor.Inputs = authInputs()
	plan := savedAuthPlan(t, executor)
	executor.Inputs["name"] = nil
	_, err := executor.Plan(t.Context())
	require.ErrorContains(t, err, authRule)
	_, err = executor.ApplyPlan(t.Context(), plan)
	require.ErrorContains(t, err, authRule)
	assert.Equal(t, 1, invocation.calls)
	_, err = store.Current()
	require.ErrorIs(t, err, state.ErrNoCurrent)
}

func TestClusterAuthDeferredNativeName(t *testing.T) {
	for _, value := range []any{"nonexistent", "", nil} {
		t.Run("name="+fmtAuthName(value), func(t *testing.T) {
			executor, store, invocation := clusterAuthExecutor(t, "deferred")
			executor.Inputs = authInputs()
			executor.Inputs["name"] = value
			plan := savedAuthPlan(t, executor)
			assert.Equal(t, map[string][]string{"name": {"action.seed.value"}},
				authStep(t, plan).UnresolvedInputs)
			assert.Zero(t, invocation.calls)
			executor.Inputs = nil
			_, err := executor.ApplyPlan(t.Context(), plan)
			if value == nil {
				require.ErrorContains(t, err, authRule)
				assert.Zero(t, invocation.calls)
				_, err = store.Current()
				require.ErrorIs(t, err, state.ErrNoCurrent)
			} else {
				require.NoError(t, err)
				assert.Equal(t, 1, invocation.calls)
				assertAuthNotSaved(t, store, invocation)
			}
		})
	}
}

func fmtAuthName(value any) string {
	if value == nil {
		return "null"
	}
	return value.(string)
}

func TestClusterAuthReadFailureHasNoOutput(t *testing.T) {
	for _, operation := range []string{"plan", "apply"} {
		t.Run(operation, func(t *testing.T) {
			executor, store, invocation := clusterAuthExecutor(t, "evaluated")
			executor.Inputs = authInputs()
			var err error
			if operation == "plan" {
				executor.Inputs["region"] = "cn-north-1"
				_, err = executor.Plan(t.Context())
			} else {
				plan := savedAuthPlan(t, executor)
				plan.Inputs["region"] = "cn-north-1"
				executor.Inputs = nil
				_, err = executor.ApplyPlan(t.Context(), plan)
			}
			require.ErrorContains(t, err, "partition")
			assert.Equal(t, len(invocation.tokens)+1, invocation.calls)
			snapshot, err := store.Current()
			if !errors.Is(err, state.ErrNoCurrent) {
				require.NoError(t, err)
				assert.Nil(t, snapshot.Find(authAddress))
			}
		})
	}
}

func TestClusterAuthTemporaryConfigurationLifecycle(t *testing.T) {
	executor, store, invocation := clusterAuthExecutor(t, "temporary")
	executor.Inputs = authInputs()
	var tokens []string
	executor.Libraries["consumer"].Configuration = &cfg.ConfigurationType[*authConsumerConfiguration]{New: func() *authConsumerConfiguration {
		return &authConsumerConfiguration{check: func(token string) {
			assert.Contains(t, token, "k8s-aws-v1.")
			tokens = append(tokens, token)
		}}
	}}
	plan := savedAuthPlan(t, executor)
	_, err := executor.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	require.NotEmpty(t, tokens)
	assertAuthNotSaved(t, store, invocation)

	for _, operation := range []string{"refresh", "destroy"} {
		before := len(tokens)
		switch operation {
		case "refresh":
			_, err = executor.Refresh(t.Context())
		case "destroy":
			executor.Destroy = true
			_, err = executor.ApplyPlan(t.Context(), savedAuthPlan(t, executor))
		}
		require.NoError(t, err)
		assert.Greater(t, len(tokens), before, operation)
		assertAuthNotSaved(t, store, invocation)
	}
	snapshot, err := store.Current()
	require.NoError(t, err)
	assert.Empty(t, snapshot.Entries)
}
