package elbv2

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudboss/unobin/pkg/check"
	"github.com/cloudboss/unobin/pkg/compile"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/resolve"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const loadBalancerRuntimeARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:" +
	"loadbalancer/app/test/abc"

type loadBalancerRuntimeCloud struct {
	mu      sync.Mutex
	history []url.Values
	name    string
	reverse bool
}

type loadBalancerSeed struct {
	Echo *string `ub:"echo"`
}
type loadBalancerSeedOutput struct {
	Value *string `ub:"value"`
}

func (r *loadBalancerSeed) Run(context.Context, runtime.NoConfig) (*loadBalancerSeedOutput, error) {
	return &loadBalancerSeedOutput{Value: r.Echo}, nil
}

func (c *loadBalancerRuntimeCloud) endpoint(t *testing.T) string {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.history = append(c.history, r.PostForm)
		action, body := r.PostForm.Get("Action"), ""
		switch action {
		case "DescribeLoadBalancers":
			groups := "<member>sg-a</member><member>sg-b</member>"
			zones := "<member><SubnetId>a</SubnetId></member><member><SubnetId>b</SubnetId></member>"
			if c.reverse {
				groups = "<member>sg-b</member><member>sg-a</member><member>sg-a</member>"
				zones = "<member><SubnetId>b</SubnetId></member><member><SubnetId>a</SubnetId>" +
					"</member><member><SubnetId>a</SubnetId></member>"
			}
			body = "<LoadBalancers><member><LoadBalancerArn>" + loadBalancerRuntimeARN +
				"</LoadBalancerArn><LoadBalancerName>" + c.name + "</LoadBalancerName>" +
				"<SecurityGroups>" + groups + "</SecurityGroups><AvailabilityZones>" + zones +
				"</AvailabilityZones></member></LoadBalancers>"
		case "DescribeLoadBalancerAttributes":
			body = "<Attributes/>"
		case "DescribeTags":
			body = "<TagDescriptions/>"
		default:
			t.Errorf("unexpected action %s", action)
		}
		fmt.Fprintf(w, "<%sResponse><%sResult>%s</%sResult></%sResponse>",
			action, action, body, action, action)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (c *loadBalancerRuntimeCloud) requests() []url.Values {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.history
	c.history = nil
	return out
}

func loadBalancerRuntimeRequests(arn any) []url.Values {
	first := url.Values{"Action": {"DescribeLoadBalancers"}, "Version": {"2015-12-01"}}
	if value, ok := arn.(string); ok && value != "" {
		first.Set("LoadBalancerArns.member.1", value)
	}
	return []url.Values{first,
		{"Action": {"DescribeLoadBalancerAttributes"}, "Version": {"2015-12-01"},
			"LoadBalancerArn": {loadBalancerRuntimeARN}},
		{"Action": {"DescribeTags"}, "Version": {"2015-12-01"},
			"ResourceArns.member.1": {loadBalancerRuntimeARN}},
	}
}

func loadBalancerExecutor(t *testing.T, fixture string) *runtime.Executor {
	t.Helper()
	schema := readLibrarySchema(t)
	for _, types := range []map[string]*runtime.TypeSchema{
		schema.Resources, schema.DataSources,
	} {
		for _, fields := range types {
			fields.EvaluatedInputs = fields.Inputs
		}
	}
	lib := runtime.LibraryWithPath(Library(),
		"github.com/cloudboss/unobin-library-aws//service/elbv2")
	lib.Schema = schema
	lib.Constraints = map[string][]lang.ConstraintSpec{
		"data-source.load-balancer": schema.DataSources["load-balancer"].Constraints,
	}
	libs := map[string]*runtime.Library{
		"elbv2": lib,
		"fixture": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[loadBalancerSeed, *loadBalancerSeedOutput, runtime.NoConfig](),
		}},
	}
	path := loadBalancerFixture(fixture)
	source, err := os.ReadFile(path)
	require.NoError(t, err)
	file, _, err := compile.ParseFactorySyntaxSource(path, source)
	require.NoError(t, err)
	body := file.Factory.Body
	checker := check.NewSyntax(body, libs, nil, "")
	require.NoError(t, checker.References(nil).Err())
	require.NoError(t, checker.LiteralConstraints().Err())
	store, err := local.NewStore(t.TempDir(), "test-lb", "test", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{
		DAG: checker.DAG(), SyntaxSource: &body, Libraries: libs, Store: store,
		Factory: state.FactoryInfo{Name: "test-lb", Version: "v0", ContentRevision: "test"},
	}
}

