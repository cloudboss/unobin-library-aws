package route53

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/tagsync"
)

type healthCheckClient interface {
	CreateHealthCheck(context.Context, *route53.CreateHealthCheckInput,
		...func(*route53.Options)) (*route53.CreateHealthCheckOutput, error)
	GetHealthCheck(context.Context, *route53.GetHealthCheckInput,
		...func(*route53.Options)) (*route53.GetHealthCheckOutput, error)
	UpdateHealthCheck(context.Context, *route53.UpdateHealthCheckInput,
		...func(*route53.Options)) (*route53.UpdateHealthCheckOutput, error)
	DeleteHealthCheck(context.Context, *route53.DeleteHealthCheckInput,
		...func(*route53.Options)) (*route53.DeleteHealthCheckOutput, error)
	ListTagsForResource(context.Context, *route53.ListTagsForResourceInput,
		...func(*route53.Options)) (*route53.ListTagsForResourceOutput, error)
	ChangeTagsForResource(context.Context, *route53.ChangeTagsForResourceInput,
		...func(*route53.Options)) (*route53.ChangeTagsForResourceOutput, error)
}

var (
	healthCheckPartition = regexp.MustCompile(`^aws(-[a-z]+)*$`)
	healthCheckRegion    = regexp.MustCompile(`^[a-z]{2,4}(?:-[a-z]+)+-\d{1,2}$`)
	healthCheckAccount   = regexp.MustCompile(
		`^(aws|aws-managed|third-party|aws-marketplace|partner-managed|\d{12}|cw.{10})$`)
)

func (r *HealthCheckResource) prepareHealthCheck() (*types.HealthCheckConfig, error) {
	if value := aws.ToString(r.RoutingControlArn); value != "" {
		parsed, err := arn.Parse(value)
		if err != nil || !healthCheckPartition.MatchString(parsed.Partition) || parsed.Resource == "" ||
			(parsed.Region != "" && !healthCheckRegion.MatchString(parsed.Region)) ||
			(parsed.AccountID != "" && !healthCheckAccount.MatchString(parsed.AccountID)) {
			return nil, fmt.Errorf("routing-control-arn must be a valid ARN: %q", value)
		}
	}
	in := &types.HealthCheckConfig{Type: types.HealthCheckType(r.Type),
		IPAddress:                healthCheckNonempty(r.IpAddress),
		FullyQualifiedDomainName: healthCheckNonempty(r.Fqdn),
		ResourcePath:             healthCheckNonempty(r.ResourcePath),
		SearchString:             healthCheckNonempty(r.SearchString),
		Port:                     healthCheckNonzero(r.Port),
		FailureThreshold:         healthCheckNonzero(r.FailureThreshold),
		RequestInterval:          healthCheckNonzero(r.RequestInterval),
		EnableSNI:                healthCheckTrue(r.EnableSni), Disabled: healthCheckTrue(r.Disabled),
		Inverted: healthCheckTrue(r.InvertHealthcheck),
	}
	for _, region := range healthCheckSet(ptr.Value(r.Regions)) {
		in.Regions = append(in.Regions, types.HealthCheckRegion(region))
	}
	switch in.Type {
	case types.HealthCheckTypeCalculated:
		in.HealthThreshold = healthCheckInt32(r.ChildHealthThreshold)
		if len(ptr.Value(r.ChildHealthchecks)) > 0 {
			in.ChildHealthChecks = healthCheckSet(*r.ChildHealthchecks)
		}
	case types.HealthCheckTypeCloudwatchMetric:
		in.AlarmIdentifier = &types.AlarmIdentifier{
			Name:   healthCheckNonempty(r.CloudwatchAlarmName),
			Region: types.CloudWatchRegion(aws.ToString(r.CloudwatchAlarmRegion)),
		}
		in.InsufficientDataHealthStatus = types.InsufficientDataHealthStatus(
			aws.ToString(r.InsufficientDataHealthStatus))
	case types.HealthCheckTypeRecoveryControl:
		in.RoutingControlArn = healthCheckNonempty(r.RoutingControlArn)
		in.MeasureLatency = healthCheckTrue(r.MeasureLatency)
	default:
		in.MeasureLatency = healthCheckTrue(r.MeasureLatency)
	}
	return in, nil
}

