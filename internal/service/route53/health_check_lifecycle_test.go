package route53

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type healthCheckFake struct {
	calls          []string
	create         *route53.CreateHealthCheckInput
	update         *route53.UpdateHealthCheckInput
	tags           *route53.ChangeTagsForResourceInput
	createOut      *route53.CreateHealthCheckOutput
	getOut         *route53.GetHealthCheckOutput
	tagsOut        *route53.ListTagsForResourceOutput
	fail           map[string]error
	cancel         context.CancelFunc
	cleanupContext context.Context
	cleanupErr     error
}

func newHealthCheckFake() *healthCheckFake {
	return &healthCheckFake{
		createOut: &route53.CreateHealthCheckOutput{
			HealthCheck: &types.HealthCheck{Id: aws.String("id")}},
		getOut: &route53.GetHealthCheckOutput{HealthCheck: &types.HealthCheck{
			Id: aws.String("id"), HealthCheckConfig: &types.HealthCheckConfig{Type: "HTTPS"}}},
		tagsOut: &route53.ListTagsForResourceOutput{ResourceTagSet: &types.ResourceTagSet{}},
		fail:    map[string]error{},
	}
}

func (f *healthCheckFake) CreateHealthCheck(_ context.Context, in *route53.CreateHealthCheckInput,
	_ ...func(*route53.Options)) (*route53.CreateHealthCheckOutput, error) {
	f.calls = append(f.calls, "create")
	f.create = in
	if f.cancel != nil {
		f.cancel()
	}
	return f.createOut, f.fail["create"]
}

func (f *healthCheckFake) GetHealthCheck(_ context.Context, in *route53.GetHealthCheckInput,
	_ ...func(*route53.Options)) (*route53.GetHealthCheckOutput, error) {
	f.calls = append(f.calls, "get:"+aws.ToString(in.HealthCheckId))
	return f.getOut, f.fail["get"]
}

func (f *healthCheckFake) UpdateHealthCheck(_ context.Context, in *route53.UpdateHealthCheckInput,
	_ ...func(*route53.Options)) (*route53.UpdateHealthCheckOutput, error) {
	f.calls = append(f.calls, "update:"+aws.ToString(in.HealthCheckId))
	f.update = in
	return &route53.UpdateHealthCheckOutput{}, f.fail["update"]
}

func (f *healthCheckFake) DeleteHealthCheck(ctx context.Context, in *route53.DeleteHealthCheckInput,
	_ ...func(*route53.Options)) (*route53.DeleteHealthCheckOutput, error) {
	f.calls = append(f.calls, "delete:"+aws.ToString(in.HealthCheckId))
	f.cleanupContext = ctx
	f.cleanupErr = ctx.Err()
	return &route53.DeleteHealthCheckOutput{}, f.fail["delete"]
}

func (f *healthCheckFake) ListTagsForResource(_ context.Context,
	in *route53.ListTagsForResourceInput,
	_ ...func(*route53.Options)) (*route53.ListTagsForResourceOutput, error) {
	f.calls = append(f.calls, "tags:"+string(in.ResourceType)+":"+aws.ToString(in.ResourceId))
	return f.tagsOut, f.fail["tags"]
}

func (f *healthCheckFake) ChangeTagsForResource(_ context.Context,
	in *route53.ChangeTagsForResourceInput,
	_ ...func(*route53.Options)) (*route53.ChangeTagsForResourceOutput, error) {
	f.calls = append(f.calls, "change-tags:"+aws.ToString(in.ResourceId))
	f.tags = in
	return &route53.ChangeTagsForResourceOutput{}, f.fail["change-tags"]
}

