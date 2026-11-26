package elbv2

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const loadBalancerDataARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:" +
	"loadbalancer/app/test/abc"

func TestLoadBalancerDataSourceRead(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	var requests []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		requests = append(requests, r.PostForm)
		action := r.PostForm.Get("Action")
		body := ""
		switch action {
		case "DescribeLoadBalancers":
			body = "<LoadBalancers><member><LoadBalancerArn>" + loadBalancerDataARN +
				"</LoadBalancerArn></member></LoadBalancers>"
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
	defer server.Close()
	out, err := (&LoadBalancerDataSource{}).Read(t.Context(), &awsCfg{
		Region: aws.String("us-east-1"), EndpointURL: &server.URL,
	})
	require.NoError(t, err)
	assert.Equal(t, loadBalancerDataARN, out.LoadBalancerArn)
	assert.Equal(t, []url.Values{
		{"Action": {"DescribeLoadBalancers"}, "Version": {"2015-12-01"}},
		{"Action": {"DescribeLoadBalancerAttributes"}, "Version": {"2015-12-01"},
			"LoadBalancerArn": {loadBalancerDataARN}},
		{"Action": {"DescribeTags"}, "Version": {"2015-12-01"},
			"ResourceArns.member.1": {loadBalancerDataARN}},
	}, requests)
}

type loadBalancerDataCloud struct {
	requests []url.Values
	respond  func(url.Values) (int, string)
}

func (c *loadBalancerDataCloud) configuration(t *testing.T, region string) *awsCfg {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			return
		}
		c.requests = append(c.requests, r.PostForm)
		status, body := c.respond(r.PostForm)
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(status)
		if status != 200 {
			fmt.Fprint(w, body)
			return
		}
		action := r.PostForm.Get("Action")
		fmt.Fprintf(w, "<%sResponse><%sResult>%s</%sResult></%sResponse>",
			action, action, body, action, action)
	}))
	t.Cleanup(server.Close)
	return &awsCfg{Region: &region, EndpointURL: &server.URL, MaxAttempts: aws.Int64(1)}
}

func loadBalancerDataPage(marker string, arns ...string) string {
	var body strings.Builder
	fmt.Fprint(&body, "<LoadBalancers>")
	for _, arn := range arns {
		fmt.Fprintf(&body, "<member><LoadBalancerArn>%s</LoadBalancerArn></member>", arn)
	}
	fmt.Fprintf(&body, "</LoadBalancers><NextMarker>%s</NextMarker>", marker)
	return body.String()
}

func loadBalancerDataTagXML(tags map[string]string) string {
	var body strings.Builder
	fmt.Fprint(&body, "<TagDescriptions><member><Tags>")
	for key, value := range tags {
		fmt.Fprintf(&body, "<member><Key>%s</Key><Value>%s</Value></member>", key, value)
	}
	fmt.Fprint(&body, "</Tags></member></TagDescriptions>")
	return body.String()
}

func loadBalancerDataError(code string) string {
	return "<ErrorResponse><Error><Code>" + code +
		"</Code><Message>test failure</Message></Error></ErrorResponse>"
}

func loadBalancerDataRequest(action string, fields ...string) url.Values {
	form := url.Values{"Action": {action}, "Version": {"2015-12-01"}}
	for i := 0; i < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return form
}