func loadBalancerSavedPlan(t *testing.T, executor *runtime.Executor) *runtime.PlanFile {
	t.Helper()
	plan, err := executor.Plan(t.Context())
	require.NoError(t, err)
	encoded, err := runtime.SealPlan(plan, encrypters.Noop{})
	require.NoError(t, err)
	return loadBalancerOpenPlan(t, encoded)
}

func loadBalancerOpenPlan(t *testing.T, encoded []byte) *runtime.PlanFile {
	t.Helper()
	plan, err := runtime.OpenPlan(encoded, func(*runtime.StateRef) (encrypt.Encrypter, error) {
		return encrypters.Noop{}, nil
	})
	require.NoError(t, err)
	return plan
}

func loadBalancerPlanStep(t *testing.T, plan *runtime.PlanFile) runtime.PlanStep {
	t.Helper()
	for _, step := range plan.Steps {
		if step.Address == "data-source.selected" {
			return step
		}
	}
	t.Fatal("load balancer data source absent from plan")
	return runtime.PlanStep{}
}

func TestLoadBalancerDataSourceEvaluatedSavedAndUnchanged(t *testing.T) {
	for _, arn := range []any{nil, "", loadBalancerRuntimeARN, "arn:aws::us-east-1:aws:resource"} {
		t.Run(fmt.Sprint(arn), func(t *testing.T) {
			cloud := &loadBalancerRuntimeCloud{name: "test"}
			executor := loadBalancerExecutor(t, "settled")
			inputs := map[string]any{"endpoint": cloud.endpoint(t), "arn": arn}
			executor.Inputs = inputs
			first := loadBalancerSavedPlan(t, executor)
			require.Equal(t, runtime.DecisionRead, loadBalancerPlanStep(t, first).Decision)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			executor.Inputs = nil
			_, err := executor.ApplyPlan(t.Context(), first)
			require.NoError(t, err)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			executor.Inputs = inputs
			unchanged := loadBalancerSavedPlan(t, executor)
			require.Equal(t, runtime.DecisionRead, loadBalancerPlanStep(t, unchanged).Decision)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			cloud.reverse = true
			_, err = executor.ApplyPlan(t.Context(), unchanged)
			require.NoError(t, err)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			unchanged = loadBalancerSavedPlan(t, executor)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			for _, invalid := range []string{
				"bad", "arn:other:elb:us-east-1:123456789012:r", "arn:aws:elb:wrong:123456789012:r",
				"arn:aws:elb:us-east-1:123:r", "arn:aws:elb:us-east-1:123456789012:",
			} {
				inputs["arn"] = invalid
				executor.Inputs = inputs
				_, err := executor.Plan(t.Context())
				require.ErrorContains(t, err,
					"data-source.selected: schema: constraints[0] (predicate): arn must be a valid AWS ARN")
				assert.Empty(t, cloud.requests())
				_, err = executor.ApplyPlan(t.Context(), unchanged)
				require.ErrorContains(t, err, "constraints[0] (predicate): arn must be a valid AWS ARN")
				assert.Empty(t, cloud.requests())
			}
			inputs["arn"] = arn
			executor.Inputs = inputs
			saved := loadBalancerSavedPlan(t, executor)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			cloud.name = "changed"
			_, err = executor.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, "data source data-source.selected changed since the plan")
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
			_, err = executor.ApplyPlan(t.Context(), loadBalancerSavedPlan(t, executor))
			require.NoError(t, err)
			assert.Equal(t, append(loadBalancerRuntimeRequests(arn), loadBalancerRuntimeRequests(arn)...),
				cloud.requests())
		})
	}
}

func TestLoadBalancerDataSourceDeferredSaved(t *testing.T) {
	for _, arn := range []any{loadBalancerRuntimeARN, "", nil, "invalid"} {
		t.Run(fmt.Sprint(arn), func(t *testing.T) {
			cloud := &loadBalancerRuntimeCloud{name: "test"}
			executor := loadBalancerExecutor(t, "deferred-null")
			executor.Inputs = map[string]any{"endpoint": cloud.endpoint(t), "arn": arn}
			saved := loadBalancerSavedPlan(t, executor)
			assert.Equal(t, map[string][]string{"arn": {"action.seed.value"}},
				loadBalancerPlanStep(t, saved).UnresolvedInputs)
			assert.Empty(t, cloud.requests())
			executor.Inputs = nil
			_, err := executor.ApplyPlan(t.Context(), saved)
			if arn == "invalid" {
				require.ErrorContains(t, err,
					"data-source.selected: schema: constraints[0] (predicate): arn must be a valid AWS ARN")
				assert.Empty(t, cloud.requests())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, loadBalancerRuntimeRequests(arn), cloud.requests())
		})
	}
}