func TestHealthCheckCreateAndRead(t *testing.T) {
	f := newHealthCheckFake()
	f.getOut.HealthCheck.HealthCheckConfig = &types.HealthCheckConfig{
		Type: "HTTPS", HealthThreshold: aws.Int32(0), ChildHealthChecks: []string{"b", "a", "a"},
		AlarmIdentifier: &types.AlarmIdentifier{Name: aws.String("alarm"), Region: "us-east-1"},
		Disabled:        aws.Bool(false), MeasureLatency: aws.Bool(true), EnableSNI: aws.Bool(true),
		FailureThreshold: aws.Int32(3), FullyQualifiedDomainName: aws.String("example.org"),
		ResourcePath: aws.String("/?x=1&y=2"), SearchString: aws.String("ok"), Inverted: aws.Bool(false),
		IPAddress: aws.String("2001:db8::1"), Port: aws.Int32(443), RequestInterval: aws.Int32(30),
		RoutingControlArn: aws.String("arn:aws:any:::r"), InsufficientDataHealthStatus: "Healthy",
		Regions: []types.HealthCheckRegion{"us-west-1", "us-east-1", "us-west-2"},
	}
	f.tagsOut.ResourceTagSet.Tags = zoneTags(map[string]string{"env": "test", "aws:ignore": "x"})
	r := HealthCheckResource{Type: "HTTPS", ReferenceName: aws.String(strings.Repeat("a", 27)),
		Tags: new(map[string]string{"env": "test", "aws:ignore": "x"})}
	out, err := r.createHealthCheck(t.Context(), f, "us-gov-west-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"create", "change-tags:id", "get:id", "tags:healthcheck:id"}, f.calls)
	assert.Equal(t, &route53.ChangeTagsForResourceInput{ResourceId: aws.String("id"),
		ResourceType: "healthcheck", AddTags: zoneTags(map[string]string{"env": "test"})}, f.tags)
	assert.Equal(t, &HealthCheckResourceOutput{
		HealthCheckId: "id", ARN: "arn:aws-us-gov:route53:::healthcheck/id", Type: "HTTPS",
		HealthThreshold: aws.Int(0), ChildHealthChecks: []string{"a", "b"},
		AlarmIdentifier: &HealthCheckAlarmIdentifier{Name: aws.String("alarm"), Region: "us-east-1"},
		Disabled:        aws.Bool(false), MeasureLatency: aws.Bool(true), EnableSNI: aws.Bool(true),
		FailureThreshold: aws.Int(3), FullyQualifiedDomainName: aws.String("example.org"),
		ResourcePath: aws.String("/?x=1&y=2"),
		SearchString: aws.String("ok"), Inverted: aws.Bool(false),
		IPAddress: aws.String("2001:db8::1"),
		Port:      aws.Int(443), RequestInterval: aws.Int(30),
		RoutingControlArn:            aws.String("arn:aws:any:::r"),
		InsufficientDataHealthStatus: "Healthy",
		Regions:                      []string{"us-east-1", "us-west-1", "us-west-2"},
		Tags:                         map[string]string{"env": "test"},
	}, out)
	first := aws.ToString(f.create.CallerReference)
	assert.True(t, strings.HasPrefix(first, strings.Repeat("a", 27)+"-"))
	assert.LessOrEqual(t, len(first), 64)
	_, err = r.createHealthCheck(t.Context(), f, "us-east-1")
	require.NoError(t, err)
	assert.NotEqual(t, first, aws.ToString(f.create.CallerReference))
}

func TestHealthCheckReadDeleteErrors(t *testing.T) {
	sentinel := errors.New("denied")
	for _, tt := range []struct {
		name    string
		out     *route53.GetHealthCheckOutput
		failure error
		want    error
	}{
		{"absent", nil, &types.NoSuchHealthCheck{}, runtime.ErrNotFound},
		{"permission", nil, sentinel, sentinel},
		{"cancelled", nil, context.Canceled, context.Canceled},
		{"nil response", nil, nil, nil},
		{"nil object", &route53.GetHealthCheckOutput{}, nil, nil},
		{"nil config", &route53.GetHealthCheckOutput{HealthCheck: &types.HealthCheck{}}, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newHealthCheckFake()
			f.getOut, f.fail["get"] = tt.out, tt.failure
			_, err := readHealthCheck(t.Context(), f, "id", "us-east-1")
			require.Error(t, err)
			if tt.want != nil {
				assert.ErrorIs(t, err, tt.want)
			} else {
				assert.NotErrorIs(t, err, runtime.ErrNotFound)
			}
			assert.Equal(t, []string{"get:id"}, f.calls)
		})
	}
	for _, failure := range []error{nil, &types.NoSuchHealthCheck{}, sentinel, context.Canceled} {
		f := newHealthCheckFake()
		f.fail["delete"] = failure
		err := deleteHealthCheck(t.Context(), f, "id")
		if failure == nil || healthCheckNotFound(failure) {
			require.NoError(t, err)
		} else {
			assert.ErrorIs(t, err, failure)
			assert.ErrorContains(t, err, "delete health check id")
		}
	}
}

