package ec2

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVpcAttributeRetryTiming(t *testing.T) {
	mismatch := errors.New("observed false; wanted true")
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		success int
		delays  []time.Duration
		calls   int
	}{
		{"immediate", time.Minute, 1, nil, 1},
		{"progression and cap", time.Minute, 9, []time.Duration{
			500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second,
			8 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second}, 9},
		{"crossing deadline and final success", time.Second, 4,
			[]time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}, 4},
		{"deadline at boundary", 500 * time.Millisecond, 3,
			[]time.Duration{500 * time.Millisecond, time.Second}, 3},
		{"crossing deadline timeout", time.Second, 0,
			[]time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(0, 0)
			var delays []time.Duration
			c := &vpcAttributeClient{now: func() time.Time { return now }, timeout: tc.timeout,
				sleep: func(_ context.Context, d time.Duration) error {
					delays = append(delays, d)
					now = now.Add(d)
					return nil
				}}
			calls := 0
			err := c.retry(t.Context(), func(err error) bool { return errors.Is(err, mismatch) },
				func() error {
					calls++
					if calls == tc.success {
						return nil
					}
					return mismatch
				})
			if tc.success == 0 {
				require.ErrorIs(t, err, mismatch)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.calls, calls)
			assert.Equal(t, tc.delays, delays)
		})
	}
}