func TestLoadBalancerDataSourceCompiledCLI(t *testing.T) {
	module, unobin := libraryModuleRoot(t), unobinModuleRoot(t)
	for _, fixture := range []string{"settled", "deferred", "scenario"} {
		t.Run(fixture, func(t *testing.T) {
			out := t.TempDir()
			path := loadBalancerFixture(fixture)
			if fixture == "scenario" {
				path = "../../tests/integration/scenarios/elbv2-alb/factory.ub"
			}
			result, err := compile.RunResult(compile.Options{
				FactoryPath: path, OutDir: out, Build: true,
				GoVersion: "1.26.2", CLIVersion: "v0.13.0", ReplaceUnobin: unobin.Dir,
				ReplaceGoModules: map[string]string{module.Path: module.Dir},
				NewResolver: func(directory string) (resolve.Resolver, error) {
					return resolve.NewLocalResolver(directory), nil
				}, Stdout: io.Discard, Stderr: io.Discard,
			})
			require.NoError(t, err)
			if fixture == "scenario" {
				return
			}
			cloud := &loadBalancerRuntimeCloud{name: "test"}
			endpoint := cloud.endpoint(t)
			template, err := os.ReadFile(filepath.Join(filepath.Dir(path), "config.ub"))
			require.NoError(t, err)
			configPath, planPath := filepath.Join(out, "config.ub"), filepath.Join(out, "saved.plan")
			config := strings.ReplaceAll(string(template), "ENDPOINT", endpoint)
			write := func(body string) {
				require.NoError(t, os.WriteFile(configPath, []byte(body), 0o600))
			}
			run := func(args ...string) (string, error) {
				cmd := exec.CommandContext(t.Context(), result.BinaryPath, args...)
				cmd.Dir = out
				output, err := cmd.CombinedOutput()
				return string(output), err
			}
			plan := func() *runtime.PlanFile {
				output, err := run("plan", "--config", configPath, "--out", planPath,
					"--allow-version-mismatch")
				require.NoError(t, err, output)
				encoded, err := os.ReadFile(planPath)
				require.NoError(t, err)
				return loadBalancerOpenPlan(t, encoded)
			}
			write(config)
			saved := plan()
			assert.Equal(t, runtime.DecisionRead, loadBalancerPlanStep(t, saved).Decision)
			if fixture == "settled" {
				assert.Equal(t, loadBalancerRuntimeRequests(loadBalancerRuntimeARN), cloud.requests())
			} else {
				assert.Empty(t, cloud.requests())
				assert.Equal(t, map[string][]string{"arn": {"action.seed.value"}},
					loadBalancerPlanStep(t, saved).UnresolvedInputs)
			}
			output, err := run("apply", planPath)
			require.NoError(t, err, output)
			assert.Equal(t, loadBalancerRuntimeRequests(loadBalancerRuntimeARN), cloud.requests())
			if fixture == "settled" {
				plan()
				assert.Equal(t, loadBalancerRuntimeRequests(loadBalancerRuntimeARN), cloud.requests())
				cloud.name = "changed"
				output, err = run("apply", planPath)
				require.Error(t, err, output)
				assert.Contains(t, output, "changed since the plan was computed")
				assert.Equal(t, loadBalancerRuntimeRequests(loadBalancerRuntimeARN), cloud.requests())
			}
			write(strings.ReplaceAll(config, loadBalancerRuntimeARN, "invalid"))
			if fixture == "settled" {
				output, err = run("plan", "--config", configPath, "--out", planPath,
					"--allow-version-mismatch")
			} else {
				plan()
				output, err = run("apply", planPath)
			}
			require.Error(t, err, output)
			assert.Contains(t, output, "constraints[0] (predicate): arn must be a valid AWS ARN")
			assert.Empty(t, cloud.requests())
		})
	}
}
