package ssm

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/defaults"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
)

// DocumentResource manages an SSM document, its versions, sharing permissions and tags.
// Only a name change replaces the document. Content is sent unchanged; SSM validates its syntax.
// JSON is the default format. Reads combine default-version metadata with latest-version content.
// Updates reconcile tags and sharing before document versions. Schema 1.x permits content changes
// but skips other version writes. Duplicate content promotes the latest version to the default.
// Sharing account_ids splits on commas without trimming; an empty string means no accounts.
// Create and delete wait for Active and absence respectively, using a two-minute operation budget.
// A failure after accepted creation attempts sharing revocation and deletion before returning.
type DocumentResource struct {
	// Name identifies the document. A change replaces it.
	Name string `ub:"name"`
	// Content is sent unchanged to SSM, which validates its syntax.
	Content string `ub:"content"`
	// DocumentType selects the SSM document category.
	DocumentType string `ub:"document-type"`
	// DocumentFormat defaults to JSON; YAML and TEXT are also supported.
	DocumentFormat *string `ub:"document-format"`
	// AttachmentsSource retains the declared attachment order.
	AttachmentsSource *[]DocumentAttachment `ub:"attachments-source"`
	// TargetType optionally limits the AWS resource types that can use the document.
	TargetType *string `ub:"target-type"`
	// VersionName optionally labels the document version.
	VersionName *string `ub:"version-name"`
	// Permissions uses type=Share and comma-separated account_ids. An empty map removes sharing.
	Permissions *map[string]string `ub:"permissions"`
	// Tags is the managed tag set.
	Tags *map[string]string `ub:"tags"`
}

// DocumentAttachment identifies an ordered SSM document attachment source.
type DocumentAttachment struct {
	// Key is SourceUrl, S3FileUrl or AttachmentReference.
	Key string `ub:"key"`
	// Name optionally identifies an attachment file.
	Name *string `ub:"name"`
	// Values contains one or more source locations.
	Values []string `ub:"values"`
}

func (r *DocumentResource) prepareRequest() (*ssm.CreateDocumentInput, []string) {
	format := "JSON"
	if r.DocumentFormat != nil {
		format = *r.DocumentFormat
	}
	in := &ssm.CreateDocumentInput{Name: aws.String(r.Name), Content: aws.String(r.Content),
		DocumentType: types.DocumentType(r.DocumentType), DocumentFormat: types.DocumentFormat(format),
		Tags: parameterTags(ptr.Value(r.Tags))}
	if r.TargetType != nil && *r.TargetType != "" {
		in.TargetType = r.TargetType
	}
	if r.VersionName != nil && *r.VersionName != "" {
		in.VersionName = r.VersionName
	}
	if r.AttachmentsSource != nil {
		for _, attachment := range *r.AttachmentsSource {
			item := types.AttachmentsSource{Key: types.AttachmentsSourceKey(attachment.Key),
				Values: attachment.Values}
			if attachment.Name != nil && *attachment.Name != "" {
				item.Name = attachment.Name
			}
			in.Attachments = append(in.Attachments, item)
		}
	}
	return in, documentAccounts(ptr.Value(r.Permissions))
}

// DocumentResourceOutput contains the default version metadata and latest version content.
type DocumentResourceOutput struct {
	// Arn identifies this document in the configured account, region and partition.
	Arn string `ub:"arn"`
	// Name is the persisted identity used for reads and deletion.
	Name string `ub:"name"`
	// CreatedDate is the remote creation time in RFC3339 format.
	CreatedDate string `ub:"created-date"`
	// DefaultVersion identifies the version selected for unversioned document use.
	DefaultVersion string `ub:"default-version"`
	// Description is the description of the default version.
	Description string `ub:"description"`
	// DocumentFormat is the remotely reported default version format.
	DocumentFormat string `ub:"document-format"`
	// DocumentType is the remotely reported category.
	DocumentType string `ub:"document-type"`
	// DocumentVersion is the version reported by unversioned DescribeDocument.
	DocumentVersion string `ub:"document-version"`
	// Hash is the remote document content hash.
	Hash string `ub:"hash"`
	// HashType identifies the remote hash algorithm.
	HashType string `ub:"hash-type"`
	// LatestVersion identifies the version fetched for Content.
	LatestVersion string `ub:"latest-version"`
	// Owner is the remote owner and does not determine the configured account ARN.
	Owner string `ub:"owner"`
	// Parameters retains the remote document parameter order.
	Parameters []DocumentParameter `ub:"parameters"`
	// PlatformTypes retains the remote supported platform order.
	PlatformTypes []string `ub:"platform-types"`
	// SchemaVersion is the schema version used for the update compatibility gate.
	SchemaVersion string `ub:"schema-version"`
	// Status is the document status reported by SSM.
	Status string `ub:"status"`
	// TargetType is the remotely reported target resource type.
	TargetType string `ub:"target-type"`
	// VersionName is the remotely reported version label.
	VersionName string `ub:"version-name"`
	// Content contains the latest version bytes, without local parsing.
	Content string `ub:"content"`
	// Permissions contains Share and comma-separated account_ids, or is absent.
	Permissions map[string]string `ub:"permissions"`
	// Tags contains the observed remote document tags.
	Tags map[string]string `ub:"tags"`
}

