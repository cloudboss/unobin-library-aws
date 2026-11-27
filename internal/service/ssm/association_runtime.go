package ssm

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/tagsync"
)

type associationService interface {
	CreateAssociation(context.Context, *ssm.CreateAssociationInput, ...func(*ssm.Options)) (
		*ssm.CreateAssociationOutput, error)
	DescribeAssociation(context.Context, *ssm.DescribeAssociationInput, ...func(*ssm.Options)) (
		*ssm.DescribeAssociationOutput, error)
	UpdateAssociation(context.Context, *ssm.UpdateAssociationInput, ...func(*ssm.Options)) (
		*ssm.UpdateAssociationOutput, error)
	DeleteAssociation(context.Context, *ssm.DeleteAssociationInput, ...func(*ssm.Options)) (
		*ssm.DeleteAssociationOutput, error)
	ListTagsForResource(context.Context, *ssm.ListTagsForResourceInput, ...func(*ssm.Options)) (
		*ssm.ListTagsForResourceOutput, error)
	AddTagsToResource(context.Context, *ssm.AddTagsToResourceInput, ...func(*ssm.Options)) (
		*ssm.AddTagsToResourceOutput, error)
	RemoveTagsFromResource(context.Context, *ssm.RemoveTagsFromResourceInput, ...func(*ssm.Options)) (
		*ssm.RemoveTagsFromResourceOutput, error)
}

type associationClient struct {
	ssm         associationService
	cfg         aws.Config
	stsEndpoint string
}

