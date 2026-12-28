package s3

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
)

// BucketVersioning is the bucket's versioning configuration. Status is
// Enabled or Suspended; MfaDelete, Enabled or Disabled, requires Mfa with the
// bucket owner's MFA device serial and token. A nil block leaves versioning as
// it is.
type BucketVersioning struct {
	Status    string  `ub:"status"`
	MfaDelete *string `ub:"mfa-delete"`
	Mfa       *string `ub:"mfa,sensitive"`
}

func reconcileVersioning(
	ctx context.Context, client *s3.Client, bucket string, desired, prior *BucketVersioning,
) error {
	return reconcileVersioningWithLock(ctx, client, bucket, desired, prior, false)
}

func reconcileVersioningWithLock(
	ctx context.Context, client *s3.Client, bucket string,
	desired, prior *BucketVersioning, objectLockEnabled bool,
) error {
	if !runtime.Changed(prior, desired) {
		return nil
	}
	if desired == nil && objectLockEnabled {
		return nil
	}
	if desired != nil && objectLockEnabled &&
		desired.Status == string(s3types.BucketVersioningStatusSuspended) {
		return fmt.Errorf(
			"configure bucket versioning: versioning cannot be Suspended with object lock enabled")
	}
	if desired != nil && desired.MfaDelete != nil && ptr.Value(desired.Mfa) == "" {
		return fmt.Errorf("configure bucket versioning: mfa-delete requires mfa")
	}
	if desired == nil && prior != nil &&
		ptr.Value(prior.MfaDelete) == string(s3types.MFADeleteEnabled) {
		return fmt.Errorf("configure bucket versioning: disabling mfa-delete requires mfa")
	}
	status := s3types.BucketVersioningStatusSuspended
	var mfaDelete, mfa *string
	if desired != nil {
		status = s3types.BucketVersioningStatus(desired.Status)
		mfaDelete = desired.MfaDelete
		mfa = desired.Mfa
	}
	cfg := &s3types.VersioningConfiguration{Status: status}
	if mfaDelete != nil {
		cfg.MFADelete = s3types.MFADelete(*mfaDelete)
	}
	return bucketConfigPut(ctx, "versioning", func(ctx context.Context) error {
		_, err := client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
			Bucket:                  aws.String(bucket),
			MFA:                     mfa,
			VersioningConfiguration: cfg,
		})
		return err
	})
}

func enableBucketVersioning(ctx context.Context, client *s3.Client, bucket string) error {
	return bucketConfigPut(ctx, "versioning", func(ctx context.Context) error {
		_, err := client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{
			Bucket: aws.String(bucket),
			VersioningConfiguration: &s3types.VersioningConfiguration{
				Status: s3types.BucketVersioningStatusEnabled,
			},
		})
		return err
	})
}
