package ssm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/tagsync"
)

type documentPrior = runtime.Prior[DocumentResource, *DocumentResourceOutput, *awsCfg]

type documentClient struct {
	ssm         *ssm.Client
	cfg         aws.Config
	stsEndpoint string
}

func newDocumentClient(ctx context.Context, cfg *awsCfg) (*documentClient, error) {
	loaded, err := awscfg.Load(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &documentClient{ssm: ssm.NewFromConfig(loaded), cfg: loaded,
		stsEndpoint: cfg.STSEndpoint()}, nil
}

func (r *DocumentResource) Create(ctx context.Context, cfg *awsCfg) (
	*DocumentResourceOutput, error,
) {
	in, ids := r.prepareRequest()
	c, err := newDocumentClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	resp, err := c.ssm.CreateDocument(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("create document: %w", err)
	}
	name := r.Name
	if resp.DocumentDescription != nil && aws.ToString(resp.DocumentDescription.Name) != "" {
		name = *resp.DocumentDescription.Name
	}
	if err = c.share(ctx, name, ids, nil); err == nil {
		err = c.wait(ctx, name, false)
	}
	var out *DocumentResourceOutput
	if err == nil {
		out, err = c.read(ctx, name)
	}
	if err == nil {
		return out, nil
	}
	failure := fmt.Errorf("initialize document %s: %w", name, err)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	// Revoke all requested accounts, including grants accepted before a later batch failed.
	revokeErr := c.share(cleanup, name, nil, ids)
	deleteErr := c.delete(cleanup, name)
	return nil, errors.Join(failure, revokeErr, deleteErr)
}

func (r *DocumentResource) Read(ctx context.Context, cfg *awsCfg, prior documentPrior) (
	*DocumentResourceOutput, error,
) {
	c, err := newDocumentClient(ctx, documentConfig(cfg, prior))
	if err != nil {
		return nil, err
	}
	return c.read(ctx, documentName(r, prior))
}

func documentName(r *DocumentResource, prior documentPrior) string {
	if prior.Outputs != nil && prior.Outputs.Name != "" {
		return prior.Outputs.Name
	}
	if prior.Inputs.Name != "" {
		return prior.Inputs.Name
	}
	return r.Name
}

func documentConfig(cfg *awsCfg, prior documentPrior) *awsCfg {
	if prior.Configuration != nil {
		return prior.Configuration
	}
	return cfg
}

var documentOldSchema = regexp.MustCompile(`^1[.][0-9]$`)

func (r *DocumentResource) Update(ctx context.Context, cfg *awsCfg, prior documentPrior) (
	*DocumentResourceOutput, error,
) {
	in, ids := r.prepareRequest()
	c, err := newDocumentClient(ctx, documentConfig(cfg, prior))
	if err != nil {
		return nil, err
	}
	known := prior.Observed
	if known == nil {
		known = prior.Outputs
	}
	if known == nil {
		return nil, errors.New("update document requires saved outputs")
	}
	name := documentName(r, prior)
	upsert, remove := tagsync.Diff(known.Tags, ptr.Value(r.Tags))
	if len(remove) > 0 {
		_, err = c.ssm.RemoveTagsFromResource(ctx, &ssm.RemoveTagsFromResourceInput{
			ResourceId: aws.String(name), ResourceType: types.ResourceTypeForTaggingDocument,
			TagKeys: remove})
		if err != nil {
			return nil, fmt.Errorf("remove document tags: %w", err)
		}
	}
	if len(upsert) > 0 {
		_, err = c.ssm.AddTagsToResource(ctx, &ssm.AddTagsToResourceInput{
			ResourceId: aws.String(name), ResourceType: types.ResourceTypeForTaggingDocument,
			Tags: parameterTags(upsert)})
		if err != nil {
			return nil, fmt.Errorf("add document tags: %w", err)
		}
	}
	previous := documentAccounts(known.Permissions)
	if err = c.share(ctx, name, documentDifference(ids, previous),
		documentDifference(previous, ids)); err != nil {
		return nil, err
	}
	changed := known.Content != r.Content || known.DocumentFormat != string(in.DocumentFormat) ||
		known.DocumentType != r.DocumentType ||
		runtime.Changed(prior.Inputs.AttachmentsSource, r.AttachmentsSource) ||
		runtime.Changed(prior.Inputs.TargetType, r.TargetType) ||
		runtime.Changed(prior.Inputs.VersionName, r.VersionName)
	if r.TargetType != nil && *r.TargetType != "" && known.TargetType != *r.TargetType {
		changed = true
	}
	if r.VersionName != nil && *r.VersionName != "" && known.VersionName != *r.VersionName {
		changed = true
	}
	if changed && (known.Content != r.Content || !documentOldSchema.MatchString(known.SchemaVersion)) {
		response, updateErr := c.ssm.UpdateDocument(ctx, &ssm.UpdateDocumentInput{
			Name: aws.String(name), Content: in.Content, DocumentFormat: in.DocumentFormat,
			DocumentVersion: aws.String(known.DefaultVersion), Attachments: in.Attachments,
			TargetType: in.TargetType, VersionName: in.VersionName,
		})
		version := known.LatestVersion
		var duplicate *types.DuplicateDocumentContent
		if updateErr != nil && !errors.As(updateErr, &duplicate) {
			return nil, fmt.Errorf("update document: %w", updateErr)
		}
		if updateErr == nil && response.DocumentDescription != nil {
			version = aws.ToString(response.DocumentDescription.DocumentVersion)
		}
		_, err = c.ssm.UpdateDocumentDefaultVersion(ctx, &ssm.UpdateDocumentDefaultVersionInput{
			Name: aws.String(name), DocumentVersion: aws.String(version)})
		if err != nil {
			return nil, fmt.Errorf("promote document version: %w", err)
		}
		if err = c.wait(ctx, name, false); err != nil {
			return nil, err
		}
	}
	return c.read(ctx, name)
}

func (r *DocumentResource) Delete(ctx context.Context, cfg *awsCfg, prior documentPrior) error {
	c, err := newDocumentClient(ctx, documentConfig(cfg, prior))
	if err != nil {
		return err
	}
	name := documentName(r, prior)
	known := prior.Observed
	if known == nil {
		known = prior.Outputs
	}
	var ids []string
	if known != nil {
		ids = documentAccounts(known.Permissions)
	} else {
		_, ids = prior.Inputs.prepareRequest()
	}
	if err = c.share(ctx, name, nil, ids); err != nil {
		return err
	}
	return c.delete(ctx, name)
}

func (c *documentClient) delete(ctx context.Context, name string) error {
	_, err := c.ssm.DeleteDocument(ctx, &ssm.DeleteDocumentInput{Name: aws.String(name)})
	if documentMissing(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	return c.wait(ctx, name, true)
}

func documentMissing(err error) bool {
	var invalid *types.InvalidDocument
	return errors.As(err, &invalid) && strings.Contains(invalid.ErrorMessage(), "does not exist")
}

func (c *documentClient) describe(ctx context.Context, name string) (
	*types.DocumentDescription, error,
) {
	resp, err := c.ssm.DescribeDocument(ctx, &ssm.DescribeDocumentInput{Name: aws.String(name)})
	if documentMissing(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe document: %w", err)
	}
	if resp.Document == nil {
		return nil, runtime.ErrNotFound
	}
	return resp.Document, nil
}

func (c *documentClient) read(ctx context.Context, name string) (*DocumentResourceOutput, error) {
	d, err := c.describe(ctx, name)
	if err != nil {
		return nil, err
	}
	content, err := c.ssm.GetDocument(ctx, &ssm.GetDocumentInput{Name: aws.String(name),
		DocumentFormat: d.DocumentFormat, DocumentVersion: aws.String("$LATEST")})
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	permission, err := c.ssm.DescribeDocumentPermission(ctx, &ssm.DescribeDocumentPermissionInput{
		Name: aws.String(name), PermissionType: types.DocumentPermissionTypeShare})
	if err != nil {
		return nil, fmt.Errorf("describe document permissions: %w", err)
	}
	account, err := c.account(ctx)
	if err != nil {
		return nil, err
	}
	path := "document/"
	if d.DocumentType == types.DocumentTypeAutomation {
		path = "automation-definition/"
	}
	out := &DocumentResourceOutput{
		Arn: fmt.Sprintf("arn:%s:ssm:%s:%s:%s%s", partition.Of(c.cfg.Region),
			c.cfg.Region, account, path, name), Name: name,
		DefaultVersion: aws.ToString(d.DefaultVersion), Description: aws.ToString(d.Description),
		DocumentFormat: string(d.DocumentFormat), DocumentType: string(d.DocumentType),
		DocumentVersion: aws.ToString(d.DocumentVersion), Hash: aws.ToString(d.Hash),
		HashType: string(d.HashType), LatestVersion: aws.ToString(d.LatestVersion),
		Owner: aws.ToString(d.Owner), SchemaVersion: aws.ToString(d.SchemaVersion),
		Status: string(d.Status), TargetType: aws.ToString(d.TargetType),
		VersionName: aws.ToString(d.VersionName), Content: aws.ToString(content.Content),
		Tags: map[string]string{},
	}
	if d.CreatedDate != nil {
		out.CreatedDate = d.CreatedDate.UTC().Format(time.RFC3339)
	}
	for _, p := range d.Parameters {
		out.Parameters = append(out.Parameters, DocumentParameter{
			DefaultValue: aws.ToString(p.DefaultValue), Description: aws.ToString(p.Description),
			Name: aws.ToString(p.Name), Type: string(p.Type)})
	}
	for _, p := range d.PlatformTypes {
		out.PlatformTypes = append(out.PlatformTypes, string(p))
	}
	for _, tag := range d.Tags {
		out.Tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	if len(permission.AccountIds) > 0 {
		out.Permissions = map[string]string{"type": "Share",
			"account_ids": strings.Join(permission.AccountIds, ",")}
	}
	return out, nil
}

func (c *documentClient) account(ctx context.Context) (string, error) {
	if c.cfg.Credentials != nil {
		credentials, err := c.cfg.Credentials.Retrieve(ctx)
		if err == nil && credentials.AccountID != "" {
			return credentials.AccountID, nil
		}
	}
	client := sts.NewFromConfig(c.cfg, func(o *sts.Options) {
		if c.stsEndpoint != "" {
			o.BaseEndpoint = aws.String(c.stsEndpoint)
		}
	})
	response, err := client.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", fmt.Errorf("get document account: %w", err)
	}
	if aws.ToString(response.Account) == "" {
		return "", errors.New("document account is empty")
	}
	return *response.Account, nil
}

func documentAccounts(permissions map[string]string) []string {
	if permissions["account_ids"] == "" {
		return nil
	}
	return strings.Split(permissions["account_ids"], ",")
}

func documentDifference(a, b []string) []string {
	var out []string
	for _, id := range a {
		if !slices.Contains(b, id) {
			out = append(out, id)
		}
	}
	return out
}

func (c *documentClient) share(ctx context.Context, name string, add, remove []string) error {
	for _, change := range []struct {
		ids []string
		add bool
	}{{add, true}, {remove, false}} {
		for chunk := range slices.Chunk(change.ids, 20) {
			in := &ssm.ModifyDocumentPermissionInput{Name: aws.String(name),
				PermissionType: types.DocumentPermissionTypeShare}
			if change.add {
				in.AccountIdsToAdd = chunk
			} else {
				in.AccountIdsToRemove = chunk
			}
			if _, err := c.ssm.ModifyDocumentPermission(ctx, in); err != nil {
				return fmt.Errorf("modify document permissions: %w", err)
			}
		}
	}
	return nil
}
