package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
)

const alarmName = "unobin-it-hc-alarm"

func main() {
	if err := verify(context.Background(), os.Getenv("VERIFY_PHASE")); err != nil {
		log.Fatal(err)
	}
}

func verify(ctx context.Context, phase string) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	client := route53.NewFromConfig(cfg)
	found := map[string]types.HealthCheck{}
	in := &route53.ListHealthChecksInput{}
	for {
		page, err := client.ListHealthChecks(ctx, in)
		if err != nil {
			return err
		}
		for _, item := range page.HealthChecks {
			for _, role := range []string{"child", "parent", "metric"} {
				if strings.HasPrefix(aws.ToString(item.CallerReference), "unobin-it-hc-"+role+"-") {
					if _, exists := found[role]; exists {
						return fmt.Errorf("duplicate %s health check", role)
					}
					found[role] = item
				}
			}
		}
		if !page.IsTruncated {
			break
		}
		in.Marker = page.NextMarker
	}
	alarm, err := cloudwatch.NewFromConfig(cfg).DescribeAlarms(ctx,
		&cloudwatch.DescribeAlarmsInput{AlarmNames: []string{alarmName}})
	if err != nil {
		return err
	}
	if phase == "destroyed" {
		if len(found) != 0 || len(alarm.MetricAlarms) != 0 {
			return fmt.Errorf("resources remain: health checks %+v, alarms %+v", found, alarm.MetricAlarms)
		}
		return nil
	}
	if phase != "applied" && phase != "updated" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	if len(alarm.MetricAlarms) != 1 || aws.ToString(alarm.MetricAlarms[0].AlarmName) != alarmName {
		return errors.New("managed alarm prerequisite is missing")
	}
	if len(found) != 3 {
		return fmt.Errorf("missing managed health checks: %+v", found)
	}
	path, disabled, threshold, status := "/initial?a=1&b=two", false, int32(1), "Healthy"
	tags := map[string]string{"env": "initial", "remove": "yes"}
	if phase == "updated" {
		path, disabled, threshold, status = "/updated?a=2&b=three", true, 0, "LastKnownStatus"
		tags = map[string]string{"env": "updated", "added": "yes"}
	}
	for role, item := range found {
		response, err := client.GetHealthCheck(ctx,
			&route53.GetHealthCheckInput{HealthCheckId: item.Id})
		if err != nil {
			return err
		}
		if response == nil || response.HealthCheck == nil ||
			response.HealthCheck.HealthCheckConfig == nil {
			return fmt.Errorf("missing %s config", role)
		}
		c := response.HealthCheck.HealthCheckConfig
		switch role {
		case "child":
			if c.Type != "HTTPS" || aws.ToString(c.FullyQualifiedDomainName) != "example.org" ||
				aws.ToString(c.ResourcePath) != path || aws.ToBool(c.Disabled) != disabled ||
				aws.ToInt32(c.FailureThreshold) != 3 || aws.ToInt32(c.Port) != 443 ||
				aws.ToInt32(c.RequestInterval) != 30 {
				return fmt.Errorf("unexpected child config: %+v", c)
			}
		case "parent":
			child := found["child"]
			if c.Type != "CALCULATED" || c.HealthThreshold == nil || *c.HealthThreshold != threshold ||
				!reflect.DeepEqual(c.ChildHealthChecks, []string{aws.ToString(child.Id)}) {
				return fmt.Errorf("unexpected parent config: %+v", c)
			}
		case "metric":
			if c.Type != "CLOUDWATCH_METRIC" || c.AlarmIdentifier == nil ||
				aws.ToString(c.AlarmIdentifier.Name) != alarmName || c.AlarmIdentifier.Region != "us-east-1" ||
				string(c.InsufficientDataHealthStatus) != status {
				return fmt.Errorf("unexpected metric config: %+v", c)
			}
		}
		responseTags, err := client.ListTagsForResource(ctx, &route53.ListTagsForResourceInput{
			ResourceId: item.Id, ResourceType: types.TagResourceTypeHealthcheck,
		})
		if err != nil {
			return err
		}
		if responseTags == nil || responseTags.ResourceTagSet == nil {
			return fmt.Errorf("missing %s tags", role)
		}
		actual := map[string]string{}
		for _, tag := range responseTags.ResourceTagSet.Tags {
			key := aws.ToString(tag.Key)
			if !strings.HasPrefix(key, "aws:") {
				actual[key] = aws.ToString(tag.Value)
			}
		}
		if !maps.Equal(actual, tags) {
			return fmt.Errorf("unexpected %s tags: %+v", role, actual)
		}
	}
	return nil
}