func TestLoadBalancerDataSelectors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		input  LoadBalancerDataSource
		fields []string
	}{
		{name: "omitted"},
		{name: "empty", input: LoadBalancerDataSource{Arn: aws.String(""), Name: aws.String("")}},
		{name: "arn", input: LoadBalancerDataSource{Arn: aws.String(loadBalancerDataARN)},
			fields: []string{"LoadBalancerArns.member.1", loadBalancerDataARN}},
		{name: "name", input: LoadBalancerDataSource{Name: aws.String("test")},
			fields: []string{"Names.member.1", "test"}},
		{name: "both", input: LoadBalancerDataSource{
			Arn: aws.String(loadBalancerDataARN), Name: aws.String("ignored")},
			fields: []string{"LoadBalancerArns.member.1", loadBalancerDataARN}},
		{name: "empty arn", input: LoadBalancerDataSource{Arn: aws.String(""), Name: aws.String("test")},
			fields: []string{"Names.member.1", "test"}},
		{name: "empty tags", input: LoadBalancerDataSource{Tags: &map[string]string{}}},
		{name: "system tags", input: LoadBalancerDataSource{
			Tags: &map[string]string{"aws:ignored": "x"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cloud := &loadBalancerDataCloud{respond: func(form url.Values) (int, string) {
				if form.Get("Action") == "DescribeLoadBalancers" {
					return 200, loadBalancerDataPage("", loadBalancerDataARN)
				}
				return 200, ""
			}}
			out, err := tt.input.Read(t.Context(), cloud.configuration(t, "us-east-1"))
			require.NoError(t, err)
			assert.Equal(t, &LoadBalancerDataSourceOutput{
				LoadBalancerArn: loadBalancerDataARN, ArnSuffix: "app/test/abc",
				SecurityGroups: []string{}, Subnets: []string{},
				SubnetMappings: []LoadBalancerDataSourceSubnetMapping{}, Tags: map[string]string{},
			}, out)
			assert.Equal(t, []url.Values{
				loadBalancerDataRequest("DescribeLoadBalancers", tt.fields...),
				loadBalancerDataRequest("DescribeLoadBalancerAttributes",
					"LoadBalancerArn", loadBalancerDataARN),
				loadBalancerDataRequest("DescribeTags", "ResourceArns.member.1", loadBalancerDataARN),
			}, cloud.requests)
		})
	}
}

func TestLoadBalancerDataPaginationAndTags(t *testing.T) {
	for _, mode := range []string{"match", "missing empty key", "mismatch", "multiple",
		"candidate missing", "candidate failure", "second page failure"} {
		t.Run(mode, func(t *testing.T) {
			tagCalls := 0
			cloud := &loadBalancerDataCloud{respond: func(form url.Values) (int, string) {
				switch form.Get("Action") {
				case "DescribeLoadBalancers":
					if form.Get("Marker") == "" {
						return 200, loadBalancerDataPage("next", "first")
					}
					if mode == "second page failure" {
						return 400, loadBalancerDataError("AccessDenied")
					}
					return 200, loadBalancerDataPage("", loadBalancerDataARN)
				case "DescribeTags":
					tagCalls++
					if form.Get("ResourceArns.member.1") == "first" {
						switch mode {
						case "candidate missing":
							return 400, loadBalancerDataError("LoadBalancerNotFound")
						case "candidate failure":
							return 400, loadBalancerDataError("AccessDenied")
						case "multiple":
							return 200, loadBalancerDataTagXML(map[string]string{"stage": "", "extra": "ok"})
						}
						return 200, loadBalancerDataTagXML(map[string]string{"stage": "wrong"})
					}
					if tagCalls == 3 {
						return 200, loadBalancerDataTagXML(map[string]string{"fresh": "yes", "aws:hidden": "x"})
					}
					if mode == "missing empty key" {
						return 200, loadBalancerDataTagXML(map[string]string{"extra": "ok"})
					}
					value := ""
					if mode == "mismatch" {
						value = "wrong"
					}
					return 200, loadBalancerDataTagXML(map[string]string{"stage": value, "extra": "ok"})
				}
				return 200, ""
			}}
			out, err := (&LoadBalancerDataSource{
				Tags: &map[string]string{"stage": "", "aws:ignored": "x"},
			}).Read(t.Context(), cloud.configuration(t, "us-east-1"))
			want := []url.Values{
				loadBalancerDataRequest("DescribeLoadBalancers"),
				loadBalancerDataRequest("DescribeLoadBalancers", "Marker", "next"),
			}
			if mode != "second page failure" {
				want = append(want, loadBalancerDataRequest("DescribeTags", "ResourceArns.member.1", "first"))
				if mode != "candidate failure" {
					want = append(want, loadBalancerDataRequest("DescribeTags",
						"ResourceArns.member.1", loadBalancerDataARN))
				}
			}
			switch mode {
			case "match", "candidate missing":
				require.NoError(t, err)
				assert.Equal(t, map[string]string{"fresh": "yes"}, out.Tags)
				want = append(want,
					loadBalancerDataRequest("DescribeLoadBalancerAttributes",
						"LoadBalancerArn", loadBalancerDataARN),
					loadBalancerDataRequest("DescribeTags", "ResourceArns.member.1", loadBalancerDataARN))
			case "missing empty key", "mismatch":
				require.ErrorContains(t, err, "matched 0 results")
			case "multiple":
				require.ErrorContains(t, err, "matched 2 results")
			case "candidate failure":
				require.ErrorContains(t, err, "filter load balancer tags")
			case "second page failure":
				require.ErrorContains(t, err, "describe load balancers")
			}
			assert.Equal(t, want, cloud.requests)
		})
	}
}

