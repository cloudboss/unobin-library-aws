package ec2

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

type vpcAttributeSeed struct {
	Tenancy *string `ub:"tenancy"`
	Support *bool   `ub:"support"`
	Cidr    *string `ub:"cidr"`
}

type vpcAttributeSeedOutput struct {
	Tenancy *string `ub:"resolved-tenancy"`
	Support *bool   `ub:"resolved-support"`
	Cidr    *string `ub:"resolved-cidr"`
}

func (s *vpcAttributeSeed) Run(context.Context, runtime.NoConfig) (*vpcAttributeSeedOutput, error) {
	return &vpcAttributeSeedOutput{s.Tenancy, s.Support, s.Cidr}, nil
}

type vpcAttributeCloud struct {
	mu       sync.Mutex
	requests []url.Values
	values   map[string]bool
	exists   bool
	fail     string
	failAt   int
	calls    map[string]int
	cancel   context.CancelFunc
}

func (c *vpcAttributeCloud) endpoint(t *testing.T) string {
	t.Helper()
	if c.values == nil {
		c.values = map[string]bool{
			"enableDnsHostnames": false, "enableDnsSupport": true,
			"enableNetworkAddressUsageMetrics": false}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		c.mu.Lock()
		defer c.mu.Unlock()
		c.requests = append(c.requests, r.PostForm)
		action := r.PostForm.Get("Action")
		if c.calls == nil {
			c.calls = map[string]int{}
		}
		c.calls[action]++
		w.Header().Set("Content-Type", "text/xml")
		if action == c.fail && (c.failAt == 0 || c.calls[action] == c.failAt) {
			w.WriteHeader(400)
			fmt.Fprintf(w, "<Response><Errors><Error><Code>UnauthorizedOperation</Code>"+
				"<Message>%s failure</Message></Error></Errors></Response>", action)
			return
		}
		switch action {
		case "CreateVpc":
			c.exists = true
			fmt.Fprint(w, "<CreateVpcResponse><vpc><vpcId>vpc-one</vpcId></vpc></CreateVpcResponse>")
		case "DescribeVpcs":
			if c.cancel != nil {
				c.cancel()
			}
			fmt.Fprint(w, "<DescribeVpcsResponse><vpcSet>")
			if c.exists {
				fmt.Fprint(w, "<item><vpcId>vpc-one</vpcId><state>available</state>"+
					"<dhcpOptionsId>dopt-one</dhcpOptionsId><ownerId>123456789012</ownerId></item>")
			}
			fmt.Fprint(w, "</vpcSet></DescribeVpcsResponse>")
		case "DescribeVpcAttribute":
			attribute := r.PostForm.Get("Attribute")
			fmt.Fprintf(w, "<DescribeVpcAttributeResponse><%s><value>%t</value></%s>"+
				"</DescribeVpcAttributeResponse>", attribute, c.values[attribute], attribute)
		case "ModifyVpcAttribute":
			for name := range c.values {
				member := string(name[0]-32) + name[1:] + ".Value"
				if value := r.PostForm.Get(member); value != "" {
					c.values[name] = value == "true"
				}
			}
			fmt.Fprint(w, "<ModifyVpcAttributeResponse/>")
		case "DeleteVpc":
			c.exists = false
			fmt.Fprint(w, "<DeleteVpcResponse/>")
		default:
			t.Errorf("unexpected VPC request: %v", r.PostForm)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (c *vpcAttributeCloud) mutations() []url.Values {
	c.mu.Lock()
	defer c.mu.Unlock()
	var forms []url.Values
	for _, form := range c.requests {
		if form.Get("Action") != "DescribeVpcs" && form.Get("Action") != "DescribeVpcAttribute" {
			forms = append(forms, form)
		}
	}
	return forms
}

func vpcAttributeInputs(t *testing.T, endpoint string) map[string]any {
	t.Helper()
	inputs := peeringRuntimeInputs(t, endpoint, "us-east-1")
	cfg := inputs["aws-config"]
	return map[string]any{"aws-config": cfg, "cidr-block": "10.0.0.0/16",
		"instance-tenancy": nil, "amazon-provided-ipv6-cidr-block": nil,
		"ipv4-ipam-pool-id": nil, "ipv4-netmask-length": nil, "ipv6-cidr-block": nil,
		"ipv6-cidr-block-network-border-group": nil, "ipv6-ipam-pool-id": nil,
		"ipv6-netmask-length": nil, "enable-dns-hostnames": nil, "enable-dns-support": true,
		"enable-network-address-usage-metrics": nil}
}

func vpcAttributeLibrary(t *testing.T) map[string]*runtime.Library {
	t.Helper()
	lib := Library()
	lib.LibraryPath = "github.com/cloudboss/unobin-library-aws//service/ec2"
	schema := readLibrarySchema(t).Resources["vpc"]
	lib.Constraints = map[string][]lang.ConstraintSpec{"resource.vpc": schema.Constraints}
	lib.Defaults = map[string][]lang.DefaultSpec{"resource.vpc": schema.Defaults}
	return map[string]*runtime.Library{"aws-ec2": lib,
		"fixture": {Actions: map[string]runtime.ActionRegistration{
			"seed": runtime.MakeAction[vpcAttributeSeed, *vpcAttributeSeedOutput,
				runtime.NoConfig, *vpcAttributeSeed](),
		}}}
}

func vpcAttributeExecutor(t *testing.T, mode string, lib map[string]*runtime.Library,
	inputs map[string]any,
) *runtime.Executor {
	t.Helper()
	path := filepath.Join("testdata/ub/vpc-attributes", mode, "factory.ub")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	parsed, err := syntax.ParseSource(path, src)
	require.NoError(t, err)
	body := &parsed.Factory.Body
	store, err := local.NewStore(t.TempDir(), "factory", "stack", encrypters.Noop{})
	require.NoError(t, err)
	return &runtime.Executor{DAG: runtime.BuildSyntaxDAG(*body, lib), Libraries: lib, Inputs: inputs,
		SyntaxSource: body, Store: store,
		Factory: state.FactoryInfo{Name: "factory", Version: "v0", ContentRevision: "test"}}
}

func vpcAttributeSeedState(t *testing.T, exec *runtime.Executor, historical bool) {
	t.Helper()
	inputs := maps.Clone(exec.Inputs)
	cfg := inputs["aws-config"].(map[string]any)
	projection, err := state.ProjectPublicMap(cfg)
	require.NoError(t, err)
	delete(inputs, "aws-config")
	outputs := map[string]any{"vpc-id": "vpc-one", "dhcp-options-id": "dopt-one",
		"owner-id": "123456789012", "enable-dns-hostnames": false,
		"enable-dns-support": true, "enable-network-address-usage-metrics": false}
	if historical {
		for _, name := range []string{"enable-dns-hostnames", "enable-dns-support",
			"enable-network-address-usage-metrics"} {
			delete(inputs, name)
			delete(outputs, name)
		}
	}
	snap := state.NewSnapshot(exec.Factory, exec.Store.Stack())
	snap.Entries = []*state.Entry{{Address: peeringAddress, Category: "resource", SchemaVersion: 1,
		Binding: &state.Binding{Alias: "aws-ec2", Export: "vpc",
			LibraryPath: "github.com/cloudboss/unobin-library-aws//service/ec2"},
		Inputs: inputs, Configuration: projection, Outputs: outputs}}
	rev, err := exec.Store.Write(snap)
	require.NoError(t, err)
	require.NoError(t, exec.Store.SetCurrent(rev))
}

func TestVpcAttributesNativeDefaultsAndOldState(t *testing.T) {
	lib := vpcAttributeLibrary(t)
	for _, tc := range []struct {
		name, mode string
		support    bool
		historical bool
	}{
		{"omission", "omitted", true, false},
		{"false", "evaluated", false, false},
		{"schema one", "omitted", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cloud := &vpcAttributeCloud{exists: tc.historical}
			inputs := vpcAttributeInputs(t, cloud.endpoint(t))
			inputs["enable-dns-support"] = tc.support
			exec := vpcAttributeExecutor(t, tc.mode, lib, inputs)
			if tc.historical {
				vpcAttributeSeedState(t, exec, true)
			}
			plan := peeringRuntimeSavedPlan(t, exec)
			step := peeringRuntimeStep(t, plan)
			assert.Equal(t, tc.support, step.Inputs["enable-dns-support"])
			assert.Empty(t, step.ReplacementReasons)
			if tc.historical {
				assert.Equal(t, true, step.PriorInputs["enable-dns-support"])
			}
			_, err := exec.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			next := peeringRuntimeSavedPlan(t, exec)
			assert.Equal(t, runtime.DecisionNoOp, peeringRuntimeStep(t, next).Decision)
			if tc.historical {
				assert.Empty(t, cloud.mutations())
			} else {
				want := []url.Values{{"Action": {"CreateVpc"}, "Version": {"2016-11-15"},
					"CidrBlock": {"10.0.0.0/16"}}}
				if !tc.support {
					want = append(want, url.Values{"Action": {"ModifyVpcAttribute"},
						"Version": {"2016-11-15"}, "VpcId": {"vpc-one"}, "EnableDnsSupport.Value": {"false"}})
				}
				assert.Equal(t, want, cloud.mutations())
			}
		})
	}
}

func TestVpcAttributesNativeConstraintsSavedAndHistoricalDestroy(t *testing.T) {
	lib := vpcAttributeLibrary(t)

	for _, tc := range []struct {
		name       string
		changes    map[string]any
		diagnostic string
	}{
		{"tenancy", map[string]any{"instance-tenancy": "invalid"}, "constraints[0]"},
		{"IPv4 choices", map[string]any{"ipv4-netmask-length": int64(16),
			"ipv4-ipam-pool-id": "pool"}, "constraints[1]"},
		{"IPv4 pool", map[string]any{"cidr-block": nil, "ipv4-netmask-length": int64(16)},
			"constraints[2]"},
		{"IPv6 choices", map[string]any{"ipv6-cidr-block": "::/64", "ipv6-netmask-length": int64(64),
			"ipv6-ipam-pool-id": "pool"}, "constraints[3]"},
		{"IPv6 block pool", map[string]any{"ipv6-cidr-block": "::/64"}, "constraints[4]"},
		{"IPv6 netmask pool", map[string]any{"ipv6-netmask-length": int64(64)}, "constraints[5]"},
		{"Amazon IPv6", map[string]any{"amazon-provided-ipv6-cidr-block": true,
			"ipv6-ipam-pool-id": "pool"}, "constraints[6]"},
		{"border", map[string]any{"ipv6-cidr-block-network-border-group": "us-east-1"},
			"constraints[7]"},
		{"support null", map[string]any{"enable-dns-support": nil},
			`field "enable-dns-support": required but is null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cloud := &vpcAttributeCloud{exists: true}
			inputs := vpcAttributeInputs(t, cloud.endpoint(t))
			exec := vpcAttributeExecutor(t, "evaluated", lib, inputs)
			vpcAttributeSeedState(t, exec, false)
			plan := peeringRuntimeSavedPlan(t, exec)
			require.Equal(t, runtime.DecisionNoOp, peeringRuntimeStep(t, plan).Decision)
			_, err := exec.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			saved := peeringRuntimeSavedPlan(t, exec)
			maps.Copy(exec.Inputs, tc.changes)
			_, err = exec.ApplyPlan(t.Context(), saved)
			require.ErrorContains(t, err, tc.diagnostic)
			if tc.name != "support null" {
				require.ErrorContains(t, err, peeringAddress)
			}
			_, err = exec.Plan(t.Context())
			require.ErrorContains(t, err, tc.diagnostic)
			assert.Empty(t, cloud.mutations())
			vpcAttributeSeedState(t, exec, false)
			_, err = exec.Plan(t.Context())
			require.ErrorContains(t, err, tc.diagnostic)
			assert.Empty(t, cloud.mutations())
			exec.Destroy = true
			destroy := peeringRuntimeSavedPlan(t, exec)
			_, err = exec.ApplyPlan(t.Context(), destroy)
			require.NoError(t, err)
			assert.Equal(t, []url.Values{{"Action": {"DeleteVpc"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-one"}}}, cloud.mutations())
		})
	}
}

func TestVpcAttributesNativeDeferredReplacementPreflight(t *testing.T) {
	lib := vpcAttributeLibrary(t)
	for _, tc := range []struct {
		name, field, diagnostic string
		value                   any
	}{
		{"constraint", "instance-tenancy", "constraints[0]", "invalid"},
		{"null", "enable-dns-support", `field "enable-dns-support": required but is null`, nil},
		{"valid", "cidr-block", "", "10.1.0.0/16"},
		{"unchanged", "cidr-block", "", "10.0.0.0/16"},
		{"false support", "enable-dns-support", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cloud := &vpcAttributeCloud{exists: true}
			inputs := vpcAttributeInputs(t, cloud.endpoint(t))
			exec := vpcAttributeExecutor(t, "deferred", lib, inputs)
			vpcAttributeSeedState(t, exec, false)
			exec.Inputs[tc.field] = tc.value
			plan := peeringRuntimeSavedPlan(t, exec)
			step := peeringRuntimeStep(t, plan)
			assert.Equal(t, map[string][]string{
				"cidr-block":         {"action.seed.resolved-cidr"},
				"instance-tenancy":   {"action.seed.resolved-tenancy"},
				"enable-dns-support": {"action.seed.resolved-support"}}, step.UnresolvedInputs)
			require.Contains(t, step.AllowedDecisions, runtime.DecisionReplace)
			_, err := exec.ApplyPlan(t.Context(), plan)
			if tc.diagnostic != "" {
				require.ErrorContains(t, err, tc.diagnostic)
				assert.Empty(t, cloud.mutations())
				return
			}

			require.NoError(t, err)
			if tc.name == "unchanged" {
				assert.Empty(t, cloud.mutations())
				return
			}
			if tc.name == "false support" {
				assert.Equal(t, []url.Values{{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"},
					"VpcId": {"vpc-one"}, "EnableDnsSupport.Value": {"false"}}}, cloud.mutations())
				return
			}
			assert.Equal(t, []url.Values{
				{"Action": {"DeleteVpc"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"}},
				{"Action": {"CreateVpc"}, "Version": {"2016-11-15"}, "CidrBlock": {"10.1.0.0/16"}},
			}, cloud.mutations())
		})
	}
}

func TestVpcAttributesNativeDriftAndRemoval(t *testing.T) {
	lib := vpcAttributeLibrary(t)
	for _, managed := range []bool{false, true} {
		t.Run(fmt.Sprint(managed), func(t *testing.T) {
			cloud := &vpcAttributeCloud{exists: true}
			inputs := vpcAttributeInputs(t, cloud.endpoint(t))
			if managed {
				inputs["enable-dns-hostnames"], inputs["enable-network-address-usage-metrics"] =
					false, false
			}
			exec := vpcAttributeExecutor(t, "evaluated", lib, inputs)
			vpcAttributeSeedState(t, exec, false)
			cloud.values["enableDnsHostnames"], cloud.values["enableDnsSupport"],
				cloud.values["enableNetworkAddressUsageMetrics"] = true, false, true
			plan := peeringRuntimeSavedPlan(t, exec)
			step := peeringRuntimeStep(t, plan)
			require.Equal(t, runtime.DecisionUpdate, step.Decision)
			assert.Empty(t, step.ReplacementReasons)
			_, err := exec.ApplyPlan(t.Context(), plan)
			require.NoError(t, err)
			want := []url.Values{{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-one"}, "EnableDnsSupport.Value": {"true"}}}
			if managed {
				want = []url.Values{
					{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
						"EnableDnsHostnames.Value": {"false"}}, want[0],
					{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
						"EnableNetworkAddressUsageMetrics.Value": {"false"}}}
			}
			assert.Equal(t, want, cloud.mutations())
			settled := peeringRuntimeSavedPlan(t, exec)
			require.Equal(t, runtime.DecisionNoOp, peeringRuntimeStep(t, settled).Decision)
			snap, err := exec.Store.Current()
			require.NoError(t, err)
			out := snap.Find(peeringAddress).Outputs
			assert.Equal(t, !managed, out["enable-dns-hostnames"])
			assert.Equal(t, !managed, out["enable-network-address-usage-metrics"])
			exec.Inputs["enable-dns-hostnames"] = nil
			exec.Inputs["enable-network-address-usage-metrics"] = nil
			removal := peeringRuntimeSavedPlan(t, exec)
			_, err = exec.ApplyPlan(t.Context(), removal)
			require.NoError(t, err)
			assert.Equal(t, want, cloud.mutations())
		})
	}
}

func TestVpcAttributesNativeCreateFailureLeavesNoState(t *testing.T) {
	lib := vpcAttributeLibrary(t)
	for _, tc := range []struct {
		name, action string
		nth          int
		cancel       bool
	}{
		{"availability", "DescribeVpcs", 1, false},
		{"modify", "ModifyVpcAttribute", 1, false},
		{"propagation", "DescribeVpcAttribute", 1, false},
		{"final VPC", "DescribeVpcs", 2, false},
		{"final attribute", "DescribeVpcAttribute", 2, false},
		{"cancellation", "", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cloud := &vpcAttributeCloud{fail: tc.action, failAt: tc.nth}
			inputs := vpcAttributeInputs(t, cloud.endpoint(t))
			inputs["enable-dns-hostnames"] = true
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cloud.cancel = cancel
			}

			exec := vpcAttributeExecutor(t, "evaluated", lib, inputs)
			plan := peeringRuntimeSavedPlan(t, exec)
			_, err := exec.ApplyPlan(ctx, plan)
			if tc.cancel {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorContains(t, err, tc.action+" failure")
			}
			assert.False(t, cloud.exists)
			snap, err := exec.Store.Current()
			if err != nil {
				require.True(t, errors.Is(err, state.ErrNoCurrent))
			}
			if snap != nil {
				assert.Nil(t, snap.Find(peeringAddress))
			}
			mutations := cloud.mutations()
			require.NotEmpty(t, mutations)
			assert.Equal(t, url.Values{"Action": {"DeleteVpc"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-one"}}, mutations[len(mutations)-1])
		})
	}
}

func TestVpcAttributesNativeSupportRemovalRestoresDefault(t *testing.T) {
	lib := vpcAttributeLibrary(t)
	cloud := &vpcAttributeCloud{}
	inputs := vpcAttributeInputs(t, cloud.endpoint(t))
	inputs["enable-dns-support"] = false
	exec := vpcAttributeExecutor(t, "evaluated", lib, inputs)
	plan := peeringRuntimeSavedPlan(t, exec)
	_, err := exec.ApplyPlan(t.Context(), plan)
	require.NoError(t, err)
	omitted := vpcAttributeExecutor(t, "omitted", lib, inputs)
	omitted.Store = exec.Store
	restore := peeringRuntimeSavedPlan(t, omitted)
	step := peeringRuntimeStep(t, restore)
	require.Equal(t, runtime.DecisionUpdate, step.Decision)
	assert.Empty(t, step.ReplacementReasons)
	_, err = omitted.ApplyPlan(t.Context(), restore)
	require.NoError(t, err)
	assert.Equal(t, []url.Values{
		{"Action": {"CreateVpc"}, "Version": {"2016-11-15"}, "CidrBlock": {"10.0.0.0/16"}},
		{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
			"EnableDnsSupport.Value": {"false"}},
		{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
			"EnableDnsSupport.Value": {"true"}},
	}, cloud.mutations())
	settled := peeringRuntimeSavedPlan(t, omitted)
	assert.Equal(t, runtime.DecisionNoOp, peeringRuntimeStep(t, settled).Decision)
}
