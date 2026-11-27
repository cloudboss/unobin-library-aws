package lambda

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	lambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/cloudboss/unobin/pkg/constraint"
)

// LayerVersionDataSource reads metadata for a selected or latest Lambda layer version.
type LayerVersionDataSource struct {
	// LayerName selects a layer by name or unversioned ARN.
	LayerName *string `ub:"layer-name"`
	// LayerVersionArn selects a versioned ARN, or the latest version of an unversioned ARN.
	LayerVersionArn *string `ub:"layer-version-arn"`
	// VersionNumber selects an explicit version. Absent or zero selects the latest version.
	VersionNumber          *int64  `ub:"version-number"`
	CompatibleArchitecture *string `ub:"compatible-architecture"`
	CompatibleRuntime      *string `ub:"compatible-runtime"`
}

func (r LayerVersionDataSource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Any(
			constraint.NotEmpty(r.LayerName), constraint.NotEmpty(r.LayerVersionArn),
		)).Message("a nonempty layer-name or layer-version-arn is required"),
		constraint.AtMostOneOf(r.LayerName, r.LayerVersionArn),
		constraint.ForbiddenWith(r.LayerVersionArn, r.VersionNumber,
			r.CompatibleArchitecture, r.CompatibleRuntime),
		constraint.ForbiddenWith(r.VersionNumber, r.CompatibleArchitecture, r.CompatibleRuntime),
		constraint.When(constraint.Present(r.CompatibleArchitecture)).Require(
			constraint.OneOf(r.CompatibleArchitecture, "x86_64", "arm64"),
		).Message("compatible-architecture must be a valid Lambda architecture"),
		constraint.When(constraint.Present(r.CompatibleRuntime)).Require(
			constraint.OneOf(r.CompatibleRuntime,
				"nodejs", "nodejs4.3", "nodejs6.10", "nodejs8.10",
				"nodejs10.x", "nodejs12.x", "nodejs14.x", "nodejs16.x",
				"nodejs18.x", "nodejs20.x", "nodejs22.x", "nodejs24.x",
				"java8", "java8.al2", "java11", "java17", "java21", "java25",
				"python2.7", "python3.6", "python3.7", "python3.8", "python3.9",
				"python3.10", "python3.11", "python3.12", "python3.13", "python3.14",
				"dotnetcore1.0", "dotnetcore2.0", "dotnetcore2.1", "dotnetcore3.1",
				"dotnet6", "dotnet8", "dotnet10", "nodejs4.3-edge", "go1.x",
				"ruby2.5", "ruby2.7", "ruby3.2", "ruby3.3", "ruby3.4", "ruby4.0",
				"provided", "provided.al2", "provided.al2023",
				"java8.al2023", "java11.al2023", "java17.al2023",
			),
		).Message("compatible-runtime must be a valid Lambda runtime"),
	}
}

type LayerVersionDataSourceOutput struct {
	LayerVersionArn         string             `ub:"layer-version-arn"`
	LayerArn                string             `ub:"layer-arn"`
	LayerName               string             `ub:"layer-name"`
	Version                 int64              `ub:"version"`
	CompatibleArchitectures []string           `ub:"compatible-architectures"`
	CompatibleRuntimes      []string           `ub:"compatible-runtimes"`
	CreatedDate             string             `ub:"created-date"`
	Description             string             `ub:"description"`
	LicenseInfo             string             `ub:"license-info"`
	Content                 layerLookupContent `ub:"content"`
}

type layerLookupContent struct {
	CodeSha256               string `ub:"code-sha256"`
	CodeSize                 int64  `ub:"code-size"`
	SigningJobArn            string `ub:"signing-job-arn"`
	SigningProfileVersionArn string `ub:"signing-profile-version-arn"`
}

type layerLookupAPI interface {
	ListLayerVersions(context.Context, *lambda.ListLayerVersionsInput,
		...func(*lambda.Options)) (*lambda.ListLayerVersionsOutput, error)
	GetLayerVersion(context.Context, *lambda.GetLayerVersionInput,
		...func(*lambda.Options)) (*lambda.GetLayerVersionOutput, error)
}

func (r *LayerVersionDataSource) Read(
	ctx context.Context, cfg *awsCfg,
) (*LayerVersionDataSourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.read(ctx, client)
}

