package eks

import (
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	eks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	awspolicy "github.com/hashicorp/awspolicyequivalence"
)

func (r PodIdentityAssociationResource) preparePodIdentityRequest(
	observed *PodIdentityAssociationResourceOutput,
) (*eks.UpdatePodIdentityAssociationInput, error) {
	request := &eks.UpdatePodIdentityAssociationInput{
		RoleArn: aws.String(r.RoleARN), TargetRoleArn: r.TargetRoleARN, Policy: r.Policy,
		DisableSessionTags: aws.Bool(aws.ToBool(r.DisableSessionTags)),
	}
	if observed == nil && aws.ToString(request.TargetRoleArn) == "" {
		request.TargetRoleArn = nil
	}
	if observed != nil && r.Policy == nil && aws.ToString(observed.Policy) != "" &&
		!aws.ToBool(r.DisableSessionTags) {
		return nil, errors.New("retained policy requires disable-session-tags: true")
	}
	var effective PodIdentityWorkloadConfig
	if observed != nil && observed.WorkloadIdentityConfig != nil {
		effective = *observed.WorkloadIdentityConfig
	}
	if desired := r.WorkloadIdentityConfig; desired != nil {
		if observed == nil && desired.Enabled == nil {
			return nil, errors.New("workload-identity-config.enabled is required on create")
		}
		request.WorkloadIdentityConfig = &ekstypes.WorkloadIdentityConfigRequest{
			Enabled: desired.Enabled, ProviderArn: desired.ProviderARN, TemplateArn: desired.TemplateARN,
		}
		if desired.Enabled != nil {
			effective.Enabled = desired.Enabled
		}
		if desired.ProviderARN != nil {
			effective.ProviderARN, effective.TemplateARN = desired.ProviderARN, desired.TemplateARN
		}
		if aws.ToBool(effective.Enabled) {
			if desired.ProviderARN != nil && aws.ToString(desired.ProviderARN) == "" {
				return nil, errors.New("cannot clear workload identity ARNs while enabled")
			}
			if aws.ToString(effective.ProviderARN) == "" || aws.ToString(effective.TemplateARN) == "" {
				return nil, errors.New("enabled workload identity requires stored or requested " +
					"provider-arn and template-arn")
			}
			if observed != nil && aws.ToBool(desired.Enabled) &&
				aws.ToString(observed.TargetRoleARN) != "" && r.TargetRoleARN == nil {
				request.TargetRoleArn = aws.String("")
			}
		}
	}
	if observed != nil && aws.ToString(r.TargetRoleARN) != "" &&
		observed.WorkloadIdentityConfig != nil &&
		aws.ToBool(observed.WorkloadIdentityConfig.Enabled) &&
		(r.WorkloadIdentityConfig == nil || r.WorkloadIdentityConfig.Enabled == nil ||
			aws.ToBool(r.WorkloadIdentityConfig.Enabled)) {
		return nil, errors.New("target-role-arn requires explicitly disabling workload identity")
	}
	return request, nil
}

func podIdentityPoliciesEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	if *a == *b {
		return true
	}
	left, right := strings.TrimSpace(*a), strings.TrimSpace(*b)
	if (left == "" || left == "{}") && (right == "" || right == "{}") {
		return true
	}
	equal, err := awspolicy.PoliciesAreEquivalent(*a, *b)
	return err == nil && equal
}

func podIdentityWorkloadMatches(desired, remote *PodIdentityWorkloadConfig) bool {
	if desired == nil {
		return true
	}
	if remote == nil {
		remote = &PodIdentityWorkloadConfig{}
	}
	return (desired.Enabled == nil || !runtime.Changed(desired.Enabled, remote.Enabled)) &&
		(desired.ProviderARN == nil || !runtime.Changed(desired.ProviderARN, remote.ProviderARN)) &&
		(desired.TemplateARN == nil || !runtime.Changed(desired.TemplateARN, remote.TemplateARN))
}

func podIdentityWorkloadOutput(
	config *ekstypes.WorkloadIdentityConfigResponse,
) *PodIdentityWorkloadConfig {
	if config == nil {
		return nil
	}
	return &PodIdentityWorkloadConfig{
		Enabled: config.Enabled, ProviderARN: config.ProviderArn, TemplateARN: config.TemplateArn,
	}
}

func (r PodIdentityAssociationResource) podIdentityNeedsRefresh(
	saved *PodIdentityAssociationResourceOutput,
) bool {
	config := saved.WorkloadIdentityConfig
	if (config == nil || config.Enabled == nil) && aws.ToString(r.TargetRoleARN) != "" &&
		(r.WorkloadIdentityConfig == nil || r.WorkloadIdentityConfig.Enabled == nil ||
			aws.ToBool(r.WorkloadIdentityConfig.Enabled)) {
		return true
	}
	if desired := r.WorkloadIdentityConfig; desired != nil {
		if desired.Enabled == nil && desired.ProviderARN != nil &&
			(config == nil || config.Enabled == nil) {
			return true
		}
		if aws.ToBool(desired.Enabled) && desired.ProviderARN == nil &&
			(config == nil || config.ProviderARN == nil || config.TemplateARN == nil) {
			return true
		}
	}
	return !aws.ToBool(r.DisableSessionTags) && saved.DisableSessionTags && saved.Policy == nil
}