func TestHealthCheckAcceptedCreateCleanup(t *testing.T) {
	sentinel, cleanupFailure := errors.New("follow-up failed"), errors.New("cleanup failed")
	for _, operation := range []string{"change-tags", "get", "tags"} {
		t.Run(operation, func(t *testing.T) {
			f := newHealthCheckFake()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.cancel = cancel
			f.fail[operation], f.fail["delete"] = sentinel, cleanupFailure
			r := HealthCheckResource{Type: "HTTPS", Tags: new(map[string]string{"a": "b"})}
			out, err := r.createHealthCheck(ctx, f, "us-east-1")
			assert.Nil(t, out)
			assert.ErrorIs(t, err, sentinel)
			assert.ErrorIs(t, err, cleanupFailure)
			assert.Equal(t, "delete:id", f.calls[len(f.calls)-1])
			require.NotNil(t, f.cleanupContext)
			assert.NoError(t, f.cleanupErr)
			deadline, ok := f.cleanupContext.Deadline()
			assert.True(t, ok)
			assert.WithinDuration(t, time.Now().Add(2*time.Minute), deadline, time.Second)
			// The cleanup callback observes cancellation separately from the parent context.
			assert.ErrorIs(t, ctx.Err(), context.Canceled)
		})
	}
	for _, out := range []*route53.CreateHealthCheckOutput{nil, {},
		{HealthCheck: &types.HealthCheck{}}, {HealthCheck: &types.HealthCheck{Id: aws.String("")}},
		{HealthCheck: &types.HealthCheck{Id: aws.String(strings.Repeat("x", 65))}}} {
		f := newHealthCheckFake()
		f.createOut = out
		_, err := (&HealthCheckResource{Type: "HTTPS"}).createHealthCheck(t.Context(), f, "us-east-1")
		require.ErrorContains(t, err, "no valid health-check-id")
		assert.Equal(t, []string{"create"}, f.calls)
	}
}

func TestHealthCheckSparseUpdates(t *testing.T) {
	old := HealthCheckResource{Type: "HTTPS", Fqdn: aws.String("old"),
		ResourcePath: aws.String("/old"),
		SearchString: aws.String("old"), IpAddress: aws.String("192.0.2.1"), Port: aws.Int(80),
		ChildHealthThreshold: aws.Int(2), ChildHealthchecks: new([]string{"a", "b"}),
		CloudwatchAlarmName: aws.String("alarm"), CloudwatchAlarmRegion: aws.String("us-east-1"),
		InsufficientDataHealthStatus: aws.String("Healthy"),
		Disabled:                     aws.Bool(true), InvertHealthcheck: aws.Bool(true),
		EnableSni:        aws.Bool(true),
		FailureThreshold: aws.Int(3), Regions: new([]string{"us-east-1", "us-west-1", "us-west-2"}),
	}
	out := &HealthCheckResourceOutput{HealthCheckId: "id", EnableSNI: aws.Bool(true),
		FailureThreshold: aws.Int(3), Regions: []string{"us-east-1", "us-west-1", "us-west-2"}}
	desired := HealthCheckResource{Type: "HTTPS", EnableSni: aws.Bool(false),
		FailureThreshold: aws.Int(4)}
	got, changed := desired.healthCheckUpdate("id", old, out)
	assert.True(t, changed)
	assert.Equal(t, &route53.UpdateHealthCheckInput{HealthCheckId: aws.String("id"),
		FullyQualifiedDomainName: aws.String(""), ResourcePath: aws.String(""),
		SearchString: aws.String(""),
		IPAddress:    aws.String(""), Port: aws.Int32(0), HealthThreshold: aws.Int32(0),
		ChildHealthChecks: []string{}, Disabled: aws.Bool(false), Inverted: aws.Bool(false),
		EnableSNI: aws.Bool(false), FailureThreshold: aws.Int32(4),
		AlarmIdentifier: &types.AlarmIdentifier{Name: aws.String("")},
	}, got)
	desired = HealthCheckResource{Type: "HTTPS"}
	previous := HealthCheckResource{Type: "HTTPS", EnableSni: aws.Bool(true),
		FailureThreshold: aws.Int(3), Regions: new(out.Regions)}
	got, changed = desired.healthCheckUpdate("id", previous, out)
	assert.False(t, changed)
	assert.Equal(t, &route53.UpdateHealthCheckInput{HealthCheckId: aws.String("id")}, got)
}