func TestLoadBalancerDataErrorsAndSuppression(t *testing.T) {
	for _, stage := range []string{
		"DescribeLoadBalancers", "DescribeLoadBalancerAttributes", "DescribeTags",
	} {
		for _, code := range []string{"LoadBalancerNotFound", "AccessDenied", "UnexpectedError"} {
			for _, region := range []string{"us-east-1", "us-iso-east-1"} {
				t.Run(stage+"/"+code+"/"+region, func(t *testing.T) {
					cloud := &loadBalancerDataCloud{respond: func(form url.Values) (int, string) {
						if form.Get("Action") == stage {
							return 400, loadBalancerDataError(code)
						}
						return 200, loadBalancerDataPage("", loadBalancerDataARN)
					}}
					out, err := (&LoadBalancerDataSource{}).Read(t.Context(), cloud.configuration(t, region))
					if stage == "DescribeTags" && code == "AccessDenied" && region == "us-iso-east-1" {
						require.NoError(t, err)
						assert.Equal(t, map[string]string{}, out.Tags)
						return
					}
					require.Error(t, err)
					context := map[string]string{
						"DescribeLoadBalancers":          "describe load balancers",
						"DescribeLoadBalancerAttributes": "describe load balancer attributes",
						"DescribeTags":                   "read final load balancer tags",
					}
					require.ErrorContains(t, err, context[stage])
					assert.Nil(t, out)
					var apiError smithy.APIError
					require.ErrorAs(t, err, &apiError)
					assert.Equal(t, code, apiError.ErrorCode())
					if code == "LoadBalancerNotFound" {
						var missing *elbv2types.LoadBalancerNotFoundException
						assert.ErrorAs(t, err, &missing)
					}
					assert.Equal(t, stage, cloud.requests[len(cloud.requests)-1].Get("Action"))
				})
			}
		}
	}
	cloud := &loadBalancerDataCloud{respond: func(form url.Values) (int, string) {
		if form.Get("Action") == "DescribeTags" {
			return 400, loadBalancerDataError("AccessDenied")
		}
		return 200, loadBalancerDataPage("", loadBalancerDataARN)
	}}
	_, err := (&LoadBalancerDataSource{Tags: &map[string]string{"stage": "x"}}).
		Read(t.Context(), cloud.configuration(t, "us-iso-east-1"))
	require.ErrorContains(t, err, "filter load balancer tags")
	cloud.requests = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = (&LoadBalancerDataSource{}).Read(ctx, cloud.configuration(t, "us-east-1"))
	assert.True(t, errors.Is(err, context.Canceled))
	assert.Empty(t, cloud.requests)
}

