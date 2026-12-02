package eks

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	podProvider = "arn:aws:iam::111122223333:workload-identity-provider/provider"
	podTemplate = "arn:aws:iam::111122223333:workload-identity-template/template"
	podPolicy   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Action":["s3:GetObject","s3:ListBucket"],"Resource":["a","b"]}]}`
)

func podWorkload(enabled *bool, provider, template *string) *PodIdentityWorkloadConfig {
	return &PodIdentityWorkloadConfig{Enabled: enabled, ProviderARN: provider, TemplateARN: template}
}

func TestPodIdentityRequestPreparation(t *testing.T) {
	stored := podWorkload(aws.Bool(false), aws.String(podProvider), aws.String(podTemplate))
	for _, tc := range []struct {
		name         string
		create       bool
		workload     *PodIdentityWorkloadConfig
		remote       *PodIdentityWorkloadConfig
		target       *string
		remoteTarget *string
		policy       *string
		remotePolicy *string
		disable      bool
		wantTarget   *string
		wantErr      string
	}{
		{name: "omitted create", create: true},
		{name: "clear target on enabled create", create: true, target: aws.String(""),
			workload: podWorkload(aws.Bool(true), stored.ProviderARN, stored.TemplateARN)},
		{name: "disabled create", create: true, workload: podWorkload(aws.Bool(false), nil, nil)},
		{name: "enabled create", create: true,
			workload: podWorkload(aws.Bool(true), stored.ProviderARN, stored.TemplateARN)},
		{name: "create needs enabled", create: true, workload: podWorkload(nil, nil, nil),
			wantErr: "enabled is required on create"},
		{name: "enabled create needs ARNs", create: true,
			workload: podWorkload(aws.Bool(true), nil, nil), wantErr: "requires stored or requested"},
		{name: "enable retained ARNs", remote: stored,
			workload: podWorkload(aws.Bool(true), nil, nil)},
		{name: "enable without ARNs", workload: podWorkload(aws.Bool(true), nil, nil),
			wantErr: "requires stored or requested"},
		{name: "disable retains ARNs", remote: podWorkload(aws.Bool(true),
			stored.ProviderARN, stored.TemplateARN), workload: podWorkload(aws.Bool(false), nil, nil)},
		{name: "clear disabled", remote: stored,
			workload: podWorkload(nil, aws.String(""), aws.String(""))},
		{name: "clear enabled fails", remote: podWorkload(aws.Bool(true),
			stored.ProviderARN, stored.TemplateARN),
			workload: podWorkload(nil, aws.String(""), aws.String("")),
			wantErr:  "cannot clear workload identity ARNs while enabled"},
		{name: "disable and clear", remote: podWorkload(aws.Bool(true),
			stored.ProviderARN, stored.TemplateARN),
			workload: podWorkload(aws.Bool(false), aws.String(""), aws.String(""))},
		{name: "replace ARNs keeps enabled", remote: stored,
			workload: podWorkload(nil, aws.String(podProvider+"-next"), stored.TemplateARN)},
		{name: "omitted workload preserves remote", remote: stored},
		{name: "enable clears retained target", remote: stored, remoteTarget: aws.String(podTarget),
			workload: podWorkload(aws.Bool(true), nil, nil), wantTarget: aws.String("")},
		{name: "target requires explicit disable", remote: podWorkload(aws.Bool(true),
			stored.ProviderARN, stored.TemplateARN), target: aws.String(podTarget),
			wantErr: "target-role-arn requires explicitly disabling workload identity"},
		{name: "disable and set target", remote: podWorkload(aws.Bool(true),
			stored.ProviderARN, stored.TemplateARN), target: aws.String(podTarget),
			workload: podWorkload(aws.Bool(false), nil, nil), wantTarget: aws.String(podTarget)},
		{name: "retained policy forbids session tags", remotePolicy: aws.String(podPolicy),
			wantErr: "retained policy requires disable-session-tags"},
		{name: "managed policy", policy: aws.String(podPolicy), disable: true},
		{name: "unmanaged policy retained", remotePolicy: aws.String(podPolicy), disable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := PodIdentityAssociationResource{RoleARN: podRole, TargetRoleARN: tc.target,
				Policy: tc.policy, DisableSessionTags: aws.Bool(tc.disable),
				WorkloadIdentityConfig: tc.workload}
			var observed *PodIdentityAssociationResourceOutput
			if !tc.create {
				observed = &PodIdentityAssociationResourceOutput{Policy: tc.remotePolicy,
					WorkloadIdentityConfig: tc.remote, TargetRoleARN: tc.remoteTarget}
			}
			got, err := res.preparePodIdentityRequest(observed)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			want := &eks.UpdatePodIdentityAssociationInput{RoleArn: aws.String(podRole),
				DisableSessionTags: aws.Bool(tc.disable), TargetRoleArn: tc.wantTarget, Policy: tc.policy}
			if tc.workload != nil {
				want.WorkloadIdentityConfig = &ekstypes.WorkloadIdentityConfigRequest{
					Enabled: tc.workload.Enabled, ProviderArn: tc.workload.ProviderARN,
					TemplateArn: tc.workload.TemplateARN}
			}
			assert.Equal(t, want, got)
		})
	}
}

func TestPodIdentityPoliciesEqual(t *testing.T) {
	for _, tc := range []struct {
		name, left, right string
		equal             bool
	}{
		{"same scalar JSON", `true`, `true`, true},
		{"empty compatibility", "", "{}", true},
		{"reordered statements", `{"Statement":[{"Effect":"Allow","Action":"s3:GetObject",` +
			`"Resource":"*"},{"Effect":"Deny","Action":"s3:DeleteObject","Resource":"*"}]}`,
			`{"Statement":[{"Effect":"Deny","Action":"s3:DeleteObject","Resource":"*"},` +
				`{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`, true},
		{"order and scalar list", podPolicy,
			`{"Statement":[{"Resource":["b","a"],"Action":["s3:ListBucket","s3:GetObject"],` +
				`"Effect":"Allow"}],"Version":"2012-10-17"}`, true},
		{"scalar and list", `{"Statement":{"Effect":"Allow","Action":"s3:GetObject",` +
			`"Resource":"*"}}`, `{"Statement":[{"Effect":"Allow","Action":["s3:GetObject"],` +
			`"Resource":["*"]}]}`, true},
		{"substantive change", podPolicy, `{"Statement":[]}`, false},
		{"invalid differs", "{", "}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.equal, podIdentityPoliciesEqual(&tc.left, &tc.right))
		})
	}
}
