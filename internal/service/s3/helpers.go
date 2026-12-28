package s3

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	smithy "github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/cloudboss/unobin/pkg/awscfg"
)

type awsCfg = awscfg.Configuration

const (
	awsGlobalRegion = "aws-global"
	usEast1Region   = "us-east-1"
)

// newClient returns the AWS SDK Go v2 client for s3, configured from cfg.
// It builds an aws.Config via awscfg.Load.
func newClient(ctx context.Context, cfg *awsCfg) (*s3.Client, error) {
	awsCfg, err := awscfg.Load(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return s3ClientFromConfig(awsCfg), nil
}

func newDirectoryBucketClient(ctx context.Context, cfg *awsCfg) (*s3.Client, error) {
	awsCfg, err := awscfg.Load(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return s3ClientFromConfig(directoryBucketAWSConfig(awsCfg)), nil
}

func directoryBucketAWSConfig(awsCfg aws.Config) aws.Config {
	if awsCfg.Region == awsGlobalRegion {
		awsCfg.Region = usEast1Region
	}
	return awsCfg
}

func s3ClientFromConfig(
	awsCfg aws.Config, options ...func(*s3.Options),
) *s3.Client {
	return s3.NewFromConfig(awsCfg, func(o *s3.Options) {
		// A custom endpoint -- LocalStack or another S3-compatible server -- is
		// reached by path (host/bucket), not by the virtual-hosted bucket.host
		// name the default addressing builds, which the endpoint's DNS does not
		// resolve. Real AWS, with no base endpoint set, keeps virtual hosting.
		if awsCfg.BaseEndpoint != nil {
			o.UsePathStyle = true
		}
		for _, apply := range options {
			apply(o)
		}
	})
}

func isHTTPNotFound(err error) bool {
	var respErr *smithyhttp.ResponseError
	return errors.As(err, &respErr) && respErr.HTTPStatusCode() == http.StatusNotFound
}

// isNotFound reports whether err is an AWS API error whose service code is
// one of codes. S3 reports a missing bucket, object, or sub-resource config
// with a service code: some are typed exceptions (NoSuchBucket, NoSuchKey,
// NotFound), others are plain codes (NoSuchBucketPolicy,
// NoSuchPublicAccessBlockConfiguration). Both reach the caller as a
// smithy.APIError, so a resource Read matches the code to turn a read of a
// gone resource into runtime.ErrNotFound.
func isNotFound(err error, codes ...string) bool {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return slices.Contains(codes, apiErr.ErrorCode())
	}
	return false
}

// isOperationAborted reports whether err is S3's OperationAborted. S3
// serializes the configuration operations against a single bucket -- its
// versioning, policy, public access block, and the rest -- and rejects one
// that arrives while another is in progress with this code. Several such
// resources sharing a bucket apply at once, so each retries through it until
// the bucket is free.
func isOperationAborted(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "OperationAborted"
}

func isAccessDenied(err error) bool {
	var apiErr smithy.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode() == "AccessDenied"
}

func bucketInt32(field string, v *int64, minVal int64) (*int32, error) {
	if v == nil {
		return nil, nil
	}
	if *v < minVal || *v > math.MaxInt32 {
		return nil, fmt.Errorf("%s must be between %d and %d, got %d",
			field, minVal, math.MaxInt32, *v)
	}
	n := int32(*v)
	return &n, nil
}