func (r *HealthCheckResource) createHealthCheck(ctx context.Context,
	client healthCheckClient, region string) (*HealthCheckResourceOutput, error) {
	config, err := r.prepareHealthCheck()
	if err != nil {
		return nil, err
	}
	token := rand.Text()
	if name := aws.ToString(r.ReferenceName); name != "" {
		token = name + "-" + token
	}
	resp, err := client.CreateHealthCheck(ctx, &route53.CreateHealthCheckInput{
		CallerReference: aws.String(token), HealthCheckConfig: config,
	})
	if err != nil {
		return nil, fmt.Errorf("create health check: %w", err)
	}
	if resp == nil || resp.HealthCheck == nil ||
		aws.ToString(resp.HealthCheck.Id) == "" || len(aws.ToString(resp.HealthCheck.Id)) > 64 {
		return nil, errors.New("create health check returned no valid health-check-id")
	}
	id := *resp.HealthCheck.Id
	finish := func() (*HealthCheckResourceOutput, error) {
		if err := changeHealthCheckTags(ctx, client, id, nil, ptr.Value(r.Tags)); err != nil {
			return nil, err
		}
		return readHealthCheck(ctx, client, id, region)
	}
	out, err := finish()
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return nil, errors.Join(fmt.Errorf("finish creating health check %s: %w", id, err),
		deleteHealthCheck(cleanupCtx, client, id))
}

func readHealthCheck(ctx context.Context, client healthCheckClient,
	id, region string) (*HealthCheckResourceOutput, error) {
	resp, err := client.GetHealthCheck(ctx,
		&route53.GetHealthCheckInput{HealthCheckId: aws.String(id)})
	if healthCheckNotFound(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get health check %s: %w", id, err)
	}
	if resp == nil || resp.HealthCheck == nil || resp.HealthCheck.HealthCheckConfig == nil {
		return nil, fmt.Errorf("get health check %s returned no configuration", id)
	}
	tags, err := readHealthCheckTags(ctx, client, id)
	if err != nil {
		return nil, err
	}
	c := resp.HealthCheck.HealthCheckConfig
	out := &HealthCheckResourceOutput{
		HealthCheckId: id, ARN: fmt.Sprintf("arn:%s:route53:::healthcheck/%s", partition.Of(region), id),
		Type: string(c.Type), Tags: tags,
		HealthThreshold:   healthCheckInt(c.HealthThreshold),
		ChildHealthChecks: healthCheckSet(c.ChildHealthChecks),
		Disabled:          c.Disabled, MeasureLatency: c.MeasureLatency, EnableSNI: c.EnableSNI,
		FailureThreshold:         healthCheckInt(c.FailureThreshold),
		FullyQualifiedDomainName: c.FullyQualifiedDomainName,
		ResourcePath:             c.ResourcePath, SearchString: c.SearchString, Inverted: c.Inverted,
		IPAddress: c.IPAddress, Port: healthCheckInt(c.Port),
		RequestInterval:              healthCheckInt(c.RequestInterval),
		RoutingControlArn:            c.RoutingControlArn,
		InsufficientDataHealthStatus: string(c.InsufficientDataHealthStatus),
	}
	if c.AlarmIdentifier != nil {
		out.AlarmIdentifier = &HealthCheckAlarmIdentifier{
			Name: c.AlarmIdentifier.Name, Region: string(c.AlarmIdentifier.Region),
		}
	}
	for _, value := range c.Regions {
		out.Regions = append(out.Regions, string(value))
	}
	out.Regions = healthCheckSet(out.Regions)
	return out, nil
}

func (r *HealthCheckResource) updateHealthCheck(ctx context.Context,
	client healthCheckClient, region string,
	prior runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg],
) (*HealthCheckResourceOutput, error) {
	if _, err := r.prepareHealthCheck(); err != nil {
		return nil, err
	}
	id, err := healthCheckID(prior.Outputs)
	if err != nil {
		return nil, err
	}
	observed := prior.Observed
	if observed == nil {
		observed = prior.Outputs
	}
	if err := changeHealthCheckTags(ctx, client, id, observed.Tags, ptr.Value(r.Tags)); err != nil {
		return nil, err
	}
	in, changed := r.healthCheckUpdate(id, prior.Inputs, observed)
	if changed {
		if _, err := client.UpdateHealthCheck(ctx, in); err != nil {
			return nil, fmt.Errorf("update health check %s: %w", id, err)
		}
	}
	return readHealthCheck(ctx, client, id, region)
}

