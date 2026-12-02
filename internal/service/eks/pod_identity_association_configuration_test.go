package eks

import (
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPodIdentityConfigurationCreatePreflight(t *testing.T) {
	res := PodIdentityAssociationResource{ClusterName: "prior", RoleARN: podRole,
		WorkloadIdentityConfig: podWorkload(nil, nil, nil)}
	_, err := res.createPodIdentity(t.Context(), podHTTPClient(t), newFakeClusterClock(),
		func() (string, error) { t.Fatal("unexpected token generation"); return "", nil })
	require.ErrorContains(t, err, "enabled is required on create")
}

func TestPodIdentityConfigurationCreateAndRead(t *testing.T) {
	for _, config := range []map[string]any{
		nil,
		{"enabled": false},
		{"enabled": true, "providerArn": podProvider, "templateArn": podTemplate},
	} {
		t.Run(podReply(t, config), func(t *testing.T) {
			body := map[string]any{"namespace": "ns", "serviceAccount": "account",
				"roleArn": podRole, "disableSessionTags": true, "clientRequestToken": "config",
				"policy": podPolicy}
			response := map[string]any{"associationId": podID, "associationArn": podARN,
				"clusterName": "prior", "namespace": "ns", "serviceAccount": "account",
				"roleArn": podRole, "disableSessionTags": true, "policy": podPolicy}
			res := PodIdentityAssociationResource{ClusterName: "prior", Namespace: "ns",
				ServiceAccount: "account", RoleARN: podRole, DisableSessionTags: aws.Bool(true),
				Policy: aws.String(podPolicy)}
			if config != nil {
				body["workloadIdentityConfig"], response["workloadIdentityConfig"] = config, config
				res.WorkloadIdentityConfig = podWorkload(aws.Bool(config["enabled"].(bool)), nil, nil)
				if config["providerArn"] != nil {
					res.TargetRoleARN = aws.String("")
					res.WorkloadIdentityConfig.ProviderARN = aws.String(podProvider)
					res.WorkloadIdentityConfig.TemplateARN = aws.String(podTemplate)
				}
			}
			client := podHTTPClient(t,
				podHTTPCall{method: "POST", path: podCollection, body: body, status: 400,
					result: `{"__type":"InvalidParameterException","message":"` +
						propagationMessage + `"}`},
				podHTTPCall{method: "POST", path: podCollection, body: body,
					result: podReply(t, response)},
				podHTTPCall{method: "GET", path: podPath, result: podReply(t, response)})
			tokens := 0
			created, err := res.createPodIdentity(t.Context(), client, newFakeClusterClock(),
				func() (string, error) { tokens++; return "config", nil })
			require.NoError(t, err)
			assert.Equal(t, 1, tokens)
			read, err := readPodIdentity(t.Context(), client, podIdentityKey{"prior", podID})
			require.NoError(t, err)
			want := podPrior().Outputs
			want.DisableSessionTags, want.Policy = true, res.Policy
			want.WorkloadIdentityConfig = res.WorkloadIdentityConfig
			assert.Equal(t, want, created)
			assert.Equal(t, want, read)
		})
	}
}

func TestPodIdentityPolicyUpdateRetryAndErrors(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			prior := podPrior()
			prior.Outputs.DisableSessionTags = true
			res := PodIdentityAssociationResource{RoleARN: podRole, Policy: aws.String(podPolicy),
				DisableSessionTags: aws.Bool(true)}
			body := map[string]any{"roleArn": podRole, "policy": podPolicy,
				"disableSessionTags": true, "clientRequestToken": "policy-token"}
			message := propagationMessage
			if fail {
				message = "policy permission denied"
			}
			calls := []podHTTPCall{{method: "POST", path: podPath, body: body, status: 400,
				result: `{"__type":"InvalidParameterException","message":"` + message + `"}`}}
			if !fail {
				calls = append(calls, podHTTPCall{method: "POST", path: podPath, body: body,
					result: podReply(t, map[string]any{"roleArn": podRole,
						"disableSessionTags": true, "policy": podPolicy})})
			}
			tokens := 0
			clock := newFakeClusterClock()
			got, err := res.updatePodIdentity(t.Context(), podHTTPClient(t, calls...), prior,
				clock, func() (string, error) { tokens++; return "policy-token", nil })
			assert.Equal(t, 1, tokens)
			if fail {
				var invalid *ekstypes.InvalidParameterException
				require.ErrorAs(t, err, &invalid)
				assert.Equal(t, message, invalid.ErrorMessage())
				assert.Empty(t, clock.sleeps)
				assert.Nil(t, got)
			} else {
				require.NoError(t, err)
				assert.Equal(t, []time.Duration{500 * time.Millisecond}, clock.sleeps)
				assert.Equal(t, res.Policy, got.Policy)
			}
		})
	}
}