func TestHealthCheckTriggersAndTags(t *testing.T) {
	for _, tt := range []struct {
		name              string
		desired, previous *map[string]string
		alarm             bool
		want              bool
	}{
		{"add", new(map[string]string{"refresh": "1"}), nil, true, true},
		{"change", new(map[string]string{"refresh": "2"}),
			new(map[string]string{"refresh": "1"}), true, true},
		{"without alarm", new(map[string]string{"refresh": "1"}), nil, false, true},
		{"remove", nil, new(map[string]string{"refresh": "1"}), true, false},
		{"same", new(map[string]string{"refresh": "1"}),
			new(map[string]string{"refresh": "1"}), true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := HealthCheckResource{Triggers: tt.desired}
			previous := HealthCheckResource{Triggers: tt.previous}
			out := &HealthCheckResourceOutput{}
			if tt.alarm {
				r.CloudwatchAlarmName, r.CloudwatchAlarmRegion = aws.String("alarm"), aws.String("us-west-2")
				previous.CloudwatchAlarmName, previous.CloudwatchAlarmRegion =
					r.CloudwatchAlarmName, r.CloudwatchAlarmRegion
				out.AlarmIdentifier = &HealthCheckAlarmIdentifier{
					Name: r.CloudwatchAlarmName, Region: aws.ToString(r.CloudwatchAlarmRegion),
				}
			}
			in, changed := r.healthCheckUpdate("id", previous, out)
			assert.Equal(t, tt.want, changed)
			if tt.want && tt.alarm {
				assert.Equal(t, &types.AlarmIdentifier{Name: aws.String("alarm"), Region: "us-west-2"},
					in.AlarmIdentifier)
			} else {
				assert.Nil(t, in.AlarmIdentifier)
			}
		})
	}
	f := newHealthCheckFake()
	r := HealthCheckResource{Type: "HTTPS", Tags: new(map[string]string{"a": "new", "aws:x": "skip"})}
	prior := runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg]{
		Inputs: r, Outputs: &HealthCheckResourceOutput{HealthCheckId: "id", Tags: map[string]string{
			"a": "old", "remove": "yes", "aws:x": "protected"}},
	}
	_, err := r.updateHealthCheck(t.Context(), f, "us-east-1", prior)
	require.NoError(t, err)
	assert.Equal(t, []string{"change-tags:id", "get:id", "tags:healthcheck:id"}, f.calls)
	assert.Equal(t, &route53.ChangeTagsForResourceInput{ResourceId: aws.String("id"),
		ResourceType: "healthcheck", AddTags: zoneTags(map[string]string{"a": "new"}),
		RemoveTagKeys: []string{"remove"}}, f.tags)
	f = newHealthCheckFake()
	prior.Observed = &HealthCheckResourceOutput{HealthCheckId: "id",
		FullyQualifiedDomainName: aws.String("drift"),
		Tags:                     map[string]string{"a": "drift"}}
	r.Fqdn = aws.String("wanted")
	prior.Inputs = r
	_, err = r.updateHealthCheck(t.Context(), f, "us-east-1", prior)
	require.NoError(t, err)
	assert.Equal(t, []string{"change-tags:id", "update:id", "get:id", "tags:healthcheck:id"}, f.calls)
	assert.Equal(t, &route53.UpdateHealthCheckInput{HealthCheckId: aws.String("id"),
		FullyQualifiedDomainName: aws.String("wanted")}, f.update)
}

func TestHealthCheckARNPreparation(t *testing.T) {
	for _, value := range []string{"", "arn:aws:any:::thing", "arn:aws-cn::cn-north-1:aws:thing",
		"arn:aws-us-gov:service:us-gov-west-1:123456789012:thing",
		"arn:aws:service::cw1234567890:thing", "arn:aws:service::aws-marketplace:thing"} {
		_, err := (&HealthCheckResource{RoutingControlArn: aws.String(value)}).prepareHealthCheck()
		require.NoError(t, err, value)
	}
	for _, value := range []string{"x", "arn:foo:any:::r", "arn:aws:any:bad::r",
		"arn:aws:any::123:r", "arn:aws:any:::"} {
		f := newHealthCheckFake()
		r := HealthCheckResource{RoutingControlArn: aws.String(value)}
		_, err := r.createHealthCheck(t.Context(), f, "us-east-1")
		require.ErrorContains(t, err, "routing-control-arn must be a valid ARN")
		assert.Empty(t, f.calls)
	}
}