func (r *HealthCheckResource) healthCheckUpdate(id string, previous HealthCheckResource,
	out *HealthCheckResourceOutput) (*route53.UpdateHealthCheckInput, bool) {
	remote := HealthCheckResource{
		ChildHealthThreshold: out.HealthThreshold, ChildHealthchecks: &out.ChildHealthChecks,
		Disabled: out.Disabled, EnableSni: out.EnableSNI, FailureThreshold: out.FailureThreshold,
		Fqdn: out.FullyQualifiedDomainName, IpAddress: out.IPAddress, InvertHealthcheck: out.Inverted,
		Port: out.Port, Regions: &out.Regions, ResourcePath: out.ResourcePath,
		SearchString:                 out.SearchString,
		InsufficientDataHealthStatus: aws.String(out.InsufficientDataHealthStatus),
	}
	if out.AlarmIdentifier != nil {
		remote.CloudwatchAlarmName = out.AlarmIdentifier.Name
		remote.CloudwatchAlarmRegion = aws.String(out.AlarmIdentifier.Region)
	}

	in := &route53.UpdateHealthCheckInput{HealthCheckId: aws.String(id)}
	changed := false
	setString := func(desired, old, observed *string, target **string, equal func(*string,
		*string) bool) {
		if !equal(desired, old) || (desired != nil && !equal(desired, observed)) {
			*target = aws.String(aws.ToString(desired))
			changed = true
		}
	}
	equalString := func(a, b *string) bool { return aws.ToString(a) == aws.ToString(b) }
	setString(r.Fqdn, previous.Fqdn, remote.Fqdn, &in.FullyQualifiedDomainName, equalString)
	setString(r.ResourcePath, previous.ResourcePath, remote.ResourcePath,
		&in.ResourcePath, equalString)
	setString(r.SearchString, previous.SearchString, remote.SearchString,
		&in.SearchString, equalString)
	setString(r.IpAddress, previous.IpAddress, remote.IpAddress, &in.IPAddress, healthCheckIPsEqual)
	setBool := func(desired, old, observed *bool, target **bool, computed bool) {
		if computed && desired == nil {
			return
		}
		if aws.ToBool(desired) != aws.ToBool(old) ||
			aws.ToBool(desired) != aws.ToBool(observed) {
			*target = aws.Bool(aws.ToBool(desired))
			changed = true
		}
	}
	setBool(r.Disabled, previous.Disabled, remote.Disabled, &in.Disabled, false)
	setBool(r.InvertHealthcheck, previous.InvertHealthcheck, remote.InvertHealthcheck, &in.Inverted,
		false)
	setBool(r.EnableSni, previous.EnableSni, remote.EnableSni, &in.EnableSNI, true)
	setInt := func(desired, old, observed *int, target **int32, computed bool) {
		if computed && desired == nil {
			return
		}
		if runtime.Changed(desired, old) ||
			(desired != nil && aws.ToInt(desired) != aws.ToInt(observed)) {
			*target = aws.Int32(int32(aws.ToInt(desired)))
			changed = true
		}
	}
	setInt(r.Port, previous.Port, remote.Port, &in.Port, false)
	setInt(r.ChildHealthThreshold, previous.ChildHealthThreshold,
		remote.ChildHealthThreshold, &in.HealthThreshold, false)
	setInt(r.FailureThreshold, previous.FailureThreshold,
		remote.FailureThreshold, &in.FailureThreshold, true)
	if !healthCheckSetsEqual(r.ChildHealthchecks, previous.ChildHealthchecks) ||
		(r.ChildHealthchecks != nil &&
			!healthCheckSetsEqual(r.ChildHealthchecks, remote.ChildHealthchecks)) {
		in.ChildHealthChecks = healthCheckSet(ptr.Value(r.ChildHealthchecks))
		if in.ChildHealthChecks == nil {
			in.ChildHealthChecks = []string{}
		}
		changed = true
	}
	if r.Regions != nil && (!healthCheckSetsEqual(r.Regions, previous.Regions) ||
		!slices.Equal(healthCheckSet(*r.Regions), healthCheckSet(ptr.Value(remote.Regions)))) {
		for _, value := range healthCheckSet(*r.Regions) {
			in.Regions = append(in.Regions, types.HealthCheckRegion(value))
		}
		changed = true
	}
	if aws.ToString(r.InsufficientDataHealthStatus) !=
		aws.ToString(previous.InsufficientDataHealthStatus) ||
		(r.InsufficientDataHealthStatus != nil && aws.ToString(r.InsufficientDataHealthStatus) !=
			aws.ToString(remote.InsufficientDataHealthStatus)) {
		in.InsufficientDataHealthStatus = types.InsufficientDataHealthStatus(
			aws.ToString(r.InsufficientDataHealthStatus))
		changed = true
	}
	triggers := len(ptr.Value(r.Triggers)) > 0 && !reflect.DeepEqual(r.Triggers, previous.Triggers)
	alarmChanged := aws.ToString(r.CloudwatchAlarmName) !=
		aws.ToString(previous.CloudwatchAlarmName) ||
		aws.ToString(r.CloudwatchAlarmRegion) != aws.ToString(previous.CloudwatchAlarmRegion) ||
		(r.CloudwatchAlarmName != nil &&
			aws.ToString(r.CloudwatchAlarmName) != aws.ToString(remote.CloudwatchAlarmName)) ||
		(r.CloudwatchAlarmRegion != nil &&
			aws.ToString(r.CloudwatchAlarmRegion) != aws.ToString(remote.CloudwatchAlarmRegion))
	if alarmChanged || (triggers && aws.ToString(r.CloudwatchAlarmName) != "") {
		in.AlarmIdentifier = &types.AlarmIdentifier{Name: aws.String(aws.ToString(r.CloudwatchAlarmName)),
			Region: types.CloudWatchRegion(aws.ToString(r.CloudwatchAlarmRegion))}
		changed = true
	}
	return in, changed || triggers
}

