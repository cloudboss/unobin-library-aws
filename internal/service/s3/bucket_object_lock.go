package s3

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// BucketObjectLock is the bucket's Object Lock default retention rule. It
// requires object-lock-enabled to be true on the bucket. Mode is GOVERNANCE or
// COMPLIANCE, and the retention takes exactly one of days or years.
type BucketObjectLock struct {
	Rule BucketObjectLockRule `ub:"rule"`
}

type BucketObjectLockRule struct {
	DefaultRetention BucketObjectLockDefaultRetention `ub:"default-retention"`
}

type BucketObjectLockDefaultRetention struct {
	Mode  string `ub:"mode"`
	Days  *int64 `ub:"days"`
	Years *int64 `ub:"years"`
}

// reconcileObjectLock writes or clears the bucket's Object Lock configuration.
// Enabling Object Lock in place or removing a default retention rule sends
// ObjectLockEnabled: Enabled with a nil Rule.
func reconcileObjectLock(
	ctx context.Context, client *s3.Client, bucket string,
	desiredEnabled, priorEnabled bool,
	desired, prior *BucketObjectLock,
) error {
	if !desiredEnabled {
		return nil
	}
	enabling := !priorEnabled && desiredEnabled
	if !enabling && !runtime.Changed(prior, desired) {
		return nil
	}
	cfg := &s3types.ObjectLockConfiguration{
		ObjectLockEnabled: s3types.ObjectLockEnabledEnabled,
	}
	if desired != nil {
		retention := desired.Rule.DefaultRetention
		days, err := bucketInt32("object-lock days", retention.Days, 1)
		if err != nil {
			return err
		}
		years, err := bucketInt32("object-lock years", retention.Years, 1)
		if err != nil {
			return err
		}
		cfg.Rule = &s3types.ObjectLockRule{
			DefaultRetention: &s3types.DefaultRetention{
				Mode:  s3types.ObjectLockRetentionMode(retention.Mode),
				Days:  days,
				Years: years,
			},
		}
	}
	return bucketConfigPut(ctx, "object lock configuration", func(ctx context.Context) error {
		_, err := client.PutObjectLockConfiguration(ctx, &s3.PutObjectLockConfigurationInput{
			Bucket:                  aws.String(bucket),
			ObjectLockConfiguration: cfg,
		})
		return err
	})
}