func (r *LayerVersionDataSource) read(
	ctx context.Context, client layerLookupAPI,
) (*LayerVersionDataSourceOutput, error) {
	get, list, err := r.prepareLayerLookup()
	if err != nil {
		return nil, err
	}
	if list != nil {
		page, err := client.ListLayerVersions(ctx, list)
		if err != nil {
			if aws.ToString(r.LayerVersionArn) != "" {
				return nil, fmt.Errorf("unable to list layer versions %q "+
					"(if this is a cross-account layer, the ARN must include the version "+
					"number, e.g., :1, :2, etc.): %w", aws.ToString(r.LayerVersionArn), err)
			}
			return nil, fmt.Errorf("list layer versions %q: %w", aws.ToString(list.LayerName), err)
		}
		if page == nil {
			return nil, fmt.Errorf("list layer versions %q: empty response", aws.ToString(list.LayerName))
		}
		if len(page.LayerVersions) == 0 {
			return nil, fmt.Errorf("list layer versions %q: empty result", aws.ToString(list.LayerName))
		}
		get.VersionNumber = aws.Int64(page.LayerVersions[0].Version)
	}
	out, err := client.GetLayerVersion(ctx, get)
	if err != nil {
		return nil, fmt.Errorf("get layer version %q:%d: %w",
			aws.ToString(get.LayerName), aws.ToInt64(get.VersionNumber), err)
	}
	if out == nil || out.Content == nil {
		return nil, fmt.Errorf("get layer version %q:%d: empty result or missing content",
			aws.ToString(get.LayerName), aws.ToInt64(get.VersionNumber))
	}
	name := ""
	if parts := strings.Split(aws.ToString(out.LayerArn), ":"); len(parts) >= 7 {
		name = parts[6]
	}
	return &LayerVersionDataSourceOutput{
		LayerVersionArn: aws.ToString(out.LayerVersionArn), LayerArn: aws.ToString(out.LayerArn),
		LayerName: name, Version: out.Version, CreatedDate: aws.ToString(out.CreatedDate),
		Description: aws.ToString(out.Description), LicenseInfo: aws.ToString(out.LicenseInfo),
		CompatibleArchitectures: normalizedLayerValues[string](out.CompatibleArchitectures),
		CompatibleRuntimes:      normalizedLayerValues[string](out.CompatibleRuntimes),
		Content: layerLookupContent{
			CodeSha256: aws.ToString(out.Content.CodeSha256), CodeSize: out.Content.CodeSize,
			SigningJobArn:            aws.ToString(out.Content.SigningJobArn),
			SigningProfileVersionArn: aws.ToString(out.Content.SigningProfileVersionArn),
		},
	}, nil
}

var (
	layerLookupPartition = regexp.MustCompile(`^aws(-[a-z]+)*$`)
	layerLookupRegion    = regexp.MustCompile(`^[a-z]{2,4}(?:-[a-z]+)+-\d{1,2}$`)
	layerLookupAccount   = regexp.MustCompile(
		`^(aws|aws-managed|third-party|aws-marketplace|partner-managed|\d{12}|cw.{10})$`,
	)
)

func (r *LayerVersionDataSource) prepareLayerLookup() (
	*lambda.GetLayerVersionInput, *lambda.ListLayerVersionsInput, error,
) {
	get := &lambda.GetLayerVersionInput{LayerName: r.LayerName}
	if selector := aws.ToString(r.LayerVersionArn); selector != "" {
		parsed, err := arn.Parse(selector)
		if err != nil || !layerLookupPartition.MatchString(parsed.Partition) ||
			(parsed.Region != "" && !layerLookupRegion.MatchString(parsed.Region)) ||
			(parsed.AccountID != "" && !layerLookupAccount.MatchString(parsed.AccountID)) ||
			parsed.Resource == "" {
			return nil, nil, fmt.Errorf("invalid layer-version-arn %q", selector)
		}
		parts := strings.Split(selector, ":")
		if len(parts) >= 8 {
			if version, err := strconv.ParseInt(parts[7], 10, 64); err == nil {
				get.LayerName = aws.String(strings.Join(parts[:7], ":"))
				get.VersionNumber = aws.Int64(version)
				return get, nil, nil
			}
		}
		get.LayerName = aws.String(selector)
	} else if aws.ToInt64(r.VersionNumber) != 0 {
		get.VersionNumber = r.VersionNumber
		return get, nil, nil
	}
	list := &lambda.ListLayerVersionsInput{LayerName: get.LayerName}
	if aws.ToString(r.LayerVersionArn) == "" {
		list.CompatibleArchitecture = types.Architecture(aws.ToString(r.CompatibleArchitecture))
		list.CompatibleRuntime = types.Runtime(aws.ToString(r.CompatibleRuntime))
	}
	return get, list, nil
}