func TestLoadBalancerDataProjection(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	minInt := -maxInt - 1
	positiveOverflow := strconv.FormatUint(uint64(maxInt)+1, 10)
	negativeOverflow := "-" + strconv.FormatUint(uint64(maxInt)+2, 10)
	zone := `<member><SubnetId>subnet-b</SubnetId><OutpostId>outpost</OutpostId>
<LoadBalancerAddresses><member><AllocationId>allocation</AllocationId>
<IPv6Address>2001:db8::1</IPv6Address><PrivateIPv4Address>10.0.0.1</PrivateIPv4Address>
</member><member><AllocationId>ignored</AllocationId></member></LoadBalancerAddresses></member>`
	for _, tt := range []struct {
		name          string
		integers      [3]string
		wantIntegers  [3]int64
		invalid       bool
		duplicateLogs string
	}{
		{name: "populated", integers: [3]string{"3600", "120", "2"},
			wantIntegers: [3]int64{3600, 120, 2}},
		{name: "malformed", integers: [3]string{"bad", "1.5", "-bad"}, invalid: true},
		{name: "positive overflow", integers: [3]string{
			positiveOverflow, positiveOverflow, positiveOverflow},
			wantIntegers: [3]int64{int64(maxInt), int64(maxInt), int64(maxInt)}},
		{name: "negative overflow", integers: [3]string{
			negativeOverflow, negativeOverflow, negativeOverflow},
			wantIntegers: [3]int64{int64(minInt), int64(minInt), int64(minInt)}},
		{name: "negative", integers: [3]string{"-1", "-2", "-3"},
			wantIntegers: [3]int64{-1, -2, -3}},
		{name: "last log values", duplicateLogs: "last"},
		{name: "empty log values", duplicateLogs: "empty"},
		{name: "nil log values", duplicateLogs: "nil"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			attributes := [][2]string{
				{"client_keep_alive.seconds", "3600"}, {"idle_timeout.timeout_seconds", "120"},
				{"secondary_ips.auto_assigned.per_subnet", "2"},
				{"routing.http.desync_mitigation_mode", "defensive"},
				{"dns_record.client_routing_policy", "any_availability_zone"},
				{"routing.http.xff_header_processing.mode", "preserve"},
				{"routing.http.drop_invalid_header_fields.enabled", "true"},
				{"load_balancing.cross_zone.enabled", "true"}, {"deletion_protection.enabled", "true"},
				{"routing.http2.enabled", "true"},
				{"routing.http.x_amzn_tls_version_and_cipher_suite.enabled", "true"},
				{"waf.fail_open.enabled", "true"}, {"routing.http.xff_client_port.enabled", "true"},
				{"zonal_shift.config.enabled", "true"}, {"routing.http.preserve_host_header.enabled", "true"},
			}
			for _, prefix := range []string{"access_logs", "connection_logs", "health_check_logs"} {
				attributes = append(attributes, [2]string{prefix + ".s3.bucket", prefix},
					[2]string{prefix + ".s3.enabled", "true"}, [2]string{prefix + ".s3.prefix", "logs/"})
			}
			for i, value := range tt.integers {
				attributes[i][1] = value
			}
			if tt.invalid {
				for i := range attributes {
					if attributes[i][1] == "true" {
						attributes[i][1] = "TRUE"
					}
				}
			}
			for _, attribute := range attributes[:15] {
				attributes = append(attributes, [2]string{attribute[0], "ignored"})
			}
			attributes = append(attributes, [2]string{"unknown", "ignored"})
			for _, prefix := range []string{"access_logs", "connection_logs", "health_check_logs"} {
				switch tt.duplicateLogs {
				case "last":
					attributes = append(attributes, [2]string{prefix + ".s3.bucket", "last-bucket"},
						[2]string{prefix + ".s3.enabled", "false"},
						[2]string{prefix + ".s3.prefix", "last/"})
				case "empty":
					for _, key := range []string{"bucket", "enabled", "prefix"} {
						attributes = append(attributes, [2]string{prefix + ".s3." + key, ""})
					}
				}
			}
			cloud := &loadBalancerDataCloud{respond: func(form url.Values) (int, string) {
				switch form.Get("Action") {
				case "DescribeLoadBalancers":
					return 200, `<LoadBalancers><member><LoadBalancerArn>` + loadBalancerDataARN +
						`</LoadBalancerArn><LoadBalancerName>test</LoadBalancerName><DNSName>dns</DNSName>
<CanonicalHostedZoneId>zone</CanonicalHostedZoneId>
<CustomerOwnedIpv4Pool>pool</CustomerOwnedIpv4Pool>
<EnablePrefixForIpv6SourceNat>on</EnablePrefixForIpv6SourceNat>
` + `<EnforceSecurityGroupInboundRulesOnPrivateLinkTraffic>` +
						`off</EnforceSecurityGroupInboundRulesOnPrivateLinkTraffic>` + `
<IpAddressType>dualstack</IpAddressType><Type>network</Type>
<VpcId>vpc</VpcId><Scheme>internal</Scheme>
<SecurityGroups><member>sg-b</member><member>sg-a</member><member>sg-b</member></SecurityGroups>
<IpamPools><Ipv4IpamPoolId>ipam</Ipv4IpamPoolId></IpamPools><AvailabilityZones>` + zone +
						`<member><SubnetId>subnet-a</SubnetId></member>` + zone +
						`</AvailabilityZones></member></LoadBalancers>`
				case "DescribeLoadBalancerAttributes":
					var body strings.Builder
					body.WriteString("<Attributes>")
					for _, attribute := range attributes {
						fmt.Fprintf(&body, "<member><Key>%s</Key><Value>%s</Value></member>",
							attribute[0], attribute[1])
					}
					if tt.duplicateLogs == "nil" {
						for _, prefix := range []string{"access_logs", "connection_logs", "health_check_logs"} {
							for _, key := range []string{"bucket", "enabled", "prefix"} {
								fmt.Fprintf(&body, "<member><Key>%s.s3.%s</Key></member>", prefix, key)
							}
						}
					}
					body.WriteString("</Attributes>")
					return 200, body.String()
				default:
					return 200, loadBalancerDataTagXML(map[string]string{"stage": "now", "aws:hidden": "x"})
				}
			}}
			out, err := (&LoadBalancerDataSource{}).Read(t.Context(), cloud.configuration(t, "us-east-1"))
			require.NoError(t, err)
			want := &LoadBalancerDataSourceOutput{
				LoadBalancerArn: loadBalancerDataARN, LoadBalancerName: "test", DNSName: "dns",
				CanonicalHostedZoneId: "zone", CustomerOwnedIpv4Pool: "pool",
				EnablePrefixForIpv6SourceNat:                         "on",
				EnforceSecurityGroupInboundRulesOnPrivateLinkTraffic: "off",
				IpAddressType: "dualstack", Type: "network", VpcId: "vpc",
				SecurityGroups: []string{"sg-a", "sg-b"},
				IpamPools:      &LoadBalancerDataSourceIpamPools{Ipv4IpamPoolId: "ipam"},
				ArnSuffix:      "app/test/abc", Internal: true, Subnets: []string{"subnet-a", "subnet-b"},
				SubnetMappings: []LoadBalancerDataSourceSubnetMapping{
					{SubnetId: "subnet-a"}, {SubnetId: "subnet-b", OutpostId: "outpost",
						AllocationId: "allocation", Ipv6Address: "2001:db8::1", PrivateIpv4Address: "10.0.0.1"},
				},
				Tags:            map[string]string{"stage": "now"},
				ClientKeepAlive: tt.wantIntegers[0], IdleTimeout: tt.wantIntegers[1],
				SecondaryIpsAutoAssignedPerSubnet: tt.wantIntegers[2],
				DesyncMitigationMode:              "defensive",
				DNSRecordClientRoutingPolicy:      "any_availability_zone",
				XffHeaderProcessingMode:           "preserve", DropInvalidHeaderFields: !tt.invalid,
				EnableCrossZoneLoadBalancing: !tt.invalid, EnableDeletionProtection: !tt.invalid,
				EnableHTTP2: !tt.invalid, EnableTLSVersionAndCipherSuiteHeaders: !tt.invalid,
				EnableWafFailOpen: !tt.invalid, EnableXffClientPort: !tt.invalid, EnableZonalShift: !tt.invalid,
				PreserveHostHeader: !tt.invalid,
				AccessLogs: LoadBalancerDataSourceLogs{
					Bucket: "access_logs", Enabled: !tt.invalid, Prefix: "logs/"},
				ConnectionLogs: LoadBalancerDataSourceLogs{
					Bucket: "connection_logs", Enabled: !tt.invalid, Prefix: "logs/"},
				HealthCheckLogs: LoadBalancerDataSourceLogs{
					Bucket: "health_check_logs", Enabled: !tt.invalid, Prefix: "logs/"},
			}
			switch tt.duplicateLogs {
			case "last":
				want.AccessLogs = LoadBalancerDataSourceLogs{Bucket: "last-bucket", Prefix: "last/"}
				want.ConnectionLogs, want.HealthCheckLogs = want.AccessLogs, want.AccessLogs
			case "empty", "nil":
				want.AccessLogs = LoadBalancerDataSourceLogs{}
				want.ConnectionLogs, want.HealthCheckLogs = want.AccessLogs, want.AccessLogs
			}
			assert.Equal(t, want, out)
		})
	}
}