func TestHealthCheckOperationFailures(t *testing.T) {
	sentinel := errors.New("denied")
	f := newHealthCheckFake()
	f.fail["create"] = sentinel
	r := HealthCheckResource{Type: "HTTPS"}
	_, err := r.createHealthCheck(t.Context(), f, "us-east-1")
	assert.ErrorIs(t, err, sentinel)
	assert.Equal(t, []string{"create"}, f.calls)
	for _, operation := range []string{"change-tags", "update"} {
		f = newHealthCheckFake()
		f.fail[operation] = sentinel
		r.Fqdn = aws.String("new")
		r.Tags = new(map[string]string{"env": "new"})
		_, err = r.updateHealthCheck(t.Context(), f, "us-east-1",
			runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg]{
				Outputs: &HealthCheckResourceOutput{HealthCheckId: "id"},
			})
		assert.ErrorIs(t, err, sentinel)
		if operation == "change-tags" {
			assert.Equal(t, []string{"change-tags:id"}, f.calls)
		} else {
			assert.Equal(t, []string{"change-tags:id", "update:id"}, f.calls)
		}
	}
	for _, output := range []*route53.ListTagsForResourceOutput{nil, {}} {
		f = newHealthCheckFake()
		f.tagsOut = output
		_, err := readHealthCheck(t.Context(), f, "id", "us-east-1")
		assert.ErrorContains(t, err, "returned no tag set")
	}
	f = newHealthCheckFake()
	f.fail["tags"] = sentinel
	_, err = readHealthCheck(t.Context(), f, "id", "us-east-1")
	assert.ErrorIs(t, err, sentinel)
	assert.ErrorContains(t, err, "list tags for health check id")
}

func TestHealthCheckTriggersRemovedThenUnrelatedUpdate(t *testing.T) {
	r := HealthCheckResource{Fqdn: aws.String("new"), CloudwatchAlarmName: aws.String("alarm"),
		CloudwatchAlarmRegion: aws.String("us-east-1")}
	previous := r
	previous.Fqdn = aws.String("old")
	previous.Triggers = new(map[string]string{"refresh": "old"})
	out := &HealthCheckResourceOutput{FullyQualifiedDomainName: previous.Fqdn,
		AlarmIdentifier: &HealthCheckAlarmIdentifier{
			Name: r.CloudwatchAlarmName, Region: aws.ToString(r.CloudwatchAlarmRegion)}}
	in, changed := r.healthCheckUpdate("id", previous, out)
	assert.True(t, changed)
	assert.Equal(t, &route53.UpdateHealthCheckInput{HealthCheckId: aws.String("id"),
		FullyQualifiedDomainName: aws.String("new")}, in)
}

func TestHealthCheckMutableFieldRequests(t *testing.T) {
	cases := []struct {
		name              string
		previous, desired HealthCheckResource
		observed          HealthCheckResourceOutput
		want              route53.UpdateHealthCheckInput
	}{
		{name: "status removal", previous: HealthCheckResource{
			InsufficientDataHealthStatus: aws.String("Healthy")},
			want: route53.UpdateHealthCheckInput{}},
		{name: "regions", desired: HealthCheckResource{
			Regions: new([]string{"us-west-2", "us-east-1", "us-west-1"})},
			want: route53.UpdateHealthCheckInput{Regions: []types.HealthCheckRegion{
				"us-east-1", "us-west-1", "us-west-2"}}},
		{name: "threshold", desired: HealthCheckResource{ChildHealthThreshold: aws.Int(0)},
			want: route53.UpdateHealthCheckInput{HealthThreshold: aws.Int32(0)}},
		{name: "failure threshold", desired: HealthCheckResource{FailureThreshold: aws.Int(5)},
			want: route53.UpdateHealthCheckInput{FailureThreshold: aws.Int32(5)}},
		{name: "alarm region", previous: HealthCheckResource{
			CloudwatchAlarmName: aws.String("alarm"), CloudwatchAlarmRegion: aws.String("us-east-1")},
			desired: HealthCheckResource{CloudwatchAlarmName: aws.String("alarm"),
				CloudwatchAlarmRegion: aws.String("us-west-2")},
			want: route53.UpdateHealthCheckInput{AlarmIdentifier: &types.AlarmIdentifier{
				Name: aws.String("alarm"), Region: "us-west-2"}}},
		{name: "child set", desired: HealthCheckResource{ChildHealthchecks: new([]string{"b", "a"})},
			want: route53.UpdateHealthCheckInput{ChildHealthChecks: []string{"a", "b"}}},
		{name: "false sni", previous: HealthCheckResource{EnableSni: aws.Bool(true)},
			desired: HealthCheckResource{EnableSni: aws.Bool(false)},
			want:    route53.UpdateHealthCheckInput{EnableSNI: aws.Bool(false)}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			in, changed := tt.desired.healthCheckUpdate("id", tt.previous, &tt.observed)
			assert.True(t, changed)
			tt.want.HealthCheckId = aws.String("id")
			assert.Equal(t, &tt.want, in)
		})
	}
}