func readHealthCheckTags(ctx context.Context, client healthCheckClient,
	id string) (map[string]string, error) {
	resp, err := client.ListTagsForResource(ctx, &route53.ListTagsForResourceInput{
		ResourceId: aws.String(id), ResourceType: types.TagResourceTypeHealthcheck,
	})
	if err != nil {
		return nil, fmt.Errorf("list tags for health check %s: %w", id, err)
	}
	if resp == nil || resp.ResourceTagSet == nil {
		return nil, fmt.Errorf("list tags for health check %s returned no tag set", id)
	}
	tags := map[string]string{}
	for _, tag := range resp.ResourceTagSet.Tags {
		if key := aws.ToString(tag.Key); !strings.HasPrefix(key, "aws:") {
			tags[key] = aws.ToString(tag.Value)
		}
	}
	return tags, nil
}

func changeHealthCheckTags(ctx context.Context, client healthCheckClient,
	id string, current, desired map[string]string) error {
	upsert, remove := tagsync.Diff(current, desired)
	if len(upsert) == 0 && len(remove) == 0 {
		return nil
	}
	_, err := client.ChangeTagsForResource(ctx, &route53.ChangeTagsForResourceInput{
		ResourceId: aws.String(id), ResourceType: types.TagResourceTypeHealthcheck,
		AddTags: zoneTags(upsert), RemoveTagKeys: remove,
	})
	if err != nil {
		return fmt.Errorf("change tags for health check %s: %w", id, err)
	}
	return nil
}

func deleteHealthCheck(ctx context.Context, client healthCheckClient, id string) error {
	_, err := client.DeleteHealthCheck(ctx,
		&route53.DeleteHealthCheckInput{HealthCheckId: aws.String(id)})
	if err != nil && !healthCheckNotFound(err) {
		return fmt.Errorf("delete health check %s: %w", id, err)
	}
	return nil
}

func healthCheckNotFound(err error) bool {
	var missing *types.NoSuchHealthCheck
	return errors.As(err, &missing)
}

func healthCheckNonempty(v *string) *string {
	if aws.ToString(v) == "" {
		return nil
	}
	return v
}

func healthCheckTrue(v *bool) *bool {
	if !aws.ToBool(v) {
		return nil
	}
	return v
}

func healthCheckNonzero(v *int) *int32 {
	if aws.ToInt(v) == 0 {
		return nil
	}
	return healthCheckInt32(v)
}

func healthCheckInt32(v *int) *int32 {
	if v == nil {
		return nil
	}
	return aws.Int32(int32(*v))
}

func healthCheckInt(v *int32) *int {
	if v == nil {
		return nil
	}
	return aws.Int(int(*v))
}

func healthCheckSet(values []string) []string {
	values = slices.Clone(values)
	slices.Sort(values)
	return slices.Compact(values)
}

func healthCheckSetsEqual(a, b *[]string) bool {
	return slices.Equal(healthCheckSet(ptr.Value(a)), healthCheckSet(ptr.Value(b)))
}

func healthCheckIPsEqual(a, b *string) bool {
	left, leftErr := netip.ParseAddr(aws.ToString(a))
	right, rightErr := netip.ParseAddr(aws.ToString(b))
	if leftErr != nil || rightErr != nil {
		return aws.ToString(a) == aws.ToString(b)
	}
	return left.Unmap() == right.Unmap()
}

func healthCheckBoolsEqual(a, b *bool) bool {
	return aws.ToBool(a) == aws.ToBool(b)
}
