package elbv2

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/cloudboss/unobin/pkg/constraint"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
)

// LoadBalancerDataSource finds exactly one existing load balancer. ARN takes
// priority over name; omitted or empty selectors enumerate all load balancers.
// Tags select candidates by exact key/value subset after excluding aws: keys.
// Missing or ambiguous selections fail. Every read fetches current attributes
// and fresh user tags; unsupported final tagging is ignored only outside aws.
// Outputs include subnet projections, log settings and IPAM pools. Absent scalar
// attributes use empty, false or zero values; absent IPAM pools remain null.
// Set-derived security groups, subnets and subnet mappings are sorted and deduplicated.
// Subnet mappings use only each zone's first address. Attribute booleans are true
// only for the string "true". Malformed integers become zero; overflow saturates
// at Go int limits. Ordinary scalar duplicates use their first value; log fields
// use their last value. No read timeout or additional retry policy is imposed.
type LoadBalancerDataSource struct {
	// Arn is an optional generic AWS ARN. A nonempty ARN takes priority over Name.
	Arn *string `ub:"arn"`
	// Name selects a load balancer only when Arn is omitted or empty.
	Name *string `ub:"name"`
	// Tags requires exact values for each user key; empty and aws:-only maps do not filter.
	Tags *map[string]string `ub:"tags"`
}

// LoadBalancerDataSourceOutput contains current remote values, attributes and tags.
type LoadBalancerDataSourceOutput struct {
	LoadBalancerArn                                      string
	LoadBalancerName                                     string
	DNSName                                              string
	CanonicalHostedZoneId                                string
	CustomerOwnedIpv4Pool                                string
	EnablePrefixForIpv6SourceNat                         string
	EnforceSecurityGroupInboundRulesOnPrivateLinkTraffic string
	IpAddressType                                        string
	Type                                                 string
	VpcId                                                string
	SecurityGroups                                       []string
	IpamPools                                            *LoadBalancerDataSourceIpamPools
	ArnSuffix                                            string
	Internal                                             bool
	Subnets                                              []string
	SubnetMappings                                       []LoadBalancerDataSourceSubnetMapping
	Tags                                                 map[string]string
	ClientKeepAlive                                      int64
	IdleTimeout                                          int64
	SecondaryIpsAutoAssignedPerSubnet                    int64
	DesyncMitigationMode                                 string
	DNSRecordClientRoutingPolicy                         string
	XffHeaderProcessingMode                              string
	DropInvalidHeaderFields                              bool
	EnableCrossZoneLoadBalancing                         bool
	EnableDeletionProtection                             bool
	EnableHTTP2                                          bool
	EnableTLSVersionAndCipherSuiteHeaders                bool
	EnableWafFailOpen                                    bool
	EnableXffClientPort                                  bool
	EnableZonalShift                                     bool
	PreserveHostHeader                                   bool
	AccessLogs                                           LoadBalancerDataSourceLogs
	ConnectionLogs                                       LoadBalancerDataSourceLogs
	HealthCheckLogs                                      LoadBalancerDataSourceLogs
}

type LoadBalancerDataSourceIpamPools struct {
	Ipv4IpamPoolId string `ub:"ipv4-ipam-pool-id"`
}

// LoadBalancerDataSourceSubnetMapping uses only the first address in each zone.
type LoadBalancerDataSourceSubnetMapping struct {
	SubnetId           string `ub:"subnet-id"`
	OutpostId          string `ub:"outpost-id"`
	AllocationId       string `ub:"allocation-id"`
	Ipv6Address        string `ub:"ipv6-address"`
	PrivateIpv4Address string `ub:"private-ipv4-address"`
}

type LoadBalancerDataSourceLogs struct {
	Bucket  string `ub:"bucket"`
	Enabled bool   `ub:"enabled"`
	Prefix  string `ub:"prefix"`
}

const loadBalancerDataARNPattern = `^(|arn:aws(-[a-z]+)*:[^:]*:` +
	`([a-z]{2,4}(-[a-z]+)+-\d{1,2})?:` +
	`(aws|aws-managed|third-party|aws-marketplace|partner-managed|\d{12}|cw[^:\n]{10})?:` +
	`(?s:.+))$`

func (r *LoadBalancerDataSource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.IsMatch(r.Arn, loadBalancerDataARNPattern)).
			Message("arn must be a valid AWS ARN"),
	}
}