func TestHealthCheckSDKObservationReconciliation(t *testing.T) {
	desired := HealthCheckResource{Type: "CALCULATED", Fqdn: aws.String("wanted.example.org"),
		ChildHealthThreshold: aws.Int(2), ChildHealthchecks: new([]string{"child-a", "child-b"}),
		InvertHealthcheck: aws.Bool(false), CloudwatchAlarmName: aws.String("wanted-alarm"),
		CloudwatchAlarmRegion: aws.String("us-east-1")}
	config := &types.HealthCheckConfig{Type: "CALCULATED",
		FullyQualifiedDomainName: desired.Fqdn, HealthThreshold: aws.Int32(2),
		ChildHealthChecks: []string{"child-a", "child-b"}, Inverted: aws.Bool(false),
		AlarmIdentifier: &types.AlarmIdentifier{Name: desired.CloudwatchAlarmName, Region: "us-east-1"}}
	cases := []struct {
		name   string
		mutate func(*HealthCheckResourceOutput)
		want   route53.UpdateHealthCheckInput
	}{
		{"fqdn", func(out *HealthCheckResourceOutput) {
			out.FullyQualifiedDomainName = aws.String("drift.example.org")
		}, route53.UpdateHealthCheckInput{FullyQualifiedDomainName: desired.Fqdn}},
		{"threshold", func(out *HealthCheckResourceOutput) { out.HealthThreshold = aws.Int(3) },
			route53.UpdateHealthCheckInput{HealthThreshold: aws.Int32(2)}},
		{"children", func(out *HealthCheckResourceOutput) { out.ChildHealthChecks = []string{"drift"} },
			route53.UpdateHealthCheckInput{ChildHealthChecks: []string{"child-a", "child-b"}}},
		{"inverted", func(out *HealthCheckResourceOutput) { out.Inverted = aws.Bool(true) },
			route53.UpdateHealthCheckInput{Inverted: aws.Bool(false)}},
		{"alarm name", func(out *HealthCheckResourceOutput) {
			out.AlarmIdentifier = &HealthCheckAlarmIdentifier{
				Name: aws.String("drift-alarm"), Region: "us-east-1"}
		}, route53.UpdateHealthCheckInput{AlarmIdentifier: &types.AlarmIdentifier{
			Name: desired.CloudwatchAlarmName, Region: "us-east-1"}}},
		{"alarm region", func(out *HealthCheckResourceOutput) {
			out.AlarmIdentifier = &HealthCheckAlarmIdentifier{
				Name: desired.CloudwatchAlarmName, Region: "us-west-2"}
		}, route53.UpdateHealthCheckInput{AlarmIdentifier: &types.AlarmIdentifier{
			Name: desired.CloudwatchAlarmName, Region: "us-east-1"}}},
		{"missing alarm", func(out *HealthCheckResourceOutput) { out.AlarmIdentifier = nil },
			route53.UpdateHealthCheckInput{AlarmIdentifier: &types.AlarmIdentifier{
				Name: desired.CloudwatchAlarmName, Region: "us-east-1"}}},
	}
	for _, path := range []string{"observed", "saved-output"} {
		for _, tt := range cases {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				f := newHealthCheckFake()
				f.getOut.HealthCheck.HealthCheckConfig = config
				settled, err := readHealthCheck(t.Context(), f, "id", "us-east-1")
				require.NoError(t, err)
				f.calls = nil
				drift := *settled
				tt.mutate(&drift)
				prior := runtime.Prior[HealthCheckResource, *HealthCheckResourceOutput, *awsCfg]{
					Inputs: desired, Outputs: settled, Observed: &drift,
				}
				if path == "saved-output" {
					prior.Outputs, prior.Observed = &drift, nil
				}
				got, err := desired.updateHealthCheck(t.Context(), f, "us-east-1", prior)
				require.NoError(t, err)
				want := tt.want
				want.HealthCheckId = aws.String("id")
				assert.Equal(t, &want, f.update)
				assert.Equal(t, []string{"update:id", "get:id", "tags:healthcheck:id"}, f.calls)
				assert.Equal(t, settled, got)
				_, changed := desired.healthCheckUpdate("id", desired, got)
				assert.False(t, changed)
			})
		}
	}
}