func newAssociationClient(ctx context.Context, cfg *awsCfg) (*associationClient, error) {
	loaded, err := awscfg.Load(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &associationClient{ssm: ssm.NewFromConfig(loaded), cfg: loaded,
		stsEndpoint: cfg.STSEndpoint()}, nil
}

func (r *AssociationResource) Create(ctx context.Context, cfg *awsCfg) (
	*AssociationResourceOutput, error,
) {
	in := r.prepareRequest()
	c, err := newAssociationClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.create(ctx, c, in)
}

func (r *AssociationResource) create(ctx context.Context, c *associationClient,
	in *ssm.CreateAssociationInput,
) (*AssociationResourceOutput, error) {
	resp, err := c.ssm.CreateAssociation(ctx, in)
	if err != nil {
		return nil, fmt.Errorf("create association: %w", err)
	}
	id := ""
	if resp != nil && resp.AssociationDescription != nil {
		id = aws.ToString(resp.AssociationDescription.AssociationId)
	}
	if id == "" {
		return nil, errors.New("create association returned no association ID")
	}
	if seconds := ptr.Value(r.WaitForSuccessTimeoutSeconds); seconds != 0 {
		err = waitAssociation(ctx, time.Duration(seconds)*time.Second, realAssociationClock(),
			func(ctx context.Context) (*types.AssociationDescription, error) {
				d, err := c.describe(ctx, id)
				if errors.Is(err, runtime.ErrNotFound) {
					return nil, nil
				}
				return d, err
			})
	}
	var out *AssociationResourceOutput
	if err == nil {
		out, err = c.read(ctx, id)
	}
	if err == nil {
		return out, nil
	}
	failure := fmt.Errorf("initialize association %s: %w", id, err)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return nil, errors.Join(failure, c.delete(cleanup, id))
}

func (r *AssociationResource) Read(ctx context.Context, cfg *awsCfg, prior associationPrior) (
	*AssociationResourceOutput, error,
) {
	if prior.Outputs == nil || prior.Outputs.AssociationId == "" {
		return nil, runtime.ErrNotFound
	}
	c, err := newAssociationClient(ctx, associationConfig(cfg, prior))
	if err != nil {
		return nil, err
	}
	return c.read(ctx, prior.Outputs.AssociationId)
}

func (r *AssociationResource) Update(ctx context.Context, cfg *awsCfg, prior associationPrior) (
	*AssociationResourceOutput, error,
) {
	if prior.Outputs == nil || prior.Outputs.AssociationId == "" {
		return nil, errors.New("update association requires a saved association ID")
	}
	known := prior.Observed
	if known == nil {
		known = prior.Outputs
	}
	effective := *r
	if effective.DocumentVersion == nil {
		effective.DocumentVersion = &known.DocumentVersion
	}
	if effective.Parameters == nil {
		effective.Parameters = &known.Parameters
	}
	if effective.Targets == nil {
		effective.Targets = &known.Targets
	}
	in := effective.prepareRequest()
	c, err := newAssociationClient(ctx, associationConfig(cfg, prior))
	if err != nil {
		return nil, err
	}
	id := prior.Outputs.AssociationId
	if r.Tags != nil || prior.Inputs.Tags != nil {
		if err := c.syncTags(ctx, id, known.Tags, ptr.Value(r.Tags)); err != nil {
			return nil, err
		}
	}
	if r.coreChanged(prior.Inputs, known, in) {
		update := &ssm.UpdateAssociationInput{AssociationId: aws.String(id),
			ApplyOnlyAtCronInterval: in.ApplyOnlyAtCronInterval, AssociationName: in.AssociationName,
			AutomationTargetParameterName: in.AutomationTargetParameterName,
			CalendarNames:                 in.CalendarNames, ComplianceSeverity: in.ComplianceSeverity,
			DocumentVersion: in.DocumentVersion, MaxConcurrency: in.MaxConcurrency,
			MaxErrors: in.MaxErrors, OutputLocation: in.OutputLocation, Parameters: in.Parameters,
			ScheduleExpression: in.ScheduleExpression, Targets: in.Targets}
		if runtime.Changed(prior.Inputs.SyncCompliance, r.SyncCompliance) ||
			r.SyncCompliance != nil && *r.SyncCompliance != known.SyncCompliance {
			update.SyncCompliance = in.SyncCompliance
		}
		if _, err := c.ssm.UpdateAssociation(ctx, update); err != nil {
			return nil, fmt.Errorf("update association: %w", err)
		}
	}
	return c.read(ctx, id)
}

func (r *AssociationResource) Delete(
	ctx context.Context, cfg *awsCfg, prior associationPrior,
) error {
	if prior.Outputs == nil || prior.Outputs.AssociationId == "" {
		return nil
	}
	c, err := newAssociationClient(ctx, associationConfig(cfg, prior))
	if err != nil {
		return err
	}
	return c.delete(ctx, prior.Outputs.AssociationId)
}

func associationConfig(cfg *awsCfg, prior associationPrior) *awsCfg {
	if prior.Configuration != nil {
		cfg = prior.Configuration
	}
	copy := awsCfg{}
	if cfg != nil {
		copy = *cfg
	}
	if prior.Outputs != nil {
		if parsed, err := arn.Parse(prior.Outputs.ARN); err == nil && parsed.Region != "" {
			copy.Region = aws.String(parsed.Region)
		}
	}
	return &copy
}

func associationMissing(err error) bool {
	var missing *types.AssociationDoesNotExist
	return errors.As(err, &missing)
}

func (c *associationClient) describe(ctx context.Context, id string) (
	*types.AssociationDescription, error,
) {
	resp, err := c.ssm.DescribeAssociation(ctx, &ssm.DescribeAssociationInput{
		AssociationId: aws.String(id)})
	if associationMissing(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe association: %w", err)
	}
	if resp == nil || resp.AssociationDescription == nil ||
		resp.AssociationDescription.Overview == nil {
		return nil, runtime.ErrNotFound
	}
	return resp.AssociationDescription, nil
}

func (c *associationClient) delete(ctx context.Context, id string) error {
	_, err := c.ssm.DeleteAssociation(ctx, &ssm.DeleteAssociationInput{AssociationId: aws.String(id)})
	if associationMissing(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete association: %w", err)
	}
	return nil
}

func (c *associationClient) read(ctx context.Context, id string) (
	*AssociationResourceOutput, error,
) {
	d, err := c.describe(ctx, id)
	if err != nil {
		return nil, err
	}
	account, err := c.account(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.ssm.ListTagsForResource(ctx, &ssm.ListTagsForResourceInput{
		ResourceId: aws.String(id), ResourceType: types.ResourceTypeForTaggingAssociation})
	if err != nil {
		return nil, fmt.Errorf("list association tags: %w", err)
	}
	out := &AssociationResourceOutput{
		ARN: fmt.Sprintf("arn:%s:ssm:%s:%s:association/%s", partition.Of(c.cfg.Region),
			c.cfg.Region, account, id), AssociationId: id,
		Name: aws.ToString(d.Name), ApplyOnlyAtCronInterval: d.ApplyOnlyAtCronInterval,
		AssociationName:               aws.ToString(d.AssociationName),
		AutomationTargetParameterName: aws.ToString(d.AutomationTargetParameterName),
		CalendarNames:                 associationCalendarSet(&d.CalendarNames),
		ComplianceSeverity:            string(d.ComplianceSeverity),
		DocumentVersion:               aws.ToString(d.DocumentVersion),
		MaxConcurrency:                aws.ToString(d.MaxConcurrency),
		MaxErrors:                     aws.ToString(d.MaxErrors),
		ScheduleExpression:            aws.ToString(d.ScheduleExpression),
		SyncCompliance:                string(d.SyncCompliance),
		Parameters:                    map[string]string{}, Tags: map[string]string{},
	}
	for key, values := range d.Parameters {
		out.Parameters[key] = strings.Join(values, ",")
	}
	for _, target := range d.Targets {
		out.Targets = append(out.Targets, AssociationTarget{Key: aws.ToString(target.Key),
			Values: slices.Clone(target.Values)})
	}
	if d.OutputLocation != nil && d.OutputLocation.S3Location != nil {
		location := d.OutputLocation.S3Location
		out.OutputLocation = &AssociationOutputLocation{
			S3BucketName: aws.ToString(location.OutputS3BucketName),
			S3KeyPrefix:  location.OutputS3KeyPrefix, S3Region: location.OutputS3Region}
	}
	if resp != nil {
		for _, tag := range resp.TagList {
			out.Tags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
		}
	}
	return out, nil
}

func (c *associationClient) account(ctx context.Context) (string, error) {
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
		return "", fmt.Errorf("get association account: %w", err)
	}
	if aws.ToString(response.Account) == "" {
		return "", errors.New("association account is empty")
	}
	return *response.Account, nil
}

func (c *associationClient) syncTags(
	ctx context.Context, id string, current, desired map[string]string,
) error {
	upsert, remove := tagsync.Diff(current, desired)
	if len(remove) > 0 {
		_, err := c.ssm.RemoveTagsFromResource(ctx, &ssm.RemoveTagsFromResourceInput{
			ResourceId: aws.String(id), ResourceType: types.ResourceTypeForTaggingAssociation,
			TagKeys: remove})
		if err != nil {
			return fmt.Errorf("remove association tags: %w", err)
		}
	}
	if len(upsert) > 0 {
		_, err := c.ssm.AddTagsToResource(ctx, &ssm.AddTagsToResourceInput{
			ResourceId: aws.String(id), ResourceType: types.ResourceTypeForTaggingAssociation,
			Tags: parameterTags(upsert)})
		if err != nil {
			return fmt.Errorf("add association tags: %w", err)
		}
	}
	return nil
}

func (r *AssociationResource) coreChanged(old AssociationResource, known *AssociationResourceOutput,
	in *ssm.CreateAssociationInput,
) bool {
	previous, desired := old, *r
	previous.Name, desired.Name = "", ""
	previous.Tags, desired.Tags = nil, nil
	previous.CalendarNames, desired.CalendarNames = nil, nil
	if r.DocumentVersion == nil {
		previous.DocumentVersion = nil
	}
	if r.Parameters == nil {
		previous.Parameters = nil
	}
	if r.Targets == nil {
		previous.Targets = nil
	}
	calendarsEqual := slices.Equal(
		associationCalendarSet(old.CalendarNames), associationCalendarSet(r.CalendarNames))
	if runtime.Changed(previous, desired) || !calendarsEqual {
		return true
	}
	for _, field := range []struct {
		desired *string
		known   string
	}{
		{r.AssociationName, known.AssociationName},
		{r.AutomationTargetParameterName, known.AutomationTargetParameterName},
		{r.ComplianceSeverity, known.ComplianceSeverity}, {r.DocumentVersion, known.DocumentVersion},
		{r.MaxConcurrency, known.MaxConcurrency}, {r.MaxErrors, known.MaxErrors},
		{r.ScheduleExpression, known.ScheduleExpression}, {r.SyncCompliance, known.SyncCompliance},
	} {
		if field.desired != nil && *field.desired != field.known {
			return true
		}
	}
	observed := AssociationResource{CalendarNames: &known.CalendarNames,
		Parameters: &known.Parameters, Targets: &known.Targets, OutputLocation: known.OutputLocation}
	current := observed.prepareRequest()
	return aws.ToBool(r.ApplyOnlyAtCronInterval) != known.ApplyOnlyAtCronInterval ||
		r.CalendarNames != nil && !slices.Equal(in.CalendarNames, current.CalendarNames) ||
		r.Parameters != nil && !reflect.DeepEqual(in.Parameters, current.Parameters) ||
		r.Targets != nil && !reflect.DeepEqual(in.Targets, current.Targets) ||
		r.OutputLocation != nil && !reflect.DeepEqual(in.OutputLocation, current.OutputLocation)
}