func TestPodIdentityOldOutputsRefreshFailuresBeforeMutation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		reply  string
		want   error
	}{
		{"absent", 404, `{"__type":"ResourceNotFoundException","message":"gone"}`,
			runtime.ErrNotFound},
		{"describe failed", 400, `{"__type":"InvalidParameterException","message":"bad key"}`,
			nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tags := map[string]string{"change": "after"}
			res := PodIdentityAssociationResource{RoleARN: podRole, Tags: &tags,
				WorkloadIdentityConfig: podWorkload(aws.Bool(true), nil, nil)}
			client := podHTTPClient(t, podHTTPCall{method: "GET", path: podPath,
				status: tc.status, result: tc.reply})
			_, err := res.updatePodIdentity(t.Context(), client, podPrior(), newFakeClusterClock(),
				func() (string, error) { t.Fatal("unexpected token generation"); return "", nil })
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			} else {
				var invalid *ekstypes.InvalidParameterException
				require.ErrorAs(t, err, &invalid)
			}
		})
	}
}

func TestPodIdentityConfigurationSavedAndInputFallback(t *testing.T) {
	for _, fromInput := range []bool{false, true} {
		t.Run(fmt.Sprint(fromInput), func(t *testing.T) {
			res := PodIdentityAssociationResource{RoleARN: podRole, Policy: aws.String(podPolicy),
				DisableSessionTags: aws.Bool(true), WorkloadIdentityConfig: podWorkload(aws.Bool(false),
					aws.String(podProvider), aws.String(podTemplate))}
			prior := podPrior()
			prior.Inputs = res
			prior.Outputs.DisableSessionTags = true
			if !fromInput {
				prior.Outputs.Policy = res.Policy
				prior.Outputs.WorkloadIdentityConfig = res.WorkloadIdentityConfig
			}
			got, err := res.updatePodIdentity(t.Context(), podHTTPClient(t), prior,
				newFakeClusterClock(), func() (string, error) {
					t.Fatal("unexpected token generation")
					return "", nil
				})
			require.NoError(t, err)
			want := *prior.Outputs
			want.Policy, want.WorkloadIdentityConfig = res.Policy, res.WorkloadIdentityConfig
			assert.Equal(t, &want, got)
		})
	}
}