func (r *LoadBalancerDataSource) Read(
	ctx context.Context, cfg *awsCfg,
) (*LoadBalancerDataSourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var candidates []elbv2types.LoadBalancer
	paginator := elbv2.NewDescribeLoadBalancersPaginator(client, r.describeInput())
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("describe load balancers: %w", err)
		}
		candidates = append(candidates, page.LoadBalancers...)
	}
	selectors := map[string]string{}
	if r.Tags != nil {
		selectors = loadBalancerDataUserTags(*r.Tags)
	}
	if len(selectors) > 0 {
		matches := make([]elbv2types.LoadBalancer, 0, len(candidates))
		for _, lb := range candidates {
			tags, err := loadBalancerDataTags(ctx, client, aws.ToString(lb.LoadBalancerArn))
			if isLoadBalancerNotFound(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("filter load balancer tags: %w", err)
			}
			if loadBalancerDataTagsMatch(tags, selectors) {
				matches = append(matches, lb)
			}
		}
		candidates = matches
	}
	if len(candidates) != 1 {
		return nil, fmt.Errorf("load balancer lookup matched %d results; expected exactly one",
			len(candidates))
	}
	lb := candidates[0]
	arn := aws.ToString(lb.LoadBalancerArn)
	attributes, err := client.DescribeLoadBalancerAttributes(ctx,
		&elbv2.DescribeLoadBalancerAttributesInput{LoadBalancerArn: aws.String(arn)})
	if err != nil {
		return nil, fmt.Errorf("describe load balancer attributes %s: %w", arn, err)
	}
	tags, err := loadBalancerDataTags(ctx, client, arn)
	if err != nil && !partition.UnsupportedOperation(region(client), err) {
		return nil, fmt.Errorf("read final load balancer tags: %w", err)
	}
	out := loadBalancerDataOutput(lb, attributes.Attributes)
	out.Tags = loadBalancerDataUserTags(tags)
	return out, nil
}

func (r *LoadBalancerDataSource) describeInput() *elbv2.DescribeLoadBalancersInput {
	in := &elbv2.DescribeLoadBalancersInput{}
	if r.Arn != nil && *r.Arn != "" {
		in.LoadBalancerArns = []string{*r.Arn}
	} else if r.Name != nil && *r.Name != "" {
		in.Names = []string{*r.Name}
	}
	return in
}

func loadBalancerDataTags(
	ctx context.Context, client *elbv2.Client, arn string,
) (map[string]string, error) {
	response, err := client.DescribeTags(ctx,
		&elbv2.DescribeTagsInput{ResourceArns: []string{arn}})
	if err != nil {
		return nil, fmt.Errorf("describe tags for load balancer %s: %w", arn, err)
	}
	tags := map[string]string{}
	for _, description := range response.TagDescriptions {
		for _, tag := range description.Tags {
			tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
		}
	}
	return tags, nil
}

func loadBalancerDataUserTags(tags map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range tags {
		if !strings.HasPrefix(key, "aws:") {
			out[key] = value
		}
	}
	return out
}

func loadBalancerDataTagsMatch(tags, selectors map[string]string) bool {
	for key, value := range selectors {
		if actual, ok := tags[key]; !ok || actual != value {
			return false
		}
	}
	return true
}

var loadBalancerDataSuffix = regexp.MustCompile(`loadbalancer/(.+)$`)

