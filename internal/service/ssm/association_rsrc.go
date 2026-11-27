package ssm

import (
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
)

// AssociationResource manages a State Manager document association.
// Only a change to name replaces the association. Other writes create a new version.
// Calendar names compare as a set; targets retain their declared order.
// Omitted document-version, parameters and targets retain the current remote values on update.
// Document version tokens and parameter strings are sent unchanged. SSM checks document and
// schedule compatibility. Tag-only changes use the tag APIs without creating a new version.
// A nonzero wait-for-success-timeout-seconds enables create-success polling. Zero skips polling;
// negative values enter the waiter with an expired budget. Updates do not success-wait.
// A failure after accepted creation deletes the captured association ID with a detached budget.
type AssociationResource struct {
	Name                          string                     `ub:"name"`
	ApplyOnlyAtCronInterval       *bool                      `ub:"apply-only-at-cron-interval"`
	AssociationName               *string                    `ub:"association-name"`
	AutomationTargetParameterName *string                    `ub:"automation-target-parameter-name"`
	CalendarNames                 *[]string                  `ub:"calendar-names"`
	ComplianceSeverity            *string                    `ub:"compliance-severity"`
	DocumentVersion               *string                    `ub:"document-version"`
	MaxConcurrency                *string                    `ub:"max-concurrency"`
	MaxErrors                     *string                    `ub:"max-errors"`
	OutputLocation                *AssociationOutputLocation `ub:"output-location"`
	Parameters                    *map[string]string         `ub:"parameters"`
	ScheduleExpression            *string                    `ub:"schedule-expression"`
	SyncCompliance                *string                    `ub:"sync-compliance"`
	Targets                       *[]AssociationTarget       `ub:"targets"`
	Tags                          *map[string]string         `ub:"tags"`
	WaitForSuccessTimeoutSeconds  *int64                     `ub:"wait-for-success-timeout-seconds"`
}

type AssociationTarget struct {
	Key    string   `ub:"key"`
	Values []string `ub:"values"`
}

type AssociationOutputLocation struct {
	S3BucketName string  `ub:"s3-bucket-name"`
	S3KeyPrefix  *string `ub:"s3-key-prefix"`
	S3Region     *string `ub:"s3-region"`
}

type AssociationResourceOutput struct {
	ARN                           string                     `ub:"arn"`
	AssociationId                 string                     `ub:"association-id"`
	Name                          string                     `ub:"name"`
	ApplyOnlyAtCronInterval       bool                       `ub:"apply-only-at-cron-interval"`
	AssociationName               string                     `ub:"association-name"`
	AutomationTargetParameterName string                     `ub:"automation-target-parameter-name"`
	CalendarNames                 []string                   `ub:"calendar-names"`
	ComplianceSeverity            string                     `ub:"compliance-severity"`
	DocumentVersion               string                     `ub:"document-version"`
	MaxConcurrency                string                     `ub:"max-concurrency"`
	MaxErrors                     string                     `ub:"max-errors"`
	OutputLocation                *AssociationOutputLocation `ub:"output-location"`
	Parameters                    map[string]string          `ub:"parameters"`
	ScheduleExpression            string                     `ub:"schedule-expression"`
	SyncCompliance                string                     `ub:"sync-compliance"`
	Targets                       []AssociationTarget        `ub:"targets"`
	Tags                          map[string]string          `ub:"tags"`
}

func (r *AssociationResource) prepareRequest() *ssm.CreateAssociationInput {
	in := &ssm.CreateAssociationInput{Name: aws.String(r.Name),
		ApplyOnlyAtCronInterval: aws.ToBool(r.ApplyOnlyAtCronInterval),
		Tags:                    parameterTags(ptr.Value(r.Tags))}
	for _, field := range []struct{ source, destination **string }{
		{&r.AssociationName, &in.AssociationName},
		{&r.AutomationTargetParameterName, &in.AutomationTargetParameterName},
		{&r.DocumentVersion, &in.DocumentVersion},
		{&r.MaxConcurrency, &in.MaxConcurrency}, {&r.MaxErrors, &in.MaxErrors},
		{&r.ScheduleExpression, &in.ScheduleExpression},
	} {
		if aws.ToString(*field.source) != "" {
			*field.destination = *field.source
		}
	}
	in.ComplianceSeverity = ssmtypes.AssociationComplianceSeverity(aws.ToString(r.ComplianceSeverity))
	in.SyncCompliance = ssmtypes.AssociationSyncCompliance(aws.ToString(r.SyncCompliance))
	if len(ptr.Value(r.CalendarNames)) > 0 {
		in.CalendarNames = associationStrings(associationCalendarSet(r.CalendarNames))
	}
	if len(ptr.Value(r.Targets)) > 0 {
		in.Targets = make([]ssmtypes.Target, 0, len(*r.Targets))
		for _, target := range *r.Targets {
			in.Targets = append(in.Targets, ssmtypes.Target{Key: aws.String(target.Key),
				Values: associationStrings(target.Values)})
		}
	}
	if len(ptr.Value(r.Parameters)) > 0 {
		in.Parameters = make(map[string][]string, len(*r.Parameters))
		for key, value := range *r.Parameters {
			in.Parameters[key] = []string{value}
		}
	}
	if r.OutputLocation != nil {
		location := r.OutputLocation
		in.OutputLocation = &ssmtypes.InstanceAssociationOutputLocation{
			S3Location: &ssmtypes.S3OutputLocation{
				OutputS3BucketName: aws.String(location.S3BucketName),
				OutputS3KeyPrefix:  aws.String(aws.ToString(location.S3KeyPrefix)),
			}}
		if aws.ToString(location.S3Region) != "" {
			in.OutputLocation.S3Location.OutputS3Region = location.S3Region
		}
	}
	return in
}

func associationStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

func associationCalendarSet(values *[]string) []string {
	out := slices.Clone(ptr.Value(values))
	slices.Sort(out)
	return slices.Compact(out)
}

func (r AssociationResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.Name))).Message("name is required"),
		constraint.When(constraint.Present(r.AssociationName)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.AssociationName), 3),
			constraint.AtMost(constraint.ByteLength(r.AssociationName), 128),
			constraint.IsMatch(r.AssociationName, `^[0-9A-Za-z_.-]{3,128}$`),
		)).Message("invalid association-name"),
		constraint.When(constraint.Present(r.AutomationTargetParameterName)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.AutomationTargetParameterName), 1),
			constraint.AtMost(constraint.ByteLength(r.AutomationTargetParameterName), 50),
		)).Message("automation-target-parameter-name must be 1 to 50 bytes"),
		constraint.When(constraint.Present(r.ScheduleExpression)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.ScheduleExpression), 1),
			constraint.AtMost(constraint.ByteLength(r.ScheduleExpression), 256),
		)).Message("schedule-expression must be 1 to 256 bytes"),
		constraint.When(constraint.Present(r.DocumentVersion)).Require(
			constraint.IsMatch(r.DocumentVersion, `^([$]LATEST|[$]DEFAULT|^[1-9][0-9]*$)$`),
		).Message("invalid document-version"),
		constraint.When(constraint.Present(r.MaxConcurrency)).Require(
			constraint.IsMatch(r.MaxConcurrency, `^([1-9][0-9]*|[1-9][0-9]%|[1-9]%|100%)$`),
		).Message("invalid max-concurrency"),
		constraint.When(constraint.Present(r.MaxErrors)).Require(
			constraint.IsMatch(r.MaxErrors, `^([1-9][0-9]*|[0]|[1-9][0-9]%|[0-9]%|100%)$`),
		).Message("invalid max-errors"),
		constraint.When(constraint.Present(r.ComplianceSeverity)).Require(constraint.OneOf(
			r.ComplianceSeverity, "CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL", "UNSPECIFIED",
		)).Message("invalid compliance-severity"),
		constraint.When(constraint.Present(r.SyncCompliance)).Require(
			constraint.OneOf(r.SyncCompliance, "AUTO", "MANUAL"),
		).Message("invalid sync-compliance"),
		constraint.Must(constraint.MaxItems(r.Targets, 5)).Message("at most five targets"),
		constraint.ForEach(r.Targets, func(target AssociationTarget) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.Expr("input.value != null",
					constraint.Bind("value", target.Key))).Message("target key is required"),
				constraint.Must(constraint.Expr("input.value != null",
					constraint.Bind("value", target.Values))).Message("target values are required"),
				constraint.Must(constraint.All(
					constraint.AtLeast(constraint.ByteLength(target.Key), 1),
					constraint.AtMost(constraint.ByteLength(target.Key), 163),
				)).Message("target key must be 1 to 163 bytes"),
				constraint.Must(constraint.MaxItems(target.Values, 50)).Message("at most 50 target values"),
			}
		}),
		constraint.When(constraint.Present(r.OutputLocation)).Require(
			constraint.Expr("input.value != null",
				constraint.Bind("value", r.OutputLocation.S3BucketName)),
		).Message("output bucket is required"),
		constraint.When(constraint.Present(r.OutputLocation.S3BucketName)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.OutputLocation.S3BucketName), 3),
			constraint.AtMost(constraint.ByteLength(r.OutputLocation.S3BucketName), 63),
		)).Message("output bucket must be 3 to 63 bytes"),
		constraint.When(constraint.Present(r.OutputLocation.S3KeyPrefix)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.OutputLocation.S3KeyPrefix), 0),
			constraint.AtMost(constraint.ByteLength(r.OutputLocation.S3KeyPrefix), 500),
		)).Message("output prefix must be at most 500 bytes"),
		constraint.When(constraint.Present(r.OutputLocation.S3Region)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.OutputLocation.S3Region), 3),
			constraint.AtMost(constraint.ByteLength(r.OutputLocation.S3Region), 20),
		)).Message("output region must be 3 to 20 bytes"),
	}
}

type associationPrior = runtime.Prior[AssociationResource, *AssociationResourceOutput, *awsCfg]

func (*AssociationResource) ResourceDefinition() runtime.ResourceDefinition[
	AssociationResource, *AssociationResourceOutput, *awsCfg,
] {
	return runtime.ResourceDefinition[AssociationResource, *AssociationResourceOutput, *awsCfg]{
		SchemaVersion: 1,
		Equality: []runtime.InputEqualityRule[AssociationResource]{
			runtime.EqualBy(runtime.InputField(func(r *AssociationResource) **[]string {
				return &r.CalendarNames
			}), func(a, b *[]string) bool {
				return slices.Equal(associationCalendarSet(a), associationCalendarSet(b))
			}),
		},
		Replace: runtime.Replacement[AssociationResource, *AssociationResourceOutput, *awsCfg]{
			Fields: []runtime.AnyInputField[AssociationResource]{
				runtime.InputField(func(r *AssociationResource) *string { return &r.Name }),
			},
		},
		StableID: func(_ AssociationResource, out *AssociationResourceOutput) (string, error) {
			if out == nil || out.AssociationId == "" {
				return "", runtime.ErrNotFound
			}
			return out.AssociationId, nil
		},
	}
}

func (r AssociationResource) Defaults() []defaults.Default {
	return []defaults.Default{
		defaults.NullableValue(r.ApplyOnlyAtCronInterval, false),
		defaults.NullableValue(r.WaitForSuccessTimeoutSeconds, 0),
	}
}