func TestPodIdentityConfigurationUpdateRequests(t *testing.T) {
	for _, tc := range []struct {
		name          string
		remote        *PodIdentityWorkloadConfig
		desired       *PodIdentityWorkloadConfig
		remoteTarget  *string
		target        *string
		workloadBody  map[string]any
		workloadReply map[string]any
		wantTarget    *string
	}{
		{name: "enable using retained ARNs", remote: podWorkload(aws.Bool(false),
			aws.String(podProvider), aws.String(podTemplate)),
			desired:      podWorkload(aws.Bool(true), nil, nil),
			workloadBody: map[string]any{"enabled": true},
			workloadReply: map[string]any{"enabled": true,
				"providerArn": podProvider, "templateArn": podTemplate}},
		{name: "disable retains ARNs", remote: podWorkload(aws.Bool(true),
			aws.String(podProvider), aws.String(podTemplate)),
			desired:      podWorkload(aws.Bool(false), nil, nil),
			workloadBody: map[string]any{"enabled": false},
			workloadReply: map[string]any{"enabled": false,
				"providerArn": podProvider, "templateArn": podTemplate}},
		{name: "clear disabled", remote: podWorkload(aws.Bool(false),
			aws.String(podProvider), aws.String(podTemplate)), desired: podWorkload(nil,
			aws.String(""), aws.String("")),
			workloadBody:  map[string]any{"providerArn": "", "templateArn": ""},
			workloadReply: map[string]any{"enabled": false, "providerArn": "", "templateArn": ""}},
		{name: "disable and clear", remote: podWorkload(aws.Bool(true),
			aws.String(podProvider), aws.String(podTemplate)), desired: podWorkload(aws.Bool(false),
			aws.String(""), aws.String("")),
			workloadBody:  map[string]any{"enabled": false, "providerArn": "", "templateArn": ""},
			workloadReply: map[string]any{"enabled": false, "providerArn": "", "templateArn": ""}},
		{name: "change only provider keeps enabled", remote: podWorkload(aws.Bool(true),
			aws.String(podProvider), aws.String(podTemplate)), desired: podWorkload(nil,
			aws.String(podProvider+"-next"), aws.String(podTemplate)),
			workloadBody: map[string]any{"providerArn": podProvider + "-next", "templateArn": podTemplate},
			workloadReply: map[string]any{"enabled": true,
				"providerArn": podProvider + "-next", "templateArn": podTemplate}},
		{name: "target to workload", remote: podWorkload(aws.Bool(false),
			aws.String(podProvider), aws.String(podTemplate)), remoteTarget: aws.String(podTarget),
			desired: podWorkload(aws.Bool(true), nil, nil), wantTarget: aws.String(""),
			workloadBody: map[string]any{"enabled": true},
			workloadReply: map[string]any{"enabled": true,
				"providerArn": podProvider, "templateArn": podTemplate}},
		{name: "workload to target", remote: podWorkload(aws.Bool(true),
			aws.String(podProvider), aws.String(podTemplate)), target: aws.String(podTarget),
			desired: podWorkload(aws.Bool(false), nil, nil), wantTarget: aws.String(podTarget),
			workloadBody: map[string]any{"enabled": false},
			workloadReply: map[string]any{"enabled": false,
				"providerArn": podProvider, "templateArn": podTemplate}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := podPrior()
			prior.Outputs.WorkloadIdentityConfig = tc.remote
			prior.Outputs.TargetRoleARN = tc.remoteTarget
			prior.Observed = prior.Outputs
			res := PodIdentityAssociationResource{RoleARN: podRole, TargetRoleARN: tc.target,
				WorkloadIdentityConfig: tc.desired}
			body := map[string]any{"roleArn": podRole, "disableSessionTags": false,
				"clientRequestToken": "update", "workloadIdentityConfig": tc.workloadBody}
			response := map[string]any{"roleArn": podRole, "disableSessionTags": false,
				"workloadIdentityConfig": tc.workloadReply}
			if tc.wantTarget != nil {
				body["targetRoleArn"], response["targetRoleArn"] = *tc.wantTarget, *tc.wantTarget
			}
			client := podHTTPClient(t, podHTTPCall{method: "POST", path: podPath, body: body,
				result: podReply(t, response)})
			got, err := res.updatePodIdentity(t.Context(), client, prior, newFakeClusterClock(),
				func() (string, error) { return "update", nil })
			require.NoError(t, err)
			want := podPrior().Outputs
			want.TargetRoleARN = tc.wantTarget
			config := tc.workloadReply
			want.WorkloadIdentityConfig = podWorkload(aws.Bool(config["enabled"].(bool)),
				aws.String(config["providerArn"].(string)), aws.String(config["templateArn"].(string)))
			assert.Equal(t, want, got)
		})
	}
}