func loadBalancerDataOutput(
	lb elbv2types.LoadBalancer, attributes []elbv2types.LoadBalancerAttribute,
) *LoadBalancerDataSourceOutput {
	values := map[string]string{}
	for _, attribute := range attributes {
		key := aws.ToString(attribute.Key)
		if _, exists := values[key]; !exists {
			values[key] = aws.ToString(attribute.Value)
		}
	}
	integer := func(key string) int64 {
		value, _ := strconv.Atoi(values[key])
		return int64(value)
	}
	boolean := func(key string) bool { return values[key] == "true" }
	logs := func(prefix string) LoadBalancerDataSourceLogs {
		out := LoadBalancerDataSourceLogs{}
		for _, attribute := range attributes {
			switch aws.ToString(attribute.Key) {
			case prefix + ".s3.bucket":
				out.Bucket = aws.ToString(attribute.Value)
			case prefix + ".s3.enabled":
				out.Enabled = aws.ToString(attribute.Value) == "true"
			case prefix + ".s3.prefix":
				out.Prefix = aws.ToString(attribute.Value)
			}
		}
		return out
	}
	out := &LoadBalancerDataSourceOutput{
		LoadBalancerArn:  aws.ToString(lb.LoadBalancerArn),
		LoadBalancerName: aws.ToString(lb.LoadBalancerName), DNSName: aws.ToString(lb.DNSName),
		CanonicalHostedZoneId:        aws.ToString(lb.CanonicalHostedZoneId),
		CustomerOwnedIpv4Pool:        aws.ToString(lb.CustomerOwnedIpv4Pool),
		EnablePrefixForIpv6SourceNat: string(lb.EnablePrefixForIpv6SourceNat),
		EnforceSecurityGroupInboundRulesOnPrivateLinkTraffic: aws.ToString(
			lb.EnforceSecurityGroupInboundRulesOnPrivateLinkTraffic),

		IpAddressType: string(lb.IpAddressType), Type: string(lb.Type), VpcId: aws.ToString(lb.VpcId),
		SecurityGroups: append([]string{}, lb.SecurityGroups...),
		Internal:       lb.Scheme == elbv2types.LoadBalancerSchemeEnumInternal,
		Subnets:        []string{}, SubnetMappings: []LoadBalancerDataSourceSubnetMapping{},
		ClientKeepAlive:                   integer("client_keep_alive.seconds"),
		IdleTimeout:                       integer("idle_timeout.timeout_seconds"),
		SecondaryIpsAutoAssignedPerSubnet: integer("secondary_ips.auto_assigned.per_subnet"),
		DesyncMitigationMode:              values["routing.http.desync_mitigation_mode"],
		DNSRecordClientRoutingPolicy:      values["dns_record.client_routing_policy"],
		XffHeaderProcessingMode:           values["routing.http.xff_header_processing.mode"],
		DropInvalidHeaderFields:           boolean("routing.http.drop_invalid_header_fields.enabled"),
		EnableCrossZoneLoadBalancing:      values["load_balancing.cross_zone.enabled"] == "true",
		EnableDeletionProtection:          values["deletion_protection.enabled"] == "true",
		EnableHTTP2:                       values["routing.http2.enabled"] == "true",

		EnableTLSVersionAndCipherSuiteHeaders: boolean(
			"routing.http.x_amzn_tls_version_and_cipher_suite.enabled"),

		EnableWafFailOpen:   values["waf.fail_open.enabled"] == "true",
		EnableXffClientPort: values["routing.http.xff_client_port.enabled"] == "true",
		EnableZonalShift:    values["zonal_shift.config.enabled"] == "true",
		PreserveHostHeader:  values["routing.http.preserve_host_header.enabled"] == "true",
		AccessLogs:          logs("access_logs"), ConnectionLogs: logs("connection_logs"),
		HealthCheckLogs: logs("health_check_logs"),
	}
	if suffix := loadBalancerDataSuffix.FindStringSubmatch(out.LoadBalancerArn); suffix != nil {
		out.ArnSuffix = suffix[1]
	}
	if lb.IpamPools != nil {
		out.IpamPools = &LoadBalancerDataSourceIpamPools{
			Ipv4IpamPoolId: aws.ToString(lb.IpamPools.Ipv4IpamPoolId),
		}
	}
	for _, zone := range lb.AvailabilityZones {
		out.Subnets = append(out.Subnets, aws.ToString(zone.SubnetId))
		mapping := LoadBalancerDataSourceSubnetMapping{
			SubnetId: aws.ToString(zone.SubnetId), OutpostId: aws.ToString(zone.OutpostId),
		}
		if len(zone.LoadBalancerAddresses) > 0 {
			address := zone.LoadBalancerAddresses[0]
			mapping.AllocationId = aws.ToString(address.AllocationId)
			mapping.Ipv6Address = aws.ToString(address.IPv6Address)
			mapping.PrivateIpv4Address = aws.ToString(address.PrivateIPv4Address)
		}
		out.SubnetMappings = append(out.SubnetMappings, mapping)
	}
	slices.Sort(out.SecurityGroups)
	out.SecurityGroups = slices.Compact(out.SecurityGroups)
	slices.Sort(out.Subnets)
	out.Subnets = slices.Compact(out.Subnets)
	slices.SortFunc(out.SubnetMappings, func(a, b LoadBalancerDataSourceSubnetMapping) int {
		for _, pair := range [][2]string{
			{a.SubnetId, b.SubnetId}, {a.OutpostId, b.OutpostId}, {a.AllocationId, b.AllocationId},
			{a.Ipv6Address, b.Ipv6Address}, {a.PrivateIpv4Address, b.PrivateIpv4Address},
		} {
			if order := strings.Compare(pair[0], pair[1]); order != 0 {
				return order
			}
		}
		return 0
	})
	out.SubnetMappings = slices.Compact(out.SubnetMappings)
	return out
}
