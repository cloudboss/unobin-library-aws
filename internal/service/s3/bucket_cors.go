package s3

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
)

// corsNotFoundCodes are the S3 codes that mean no CORS configuration is present:
// NoSuchCORSConfiguration on a bucket without one, NoSuchBucket when the bucket
// is gone. A delete that hits either has nothing to remove.
var corsNotFoundCodes = []string{
	"NoSuchBucket",
	"NoSuchCORSConfiguration",
}

// BucketCors is the bucket's cross-origin resource sharing configuration, a
// list of up to 100 rules. A nil block leaves the CORS configuration as it is.
type BucketCors struct {
	Rules []BucketCorsRule `ub:"rules"`
}

// BucketCorsRule is one cross-origin access rule. AllowedMethods and
// AllowedOrigins are required. AllowedMethods values are GET, PUT, POST,
// DELETE, and HEAD; Bucket's Constraints declare the rule.
type BucketCorsRule struct {
	ID             *string   `ub:"id"`
	AllowedHeaders *[]string `ub:"allowed-headers"`
	AllowedMethods []string  `ub:"allowed-methods"`
	AllowedOrigins []string  `ub:"allowed-origins"`
	ExposeHeaders  *[]string `ub:"expose-headers"`
	MaxAgeSeconds  *int64    `ub:"max-age-seconds"`
}

// reconcileCors writes the bucket's CORS configuration when desired differs from
// prior. A removed block (desired nil) is deleted, which clears cross-origin
// access.
func reconcileCors(
	ctx context.Context, client *s3.Client, bucket string,
	desired, prior *BucketCors,
) error {
	if !runtime.Changed(prior, desired) {
		return nil
	}
	if desired == nil {
		return bucketConfigDelete(ctx, "cors", corsNotFoundCodes,
			func(ctx context.Context) error {
				_, err := client.DeleteBucketCors(ctx, &s3.DeleteBucketCorsInput{
					Bucket: aws.String(bucket),
				})
				return err
			})
	}
	rules, err := corsRules(desired.Rules)
	if err != nil {
		return err
	}
	return bucketConfigPut(ctx, "cors", func(ctx context.Context) error {
		_, err := client.PutBucketCors(ctx, &s3.PutBucketCorsInput{
			Bucket: aws.String(bucket),
			CORSConfiguration: &s3types.CORSConfiguration{
				CORSRules: rules,
			},
		})
		return err
	})
}

func corsRules(in []BucketCorsRule) ([]s3types.CORSRule, error) {
	rules := make([]s3types.CORSRule, 0, len(in))
	for _, rule := range in {
		out := s3types.CORSRule{}
		if rule.ID != nil {
			out.ID = rule.ID
		}
		if headers := ptr.Value(rule.AllowedHeaders); len(headers) > 0 {
			out.AllowedHeaders = headers
		}
		if len(rule.AllowedMethods) > 0 {
			out.AllowedMethods = rule.AllowedMethods
		}
		if len(rule.AllowedOrigins) > 0 {
			out.AllowedOrigins = rule.AllowedOrigins
		}
		if headers := ptr.Value(rule.ExposeHeaders); len(headers) > 0 {
			out.ExposeHeaders = headers
		}
		maxAge, err := bucketInt32("cors max-age-seconds", rule.MaxAgeSeconds, 0)
		if err != nil {
			return nil, err
		}
		out.MaxAgeSeconds = maxAge
		rules = append(rules, out)
	}
	return rules, nil
}