func TestPodIdentityConfigurationPreconditionsBeforeTags(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*PodIdentityAssociationResource, *PodIdentityAssociationResourceOutput)
		want      string
	}{
		{"retained policy", func(r *PodIdentityAssociationResource,
			o *PodIdentityAssociationResourceOutput) {
			o.Policy = aws.String(podPolicy)
		},
			"retained policy requires"},
		{"enable without ARNs", func(r *PodIdentityAssociationResource,
			o *PodIdentityAssociationResourceOutput) {
			r.WorkloadIdentityConfig = podWorkload(aws.Bool(true), nil, nil)
		}, "requires stored or requested"},
		{"clear enabled", func(r *PodIdentityAssociationResource,
			o *PodIdentityAssociationResourceOutput) {
			o.WorkloadIdentityConfig = podWorkload(aws.Bool(true),
				aws.String(podProvider), aws.String(podTemplate))
			r.WorkloadIdentityConfig = podWorkload(nil, aws.String(""), aws.String(""))
		}, "cannot clear"},
		{"target while enabled", func(r *PodIdentityAssociationResource,
			o *PodIdentityAssociationResourceOutput) {
			o.WorkloadIdentityConfig = podWorkload(aws.Bool(true),
				aws.String(podProvider), aws.String(podTemplate))
			r.TargetRoleARN = aws.String(podTarget)
		}, "explicitly disabling"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := podPrior()
			prior.Observed = prior.Outputs
			tags := map[string]string{"changed": "yes"}
			res := PodIdentityAssociationResource{RoleARN: podRole, Tags: &tags}
			tc.configure(&res, prior.Observed)
			_, err := res.updatePodIdentity(t.Context(), podHTTPClient(t), prior,
				newFakeClusterClock(), func() (string, error) {
					t.Fatal("unexpected token generation")
					return "", nil
				})
			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestPodIdentityManagedConfigurationDrift(t *testing.T) {
	for _, tc := range []struct {
		name         string
		policy       *string
		remotePolicy *string
		desired      *PodIdentityWorkloadConfig
		remote       *PodIdentityWorkloadConfig
		changeRole   bool
		update       bool
	}{
		{name: "policy drift", policy: aws.String(podPolicy), remotePolicy: aws.String("{}"),
			update: true},
		{name: "semantic policy equality", policy: aws.String(podPolicy), remotePolicy: aws.String(
			`{"Statement":[{"Action":["s3:ListBucket","s3:GetObject"],"Resource":["b","a"],` +
				`"Effect":"Allow"}],"Version":"2012-10-17"}`)},
		{name: "policy removal stops management", remotePolicy: aws.String(podPolicy)},
		{name: "unrelated change omits retained policy", remotePolicy: aws.String(podPolicy),
			changeRole: true, update: true},
		{name: "workload drift", desired: podWorkload(aws.Bool(false), nil, nil),
			remote: podWorkload(aws.Bool(true), aws.String(podProvider), aws.String(podTemplate)),
			update: true},
		{name: "workload removal stops management",
			remote: podWorkload(aws.Bool(true), aws.String(podProvider), aws.String(podTemplate))},
		{name: "unmanaged workload members", desired: podWorkload(nil, nil, nil),
			remote: podWorkload(aws.Bool(true), aws.String(podProvider), aws.String(podTemplate))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := PodIdentityAssociationResource{RoleARN: podRole, DisableSessionTags: aws.Bool(true),
				Policy: tc.policy, WorkloadIdentityConfig: tc.desired}
			if tc.changeRole {
				res.RoleARN += "-next"
			}
			prior := podPrior()
			prior.Inputs = res
			prior.Outputs.DisableSessionTags, prior.Outputs.Policy = true, tc.policy
			prior.Outputs.WorkloadIdentityConfig = tc.desired
			remote := *prior.Outputs
			remote.Policy, remote.WorkloadIdentityConfig = tc.remotePolicy, tc.remote
			prior.Observed = &remote
			var calls []podHTTPCall
			if tc.update {
				body := map[string]any{"roleArn": res.RoleARN, "disableSessionTags": true,
					"clientRequestToken": "drift"}
				if tc.policy != nil {
					body["policy"] = *tc.policy
				}
				response := map[string]any{"roleArn": res.RoleARN, "disableSessionTags": true}
				if tc.policy != nil {
					response["policy"] = *tc.policy
				} else if tc.remotePolicy != nil {
					response["policy"] = *tc.remotePolicy
				}
				if tc.desired != nil {
					body["workloadIdentityConfig"] = map[string]any{"enabled": false}
					response["workloadIdentityConfig"] = map[string]any{
						"enabled": false, "providerArn": podProvider, "templateArn": podTemplate}
				}
				calls = []podHTTPCall{{method: "POST", path: podPath, body: body,
					result: podReply(t, response)}}
			}
			got, err := res.updatePodIdentity(t.Context(), podHTTPClient(t, calls...), prior,
				newFakeClusterClock(), func() (string, error) {
					require.True(t, tc.update, "unexpected token generation")
					return "drift", nil
				})
			require.NoError(t, err)
			want := remote
			if tc.update {
				want.RoleARN = res.RoleARN
				if tc.policy != nil {
					want.Policy = tc.policy
				}
				if tc.desired != nil {
					want.WorkloadIdentityConfig = podWorkload(aws.Bool(false),
						aws.String(podProvider), aws.String(podTemplate))
				}
			}
			assert.Equal(t, &want, got)
		})
	}
}

func TestPodIdentityOldOutputsRefreshRetainedWorkload(t *testing.T) {
	prior := podPrior()
	res := PodIdentityAssociationResource{RoleARN: podRole,
		WorkloadIdentityConfig: podWorkload(aws.Bool(true), nil, nil)}
	config := map[string]any{"enabled": false, "providerArn": podProvider,
		"templateArn": podTemplate}
	client := podHTTPClient(t,
		podHTTPCall{method: "GET", path: podPath, result: podReply(t, map[string]any{
			"associationId": podID, "associationArn": podARN, "clusterName": "prior",
			"namespace": "ns", "serviceAccount": "account",
			"roleArn": podRole, "workloadIdentityConfig": config})},
		podHTTPCall{method: "POST", path: podPath, body: map[string]any{
			"roleArn": podRole, "disableSessionTags": false, "clientRequestToken": "old",
			"workloadIdentityConfig": map[string]any{"enabled": true}},
			result: podReply(t, map[string]any{"roleArn": podRole,
				"workloadIdentityConfig": map[string]any{"enabled": true,
					"providerArn": podProvider, "templateArn": podTemplate}})},
	)
	got, err := res.updatePodIdentity(t.Context(), client, prior, newFakeClusterClock(),
		func() (string, error) { return "old", nil })
	require.NoError(t, err)
	want := podPrior().Outputs
	want.WorkloadIdentityConfig = podWorkload(aws.Bool(true),
		aws.String(podProvider), aws.String(podTemplate))
	assert.Equal(t, want, got)
}

func TestPodIdentityOldOutputsRefreshTransitionChecks(t *testing.T) {
	for _, tc := range []struct {
		name    string
		saved   *PodIdentityWorkloadConfig
		desired *PodIdentityWorkloadConfig
		target  *string
		remote  map[string]any
		want    string
	}{
		{name: "target with unknown historical enabled", saved: podWorkload(nil,
			aws.String(podProvider), aws.String(podTemplate)), target: aws.String(podTarget),
			remote: map[string]any{"enabled": true, "providerArn": podProvider,
				"templateArn": podTemplate}, want: "explicitly disabling"},
		{name: "clear while remotely enabled", desired: podWorkload(nil,
			aws.String(""), aws.String("")), remote: map[string]any{"enabled": true,
			"providerArn": podProvider, "templateArn": podTemplate}, want: "cannot clear"},
		{name: "enable without retained ARNs", desired: podWorkload(aws.Bool(true), nil, nil),
			want: "requires stored or requested"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := podPrior()
			prior.Outputs.WorkloadIdentityConfig = tc.saved
			tags := map[string]string{"changed": "yes"}
			res := PodIdentityAssociationResource{RoleARN: podRole, Tags: &tags,
				TargetRoleARN: tc.target, WorkloadIdentityConfig: tc.desired}
			client := podHTTPClient(t, podHTTPCall{method: "GET", path: podPath,
				result: podReply(t, map[string]any{"roleArn": podRole,
					"workloadIdentityConfig": tc.remote})})
			_, err := res.updatePodIdentity(t.Context(), client, prior, newFakeClusterClock(),
				func() (string, error) { t.Fatal("unexpected token generation"); return "", nil })
			require.ErrorContains(t, err, tc.want)
		})
	}
}