func TestVpcAttributeModifyRequests(t *testing.T) {
	for _, attribute := range []ec2types.VpcAttributeName{
		ec2types.VpcAttributeNameEnableDnsHostnames, ec2types.VpcAttributeNameEnableDnsSupport,
		ec2types.VpcAttributeNameEnableNetworkAddressUsageMetrics,
	} {
		for _, wanted := range []bool{true, false} {
			t.Run(string(attribute)+"="+boolText(wanted), func(t *testing.T) {
				fake := newFakeEC2(t)
				fake.on("ModifyVpcAttribute", func(_ int, form url.Values) (int, string) {
					member := string(attribute)
					member = string(member[0]-32) + member[1:]
					assert.Equal(t, url.Values{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"},
						"VpcId": {"vpc-one"}, member + ".Value": {boolText(wanted)}}, form)
					return 200, "<ModifyVpcAttributeResponse/>"
				})
				fake.on("DescribeVpcAttribute", func(_ int, form url.Values) (int, string) {
					assert.Equal(t, url.Values{"Action": {"DescribeVpcAttribute"}, "Version": {"2016-11-15"},
						"VpcId": {"vpc-one"}, "Attribute": {string(attribute)}}, form)
					return 200, attributeXML(string(attribute), wanted)
				})
				sdk, err := newClient(t.Context(), fake.configuration())
				require.NoError(t, err)
				c := &vpcAttributeClient{ec2: sdk, now: time.Now, timeout: time.Minute}
				require.NoError(t, c.modify(t.Context(), "vpc-one", attribute, wanted))
			})
		}
	}
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func attributeXML(attribute string, value bool) string {
	return "<DescribeVpcAttributeResponse><" + attribute + "><value>" + boolText(value) +
		"</value></" + attribute + "></DescribeVpcAttributeResponse>"
}

func TestVpcAttributeReconcileOmissionAndFalse(t *testing.T) {
	fake := newFakeEC2(t)
	var values = map[string]bool{"enableDnsHostnames": true, "enableDnsSupport": false,
		"enableNetworkAddressUsageMetrics": true}
	fake.on("ModifyVpcAttribute", func(_ int, form url.Values) (int, string) {
		for name := range values {
			member := string(name[0]-32) + name[1:] + ".Value"
			if value := form.Get(member); value != "" {
				values[name] = value == "true"
			}
		}
		return 200, "<ModifyVpcAttributeResponse/>"
	})
	fake.on("DescribeVpcAttribute", func(_ int, form url.Values) (int, string) {
		return 200, attributeXML(form.Get("Attribute"), values[form.Get("Attribute")])
	})
	sdk, err := newClient(t.Context(), fake.configuration())
	require.NoError(t, err)
	c := &vpcAttributeClient{ec2: sdk, now: time.Now, timeout: time.Minute}
	r := &VpcResource{EnableDnsSupport: true, EnableDnsHostnames: aws.Bool(false),
		EnableNetworkAddressUsageMetrics: aws.Bool(false)}
	require.NoError(t, r.reconcileAttributes(t.Context(), c, "vpc-one", &VpcResourceOutput{
		EnableDnsHostnames: true, EnableDnsSupport: false, EnableNetworkAddressUsageMetrics: true}))
	assert.Equal(t, []url.Values{
		{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
			"EnableDnsHostnames.Value": {"false"}},
		{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
			"EnableDnsSupport.Value": {"true"}},
		{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"}, "VpcId": {"vpc-one"},
			"EnableNetworkAddressUsageMetrics.Value": {"false"}},
	}, fake.sent("ModifyVpcAttribute"))
	r.EnableDnsHostnames, r.EnableNetworkAddressUsageMetrics = nil, nil
	require.NoError(t, r.reconcileAttributes(t.Context(), c, "vpc-one", &VpcResourceOutput{
		EnableDnsHostnames: true, EnableDnsSupport: true, EnableNetworkAddressUsageMetrics: true}))
	assert.Equal(t, map[string]bool{"enableDnsHostnames": false, "enableDnsSupport": true,
		"enableNetworkAddressUsageMetrics": false}, values)
}

func TestVpcAttributeReads(t *testing.T) {
	for _, attribute := range []string{
		"enableDnsHostnames", "enableDnsSupport", "enableNetworkAddressUsageMetrics",
	} {
		for _, tc := range []struct {
			name, body, code string
			want             bool
			wantErr          bool
		}{
			{name: "true", body: attributeXML(attribute, true), want: true},
			{name: "false", body: attributeXML(attribute, false)},
			{name: "nil inner", body: "<DescribeVpcAttributeResponse><" + attribute + "/>" +
				"</DescribeVpcAttributeResponse>"},
			{name: "empty", body: "<DescribeVpcAttributeResponse/>", wantErr: true},
			{name: "not found", code: "InvalidVpcID.NotFound", wantErr: true},
			{name: "terminal", code: "UnauthorizedOperation", wantErr: true},
		} {
			t.Run(attribute+"/"+tc.name, func(t *testing.T) {
				fake := newFakeEC2(t)
				fake.on("DescribeVpcAttribute", func(int, url.Values) (int, string) {
					if tc.code != "" {
						return 400, ec2ErrorXML(tc.code, "failure")
					}
					return 200, tc.body
				})
				sdk, err := newClient(t.Context(), fake.configuration())
				require.NoError(t, err)
				c := newVpcAttributeClient(sdk)
				got, err := c.attribute(t.Context(), "vpc-one", ec2types.VpcAttributeName(attribute))
				if tc.wantErr {
					require.ErrorContains(t, err, "vpc-one")
					require.ErrorContains(t, err, attribute)
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, tc.want, got)
			})
		}
	}
}

func TestVpcAttributeReadCompleteAndNewResourceRetry(t *testing.T) {
	fake := newFakeEC2(t)
	fake.on("DescribeVpcs", func(int, url.Values) (int, string) {
		return 200, describeVpcsAvailableXML
	})
	fake.on("DescribeVpcAttribute", func(n int, form url.Values) (int, string) {
		if n == 1 {
			return 400, ec2ErrorXML("InvalidVpcID.NotFound", "propagating")
		}
		if n == 2 {
			return 200, "<DescribeVpcAttributeResponse/>"
		}
		return 200, attributeXML(form.Get("Attribute"), form.Get("Attribute") != "enableDnsSupport")
	})
	sdk, err := newClient(t.Context(), fake.configuration())
	require.NoError(t, err)
	c := newVpcAttributeClient(sdk)
	var delays []time.Duration
	c.sleep = func(_ context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return nil
	}
	out, err := c.read(t.Context(), "vpc-0123456789abcdef0", true)
	require.NoError(t, err)
	assert.Equal(t, &VpcResourceOutput{VpcId: "vpc-0123456789abcdef0",
		DhcpOptionsId: "dopt-0123456789abcdef0", OwnerId: "123456789012",
		EnableDnsHostnames: true, EnableDnsSupport: false, EnableNetworkAddressUsageMetrics: true}, out)
	assert.Equal(t, []time.Duration{500 * time.Millisecond, time.Second}, delays)
	var attributes []string
	for _, form := range fake.sent("DescribeVpcAttribute") {
		attributes = append(attributes,
			form.Get("Attribute"))
	}
	assert.Equal(t, []string{"enableDnsHostnames", "enableDnsHostnames", "enableDnsHostnames",
		"enableDnsSupport", "enableNetworkAddressUsageMetrics"}, attributes)
}

func TestVpcAttributeCreateOrderedAndBaseline(t *testing.T) {
	for _, mode := range []string{"omitted", "baseline", "opposite"} {
		t.Run(mode, func(t *testing.T) {
			opposite := mode == "opposite"
			fake := newFakeEC2(t)
			fake.on("CreateVpc", func(_ int, form url.Values) (int, string) {
				assert.Equal(t, url.Values{"Action": {"CreateVpc"}, "Version": {"2016-11-15"},
					"CidrBlock": {"10.0.0.0/16"}}, form)
				return 200, createVpcResponseXML
			})
			fake.on("DescribeVpcs", func(int, url.Values) (int, string) {
				return 200, describeVpcsAvailableXML
			})
			values := map[string]bool{"enableDnsHostnames": false, "enableDnsSupport": true,
				"enableNetworkAddressUsageMetrics": false}
			fake.on("ModifyVpcAttribute", func(_ int, form url.Values) (int, string) {
				for name := range values {
					member := string(name[0]-32) + name[1:] + ".Value"
					if value := form.Get(member); value != "" {
						values[name] = value == "true"
					}
				}
				return 200, "<ModifyVpcAttributeResponse/>"
			})
			fake.on("DescribeVpcAttribute", func(_ int, form url.Values) (int, string) {
				return 200, attributeXML(form.Get("Attribute"), values[form.Get("Attribute")])
			})
			r := &VpcResource{CidrBlock: aws.String("10.0.0.0/16"), EnableDnsSupport: !opposite}
			if mode != "omitted" {
				r.EnableDnsHostnames = aws.Bool(opposite)
				r.EnableNetworkAddressUsageMetrics = aws.Bool(opposite)
			}
			out, err := r.Create(t.Context(), fake.configuration())
			require.NoError(t, err)
			assert.Equal(t, &VpcResourceOutput{VpcId: "vpc-0123456789abcdef0",
				DhcpOptionsId: "dopt-0123456789abcdef0", OwnerId: "123456789012",
				EnableDnsHostnames: opposite, EnableDnsSupport: !opposite,
				EnableNetworkAddressUsageMetrics: opposite}, out)
			sequence := []string{"CreateVpc", "DescribeVpcs"}
			if opposite {
				for range 3 {
					sequence = append(sequence,
						"ModifyVpcAttribute", "DescribeVpcAttribute")
				}
			}
			sequence = append(sequence, "DescribeVpcs", "DescribeVpcAttribute",
				"DescribeVpcAttribute", "DescribeVpcAttribute")
			var got []string
			for _, form := range fake.requests {
				got = append(got, form.Get("Action"))
			}
			assert.Equal(t, sequence, got)
		})
	}
}

func TestVpcAttributeUpdateObservedAndFallback(t *testing.T) {
	for _, observed := range []bool{false, true} {
		t.Run(boolText(observed), func(t *testing.T) {
			fake := newFakeEC2(t)
			fake.on("DescribeVpcs", func(int, url.Values) (int, string) {
				return 200, describeVpcsAvailableXML
			})
			fake.on("ModifyVpcAttribute", func(int, url.Values) (int, string) {
				return 200, "<ModifyVpcAttributeResponse/>"
			})
			fake.on("DescribeVpcAttribute", func(_ int, form url.Values) (int, string) {
				return 200, attributeXML(form.Get("Attribute"), true)
			})
			prior := runtime.Prior[VpcResource, *VpcResourceOutput, *awsCfg]{
				Inputs: VpcResource{EnableDnsSupport: true}, Outputs: &VpcResourceOutput{
					VpcId: "vpc-0123456789abcdef0", EnableDnsSupport: false}}
			if observed {
				prior.Outputs.EnableDnsSupport = true
				prior.Observed = &VpcResourceOutput{EnableDnsSupport: false}
			}
			r := &VpcResource{EnableDnsSupport: true}
			out, err := r.Update(t.Context(), fake.configuration(), prior)
			require.NoError(t, err)
			assert.True(t, out.EnableDnsHostnames)
			assert.True(t, out.EnableDnsSupport)
			assert.True(t, out.EnableNetworkAddressUsageMetrics)
			assert.Equal(t, []url.Values{{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-0123456789abcdef0"}, "EnableDnsSupport.Value": {"true"}}},
				fake.sent("ModifyVpcAttribute"))
		})
	}
}

func TestVpcAttributeCreateCompensation(t *testing.T) {
	for _, phase := range []string{"availability", "modify", "propagation", "final read", "cancel"} {
		t.Run(phase, func(t *testing.T) {
			fake := newFakeEC2(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fake.on("CreateVpc", func(int, url.Values) (int, string) {
				return 200, createVpcResponseXML
			})
			fake.on("DescribeVpcs", func(n int, _ url.Values) (int, string) {
				if phase == "cancel" {
					cancel()
				}
				if phase == "availability" || (phase == "final read" && n > 1) {
					return 400, ec2ErrorXML("UnauthorizedOperation", "original failure")
				}
				return 200, describeVpcsAvailableXML
			})
			fake.on("ModifyVpcAttribute", func(int, url.Values) (int, string) {
				if phase == "modify" {
					return 400, ec2ErrorXML("UnauthorizedOperation", "original failure")
				}
				return 200, "<ModifyVpcAttributeResponse/>"
			})
			fake.on("DescribeVpcAttribute", func(int, url.Values) (int, string) {
				return 400, ec2ErrorXML("UnauthorizedOperation", "original failure")
			})
			fake.on("DeleteVpc", func(_ int, form url.Values) (int, string) {
				assert.Equal(t, "vpc-0123456789abcdef0", form.Get("VpcId"))
				return 400, ec2ErrorXML("UnauthorizedOperation", "cleanup failure")
			})
			r := &VpcResource{EnableDnsSupport: true}
			if phase == "modify" || phase == "propagation" {
				r.EnableDnsHostnames = aws.Bool(true)
			}
			out, err := r.Create(ctx, fake.configuration())
			require.Error(t, err)
			assert.Nil(t, out)
			if phase == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorContains(t, err, "original failure")
			}
			require.ErrorContains(t, err, "cleanup failure")
			assert.Equal(t, []url.Values{{"Action": {"DeleteVpc"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-0123456789abcdef0"}}}, fake.sent("DeleteVpc"))
		})
	}
}

func TestVpcAttributeRetryTerminalAndCancellation(t *testing.T) {
	terminal := errors.New("terminal")
	for _, phase := range []string{"terminal", "before", "sleep"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			c := &vpcAttributeClient{now: time.Now, timeout: time.Minute,
				sleep: func(ctx context.Context, _ time.Duration) error {
					cancel()
					return ctx.Err()
				}}
			if phase == "before" {
				cancel()
			}
			err := c.retry(ctx, func(error) bool { return phase != "terminal" }, func() error {
				calls++
				return terminal
			})
			if phase == "terminal" {
				require.ErrorIs(t, err, terminal)
			} else {
				require.ErrorIs(t, err, context.Canceled)
			}
			wantCalls := 1
			if phase == "before" {
				wantCalls = 0
			}
			assert.Equal(t, wantCalls, calls)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, vpcAttributeSleep(ctx, time.Minute), context.Canceled)
	require.NoError(t, vpcAttributeSleep(t.Context(), 0))
}

func TestVpcAttributeReadFailuresAreNotVpcDeletion(t *testing.T) {
	for _, code := range []string{"empty", "InvalidVpcID.NotFound", "UnauthorizedOperation"} {
		for _, newResource := range []bool{false, true} {
			if newResource && code != "UnauthorizedOperation" {
				continue
			}
			t.Run(code+boolText(newResource), func(t *testing.T) {
				fake := newFakeEC2(t)
				fake.on("DescribeVpcs", func(int, url.Values) (int, string) {
					return 200, describeVpcsAvailableXML
				})
				fake.on("DescribeVpcAttribute", func(int, url.Values) (int, string) {
					if code == "empty" {
						return 200, "<DescribeVpcAttributeResponse/>"
					}
					return 400, ec2ErrorXML(code, "failed")
				})
				sdk, err := newClient(t.Context(), fake.configuration())
				require.NoError(t, err)
				c := newVpcAttributeClient(sdk)
				c.sleep = func(context.Context, time.Duration) error { t.Fatal("unexpected retry"); return nil }
				_, err = c.read(t.Context(), "vpc-0123456789abcdef0", newResource)
				require.ErrorContains(t, err, "enableDnsHostnames")
				assert.NotErrorIs(t, err, runtime.ErrNotFound)
				_, err = c.attribute(t.Context(), "vpc-one", ec2types.VpcAttributeNameEnableDnsHostnames)
				if code != "empty" {
					require.ErrorContains(t, err, code)
				}
			})
		}
	}
}

func TestVpcAttributeModifyErrorsDoNotRetryOrAdvance(t *testing.T) {
	for _, code := range []string{"empty", "InvalidVpcID.NotFound", "UnauthorizedOperation"} {
		t.Run(code, func(t *testing.T) {
			fake := newFakeEC2(t)
			fake.on("ModifyVpcAttribute", func(int, url.Values) (int, string) {
				return 200, "<ModifyVpcAttributeResponse/>"
			})
			fake.on("DescribeVpcAttribute", func(int, url.Values) (int, string) {
				if code == "empty" {
					return 200, "<DescribeVpcAttributeResponse/>"
				}
				return 400, ec2ErrorXML(code, "failed")
			})
			sdk, err := newClient(t.Context(), fake.configuration())
			require.NoError(t, err)
			c := newVpcAttributeClient(sdk)
			c.sleep = func(context.Context, time.Duration) error { t.Fatal("unexpected retry"); return nil }
			r := &VpcResource{EnableDnsHostnames: aws.Bool(true), EnableDnsSupport: false,
				EnableNetworkAddressUsageMetrics: aws.Bool(true)}
			err = r.reconcileAttributes(t.Context(), c, "vpc-one", &VpcResourceOutput{
				EnableDnsSupport: true})
			require.ErrorContains(t, err, "enableDnsHostnames")
			assert.Equal(t, []url.Values{{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-one"}, "EnableDnsHostnames.Value": {"true"}}}, fake.sent("ModifyVpcAttribute"))
		})
	}
}

func TestVpcAttributeTimeoutAndCanceledReconciliation(t *testing.T) {
	for _, cancelDuringSleep := range []bool{false, true} {
		t.Run(boolText(cancelDuringSleep), func(t *testing.T) {
			fake := newFakeEC2(t)
			fake.on("ModifyVpcAttribute", func(int, url.Values) (int, string) {
				return 200, "<ModifyVpcAttributeResponse/>"
			})
			fake.on("DescribeVpcAttribute", func(_ int, form url.Values) (int, string) {
				return 200, attributeXML(form.Get("Attribute"), false)
			})
			sdk, err := newClient(t.Context(), fake.configuration())
			require.NoError(t, err)
			c := newVpcAttributeClient(sdk)
			c.timeout = 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var delays []time.Duration
			c.sleep = func(_ context.Context, delay time.Duration) error {
				delays = append(delays, delay)
				if cancelDuringSleep {
					cancel()
					return ctx.Err()
				}
				return nil
			}
			r := &VpcResource{EnableDnsHostnames: aws.Bool(true), EnableDnsSupport: false,
				EnableNetworkAddressUsageMetrics: aws.Bool(true)}
			err = r.reconcileAttributes(ctx, c, "vpc-one", &VpcResourceOutput{EnableDnsSupport: true})
			if cancelDuringSleep {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.ErrorContains(t, err, "VPC vpc-one attribute enableDnsHostnames")
				require.ErrorContains(t, err, "observed false, wanted true")
			}
			assert.Equal(t, []time.Duration{500 * time.Millisecond}, delays)
			assert.Equal(t, []url.Values{{"Action": {"ModifyVpcAttribute"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-one"}, "EnableDnsHostnames.Value": {"true"}}}, fake.sent("ModifyVpcAttribute"))
			calls := []url.Values{{"Action": {"DescribeVpcAttribute"}, "Version": {"2016-11-15"},
				"VpcId": {"vpc-one"}, "Attribute": {"enableDnsHostnames"}}}
			if !cancelDuringSleep {
				calls = append(calls, calls[0])
			}
			assert.Equal(t, calls, fake.sent("DescribeVpcAttribute"))
		})
	}
}