// DocumentParameter describes a parameter declared by the remote document.
type DocumentParameter struct {
	DefaultValue string `ub:"default-value"`
	Description  string `ub:"description"`
	Name         string `ub:"name"`
	Type         string `ub:"type"`
}

func (r DocumentResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.Name))).Message("name is required"),
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.Content))).Message("content is required"),
		constraint.Must(constraint.Expr("input.value != null",
			constraint.Bind("value", r.DocumentType))).Message("document-type is required"),
		constraint.Must(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.Name), 3),
			constraint.AtMost(constraint.ByteLength(r.Name), 128),
			constraint.IsMatch(r.Name, `^[0-9A-Za-z_.-]+$`),
		)).Message("name must be 3 to 128 bytes using letters, digits, _, . or -"),
		constraint.Must(constraint.OneOf(r.DocumentType,
			"Command", "Policy", "Automation", "Session", "Package",
			"ApplicationConfiguration", "ApplicationConfigurationSchema", "DeploymentStrategy",
			"ChangeCalendar", "Automation.ChangeTemplate", "ProblemAnalysis", "ProblemAnalysisTemplate",
			"CloudFormation", "ConformancePackTemplate", "QuickSetup", "ManualApprovalPolicy",
			"AutoApprovalPolicy")).Message("invalid document-type"),
		constraint.When(constraint.Present(r.DocumentFormat)).Require(
			constraint.OneOf(r.DocumentFormat, "JSON", "YAML", "TEXT")).Message("invalid document-format"),
		constraint.When(constraint.Present(r.TargetType)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.TargetType), 1),
			constraint.AtMost(constraint.ByteLength(r.TargetType), 200),
			constraint.IsMatch(r.TargetType, `^\/[\w\.\-\:\/]*$`),
		)).Message("invalid target-type"),
		constraint.When(constraint.Present(r.VersionName)).Require(constraint.All(
			constraint.AtLeast(constraint.ByteLength(r.VersionName), 3),
			constraint.AtMost(constraint.ByteLength(r.VersionName), 128),
			constraint.IsMatch(r.VersionName, `^[0-9A-Za-z_.-]{3,128}$`),
		)).Message("invalid version-name"),
		constraint.Must(constraint.MaxItems(r.AttachmentsSource, 20)).Message("at most 20 attachments"),
		constraint.ForEach(r.AttachmentsSource, func(a DocumentAttachment) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.OneOf(a.Key, "SourceUrl", "S3FileUrl", "AttachmentReference")).
					Message("invalid attachment key"),
				constraint.Must(constraint.Expr("input.value != null", constraint.Bind("value", a.Values))).
					Message("attachment values are required"),
				constraint.Must(constraint.MinItems(a.Values, 1)).Message("attachment values cannot be empty"),
				constraint.When(constraint.Present(a.Name)).Require(constraint.All(
					constraint.AtLeast(constraint.ByteLength(a.Name), 3),
					constraint.AtMost(constraint.ByteLength(a.Name), 128),
					constraint.IsMatch(a.Name, `^[0-9A-Za-z_.-]+$`),
				)).Message("invalid attachment name"),
				constraint.ForEach(a.Values, func(value string) []constraint.Constraint {
					return []constraint.Constraint{
						constraint.Must(constraint.Expr("input.value != null", constraint.Bind("value", value))).
							Message("attachment value is required"),
						constraint.Must(constraint.All(
							constraint.AtLeast(constraint.ByteLength(value), 1),
							constraint.AtMost(constraint.ByteLength(value), 1024),
						)).Message("attachment value must be 1 to 1024 bytes"),
					}
				}),
			}
		}),
		constraint.When(constraint.NotEmpty(r.Permissions)).Require(constraint.All(
			constraint.HasKey(r.Permissions, "type"),
			constraint.HasKey(r.Permissions, "account_ids"),
			constraint.Equals(constraint.Lookup(r.Permissions, "type"), "Share"),
		)).Message("permissions requires type=Share and account_ids"),
	}
}

func (*DocumentResource) ResourceDefinition() runtime.ResourceDefinition[
	DocumentResource, *DocumentResourceOutput, *awsCfg,
] {
	return runtime.ResourceDefinition[DocumentResource, *DocumentResourceOutput, *awsCfg]{
		SchemaVersion: 1,
		Replace: runtime.Replacement[DocumentResource, *DocumentResourceOutput, *awsCfg]{
			Fields: []runtime.AnyInputField[DocumentResource]{
				runtime.InputField(func(r *DocumentResource) *string { return &r.Name }),
			},
		},
		StableID: func(_ DocumentResource, out *DocumentResourceOutput) (string, error) {
			if out == nil || out.Name == "" {
				return "", runtime.ErrNotFound
			}
			return out.Name, nil
		},
	}
}

func (r DocumentResource) Defaults() []defaults.Default {
	return []defaults.Default{defaults.NullableValue(r.DocumentFormat, "JSON")}
}
