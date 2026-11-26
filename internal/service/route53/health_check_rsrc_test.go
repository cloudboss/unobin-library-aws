package route53

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHealthCheckPrepare(t *testing.T) {
	tests := []struct {
		name  string
		input HealthCheckResource
		want  types.HealthCheckConfig
	}{
		{"omission", HealthCheckResource{Type: "HTTPS", EnableSni: aws.Bool(false)},
			types.HealthCheckConfig{Type: types.HealthCheckTypeHttps}},
		{"calculated zero", HealthCheckResource{Type: "CALCULATED",
			ChildHealthThreshold: aws.Int(0), MeasureLatency: aws.Bool(true),
			ChildHealthchecks: new([]string{"b", "a", "b"})},
			types.HealthCheckConfig{Type: types.HealthCheckTypeCalculated,
				HealthThreshold: aws.Int32(0), ChildHealthChecks: []string{"a", "b"}}},
		{"empty alarm", HealthCheckResource{Type: "CLOUDWATCH_METRIC", MeasureLatency: aws.Bool(true)},
			types.HealthCheckConfig{Type: types.HealthCheckTypeCloudwatchMetric,
				AlarmIdentifier: &types.AlarmIdentifier{}}},
		{"alarm", HealthCheckResource{Type: "CLOUDWATCH_METRIC",
			CloudwatchAlarmName: aws.String("alarm"), CloudwatchAlarmRegion: aws.String("us-east-1"),
			InsufficientDataHealthStatus: aws.String("Healthy")},
			types.HealthCheckConfig{Type: types.HealthCheckTypeCloudwatchMetric,
				AlarmIdentifier: &types.AlarmIdentifier{Name: aws.String("alarm"),
					Region: types.CloudWatchRegionUsEast1},
				InsufficientDataHealthStatus: types.InsufficientDataHealthStatusHealthy}},
		{"recovery", HealthCheckResource{Type: "RECOVERY_CONTROL", MeasureLatency: aws.Bool(true),
			RoutingControlArn: aws.String("arn:aws:any:::resource")},
			types.HealthCheckConfig{Type: types.HealthCheckTypeRecoveryControl,
				MeasureLatency: aws.Bool(true), RoutingControlArn: aws.String("arn:aws:any:::resource")}},
		{"ordinary", HealthCheckResource{Type: "HTTPS_STR_MATCH", MeasureLatency: aws.Bool(true),
			Port: aws.Int(443), Fqdn: aws.String("a.example"), IpAddress: aws.String("192.0.2.1"),
			ResourcePath: aws.String("/ready?x=1&y=two"), SearchString: aws.String("ok"),
			Disabled: aws.Bool(true), InvertHealthcheck: aws.Bool(true), EnableSni: aws.Bool(true),
			FailureThreshold: aws.Int(3), RequestInterval: aws.Int(30),
			Regions: new([]string{"us-west-2", "us-east-1", "us-west-1"})},
			types.HealthCheckConfig{Type: types.HealthCheckTypeHttpsStrMatch,
				Port: aws.Int32(443), FullyQualifiedDomainName: aws.String("a.example"),
				IPAddress: aws.String("192.0.2.1"), ResourcePath: aws.String("/ready?x=1&y=two"),
				SearchString: aws.String("ok"), Disabled: aws.Bool(true), Inverted: aws.Bool(true),
				EnableSNI: aws.Bool(true), MeasureLatency: aws.Bool(true), FailureThreshold: aws.Int32(3),
				RequestInterval: aws.Int32(30), Regions: []types.HealthCheckRegion{
					types.HealthCheckRegionUsEast1, types.HealthCheckRegionUsWest1,
					types.HealthCheckRegionUsWest2}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.input.prepareHealthCheck()
			require.NoError(t, err)
			assert.Equal(t, &tt.want, got)
		})
	}
}

func TestHealthCheckIPMappedEquality(t *testing.T) {
	assert.True(t, healthCheckIPsEqual(aws.String("192.0.2.1"), aws.String("::ffff:192.0.2.1")))
}

func TestHealthCheckUpdateExplicitZero(t *testing.T) {
	r := HealthCheckResource{ChildHealthThreshold: aws.Int(0)}
	got, changed := r.healthCheckUpdate("id", HealthCheckResource{}, &HealthCheckResourceOutput{})
	assert.True(t, changed)
	assert.Equal(t, aws.Int32(0), got.HealthThreshold)
}

func TestHealthCheckDefaultFalseDrift(t *testing.T) {
	r := HealthCheckResource{}
	in, changed := r.healthCheckUpdate("id", HealthCheckResource{}, &HealthCheckResourceOutput{
		Disabled: aws.Bool(true), Inverted: aws.Bool(true),
	})
	assert.True(t, changed)
	assert.Equal(t, aws.Bool(false), in.Disabled)
	assert.Equal(t, aws.Bool(false), in.Inverted)
}
