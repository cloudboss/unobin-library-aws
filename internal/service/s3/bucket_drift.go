package s3

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
)

type BucketObservedPublicAccessBlock struct {
	BlockPublicAcls       bool `ub:"block-public-acls"`
	BlockPublicPolicy     bool `ub:"block-public-policy"`
	IgnorePublicAcls      bool `ub:"ignore-public-acls"`
	RestrictPublicBuckets bool `ub:"restrict-public-buckets"`
}

type BucketObservedVersioning struct {
	Status    string `ub:"status"`
	MfaDelete string `ub:"mfa-delete"`
}

type BucketObservedEncryption struct {
	SSEAlgorithm     string `ub:"sse-algorithm"`
	KMSMasterKeyID   string `ub:"kms-master-key-id"`
	BucketKeyEnabled bool   `ub:"bucket-key-enabled"`
}

type BucketObservedObjectLock struct {
	Enabled bool   `ub:"enabled"`
	Mode    string `ub:"mode"`
	Days    int64  `ub:"days"`
	Years   int64  `ub:"years"`
}

func (r *BucketResource) readManagedConfig(
	ctx context.Context, client *s3.Client, out *BucketResourceOutput,
) error {
	if r.Tags != nil {
		tags, err := r.readObservedTags(ctx, client)
		if err != nil {
			return err
		}
		out.ObservedTags = tags
	}
	if r.Versioning != nil {
		v, err := readObservedVersioning(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedVersioning = v
	}
	if r.PublicAccessBlock != nil {
		pab, err := readObservedPublicAccessBlock(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedPublicAccessBlock = pab
	}
	if r.OwnershipControls != nil {
		oc, err := readObservedOwnershipControls(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedOwnershipControls = oc
	}
	if r.Accelerate != nil {
		acc, err := readObservedAccelerate(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedAccelerate = acc
	}
	if r.Encryption != nil {
		enc, err := readObservedEncryption(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedEncryption = enc
	}
	if r.Cors != nil {
		cors, err := readObservedCors(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedCors = cors
	}
	if r.Website != nil {
		web, err := readObservedWebsite(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedWebsite = web
	}
	if r.Logging != nil {
		logCfg, err := readObservedLogging(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedLogging = logCfg
	}
	if r.Lifecycle != nil {
		lc, err := readObservedLifecycle(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedLifecycle = lc
	}
	if ptr.Value(r.ObjectLockEnabled) || r.ObjectLock != nil {
		ol, err := readObservedObjectLock(ctx, client, r.Bucket)
		if err != nil {
			return err
		}
		out.ObservedObjectLock = ol
	}
	return nil
}

func (r *BucketResource) readObservedTags(
	ctx context.Context, client *s3.Client,
) (*map[string]string, error) {
	raw, err := r.readTags(ctx, client)
	if err != nil {
		return nil, err
	}
	user := make(map[string]string, len(raw))
	for k, v := range raw {
		if !strings.HasPrefix(k, "aws:") {
			user[k] = v
		}
	}
	return &user, nil
}

func readObservedVersioning(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketObservedVersioning, error) {
	resp, err := client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		return nil, fmt.Errorf("get bucket versioning %s: %w", bucket, err)
	}
	if resp == nil || (resp.Status == "" && resp.MFADelete == "") {
		return nil, nil
	}
	return &BucketObservedVersioning{
		Status:    string(resp.Status),
		MfaDelete: string(resp.MFADelete),
	}, nil
}

func readObservedPublicAccessBlock(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketObservedPublicAccessBlock, error) {
	resp, err := client.GetPublicAccessBlock(ctx, &s3.GetPublicAccessBlockInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		if isNotFound(err, pabNotFoundCodes...) || isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket public access block %s: %w", bucket, err)
	}
	if resp == nil || resp.PublicAccessBlockConfiguration == nil {
		return nil, nil
	}
	c := resp.PublicAccessBlockConfiguration
	return &BucketObservedPublicAccessBlock{
		BlockPublicAcls:       aws.ToBool(c.BlockPublicAcls),
		BlockPublicPolicy:     aws.ToBool(c.BlockPublicPolicy),
		IgnorePublicAcls:      aws.ToBool(c.IgnorePublicAcls),
		RestrictPublicBuckets: aws.ToBool(c.RestrictPublicBuckets),
	}, nil
}

func readObservedOwnershipControls(
	ctx context.Context, client *s3.Client, bucket string,
) (*string, error) {
	resp, err := client.GetBucketOwnershipControls(ctx, &s3.GetBucketOwnershipControlsInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		if isNotFound(err, ownershipControlsNotFoundCodes...) || isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket ownership controls %s: %w", bucket, err)
	}
	if resp == nil || resp.OwnershipControls == nil || len(resp.OwnershipControls.Rules) == 0 {
		return nil, nil
	}
	v := string(resp.OwnershipControls.Rules[0].ObjectOwnership)
	return &v, nil
}

func readObservedAccelerate(
	ctx context.Context, client *s3.Client, bucket string,
) (*string, error) {
	resp, err := client.GetBucketAccelerateConfiguration(
		ctx, &s3.GetBucketAccelerateConfigurationInput{
			Bucket: aws.String(bucket),
		})
	if err != nil {
		return nil, fmt.Errorf("get bucket accelerate %s: %w", bucket, err)
	}
	if resp == nil || resp.Status == "" {
		return nil, nil
	}
	v := string(resp.Status)
	return &v, nil
}

func readObservedEncryption(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketObservedEncryption, error) {
	resp, err := client.GetBucketEncryption(ctx, &s3.GetBucketEncryptionInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		if isNotFound(err, encryptionNotFoundCodes...) || isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket encryption %s: %w", bucket, err)
	}
	if resp == nil || resp.ServerSideEncryptionConfiguration == nil ||
		len(resp.ServerSideEncryptionConfiguration.Rules) == 0 {
		return nil, nil
	}
	rule := resp.ServerSideEncryptionConfiguration.Rules[0]
	out := &BucketObservedEncryption{
		BucketKeyEnabled: aws.ToBool(rule.BucketKeyEnabled),
	}
	if rule.ApplyServerSideEncryptionByDefault != nil {
		out.SSEAlgorithm = string(rule.ApplyServerSideEncryptionByDefault.SSEAlgorithm)
		out.KMSMasterKeyID = aws.ToString(rule.ApplyServerSideEncryptionByDefault.KMSMasterKeyID)
	}
	return out, nil
}

func readObservedCors(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketCors, error) {
	resp, err := client.GetBucketCors(ctx, &s3.GetBucketCorsInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		if isNotFound(err, corsNotFoundCodes...) || isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket cors %s: %w", bucket, err)
	}
	if resp == nil || len(resp.CORSRules) == 0 {
		return nil, nil
	}
	rules := make([]BucketCorsRule, 0, len(resp.CORSRules))
	for _, rule := range resp.CORSRules {
		out := BucketCorsRule{
			ID:             rule.ID,
			AllowedMethods: rule.AllowedMethods,
			AllowedOrigins: rule.AllowedOrigins,
		}
		if len(rule.AllowedHeaders) > 0 {
			headers := rule.AllowedHeaders
			out.AllowedHeaders = &headers
		}
		if len(rule.ExposeHeaders) > 0 {
			headers := rule.ExposeHeaders
			out.ExposeHeaders = &headers
		}
		if rule.MaxAgeSeconds != nil {
			v := int64(*rule.MaxAgeSeconds)
			out.MaxAgeSeconds = &v
		}
		rules = append(rules, out)
	}
	return &BucketCors{Rules: rules}, nil
}

func readObservedWebsite(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketWebsite, error) {
	resp, err := client.GetBucketWebsite(ctx, &s3.GetBucketWebsiteInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		if isNotFound(err, websiteNotFoundCodes...) || isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket website %s: %w", bucket, err)
	}
	if resp == nil {
		return nil, nil
	}
	out := &BucketWebsite{}
	if resp.IndexDocument != nil {
		out.IndexDocument = &BucketWebsiteIndexDocument{
			Suffix: aws.ToString(resp.IndexDocument.Suffix),
		}
	}
	if resp.ErrorDocument != nil {
		out.ErrorDocument = &BucketWebsiteErrorDocument{
			Key: aws.ToString(resp.ErrorDocument.Key),
		}
	}
	if resp.RedirectAllRequestsTo != nil {
		red := &BucketWebsiteRedirectAll{
			HostName: aws.ToString(resp.RedirectAllRequestsTo.HostName),
		}
		if resp.RedirectAllRequestsTo.Protocol != "" {
			p := string(resp.RedirectAllRequestsTo.Protocol)
			red.Protocol = &p
		}
		out.RedirectAllRequestsTo = red
	}
	if len(resp.RoutingRules) > 0 {
		rules := make([]BucketWebsiteRoutingRule, 0, len(resp.RoutingRules))
		for _, rule := range resp.RoutingRules {
			var cond *BucketWebsiteCondition
			if rule.Condition != nil {
				cond = &BucketWebsiteCondition{
					HTTPErrorCodeReturnedEquals: rule.Condition.HttpErrorCodeReturnedEquals,
					KeyPrefixEquals:             rule.Condition.KeyPrefixEquals,
				}
			}
			var red *BucketWebsiteRedirect
			if rule.Redirect != nil {
				red = &BucketWebsiteRedirect{
					HostName:             rule.Redirect.HostName,
					HTTPRedirectCode:     rule.Redirect.HttpRedirectCode,
					ReplaceKeyPrefixWith: rule.Redirect.ReplaceKeyPrefixWith,
					ReplaceKeyWith:       rule.Redirect.ReplaceKeyWith,
				}
				if rule.Redirect.Protocol != "" {
					p := string(rule.Redirect.Protocol)
					red.Protocol = &p
				}
			}
			rules = append(rules, BucketWebsiteRoutingRule{
				Condition: cond,
				Redirect:  red,
			})
		}
		out.RoutingRules = &rules
	}
	return out, nil
}

func readObservedLogging(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketLogging, error) {
	resp, err := client.GetBucketLogging(ctx, &s3.GetBucketLoggingInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		return nil, fmt.Errorf("get bucket logging %s: %w", bucket, err)
	}
	if resp == nil || resp.LoggingEnabled == nil {
		return nil, nil
	}
	le := resp.LoggingEnabled
	out := &BucketLogging{
		TargetBucket: aws.ToString(le.TargetBucket),
		TargetPrefix: aws.ToString(le.TargetPrefix),
	}
	if len(le.TargetGrants) > 0 {
		grants := make([]BucketLoggingTargetGrant, 0, len(le.TargetGrants))
		for _, g := range le.TargetGrants {
			var grantee *BucketLoggingGrantee
			if g.Grantee != nil {
				grantee = &BucketLoggingGrantee{
					Type:         string(g.Grantee.Type),
					EmailAddress: g.Grantee.EmailAddress,
					ID:           g.Grantee.ID,
					URI:          g.Grantee.URI,
				}
			}
			grants = append(grants, BucketLoggingTargetGrant{
				Grantee:    grantee,
				Permission: string(g.Permission),
			})
		}
		out.TargetGrants = &grants
	}
	if le.TargetObjectKeyFormat != nil {
		kf := &BucketLoggingTargetObjectKeyFormat{}
		if le.TargetObjectKeyFormat.PartitionedPrefix != nil {
			kf.PartitionedPrefix = &BucketLoggingPartitionedPrefix{
				PartitionDateSource: string(
					le.TargetObjectKeyFormat.PartitionedPrefix.PartitionDateSource),
			}
		}
		if le.TargetObjectKeyFormat.SimplePrefix != nil {
			kf.SimplePrefix = new(true)
		}
		out.TargetObjectKeyFormat = kf
	}
	return out, nil
}

func readObservedLifecycle(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketLifecycle, error) {
	resp, err := client.GetBucketLifecycleConfiguration(
		ctx, &s3.GetBucketLifecycleConfigurationInput{
			Bucket: aws.String(bucket),
		})
	if err != nil {
		if isNotFound(err, lifecycleNotFoundCodes...) || isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket lifecycle %s: %w", bucket, err)
	}
	if resp == nil || len(resp.Rules) == 0 {
		return nil, nil
	}
	rules := make([]BucketLifecycleRule, 0, len(resp.Rules))
	for _, rule := range resp.Rules {
		out := BucketLifecycleRule{
			ID:     aws.ToString(rule.ID),
			Status: string(rule.Status),
		}
		if f := observedLifecycleFilter(rule.Filter); f != nil {
			out.Filter = f
		}
		if rule.Expiration != nil {
			exp := &BucketLifecycleExpiration{
				ExpiredObjectDeleteMarker: rule.Expiration.ExpiredObjectDeleteMarker,
			}
			if rule.Expiration.Date != nil {
				s := rule.Expiration.Date.UTC().Format(time.RFC3339)
				exp.Date = &s
			}
			if rule.Expiration.Days != nil {
				d := int64(*rule.Expiration.Days)
				exp.Days = &d
			}
			out.Expiration = exp
		}
		if len(rule.Transitions) > 0 {
			trs := make([]BucketLifecycleTransition, 0, len(rule.Transitions))
			for _, tr := range rule.Transitions {
				t := BucketLifecycleTransition{StorageClass: string(tr.StorageClass)}
				if tr.Date != nil {
					s := tr.Date.UTC().Format(time.RFC3339)
					t.Date = &s
				}
				if tr.Days != nil {
					d := int64(*tr.Days)
					t.Days = &d
				}
				trs = append(trs, t)
			}
			out.Transitions = &trs
		}
		if rule.NoncurrentVersionExpiration != nil {
			nc := &BucketLifecycleNCExpiration{}
			if rule.NoncurrentVersionExpiration.NoncurrentDays != nil {
				d := int64(*rule.NoncurrentVersionExpiration.NoncurrentDays)
				nc.NoncurrentDays = &d
			}
			if rule.NoncurrentVersionExpiration.NewerNoncurrentVersions != nil {
				n := int64(*rule.NoncurrentVersionExpiration.NewerNoncurrentVersions)
				nc.NewerNoncurrentVersions = &n
			}
			out.NoncurrentVersionExpiration = nc
		}
		if len(rule.NoncurrentVersionTransitions) > 0 {
			trs := make([]BucketLifecycleNCTransition, 0, len(rule.NoncurrentVersionTransitions))
			for _, tr := range rule.NoncurrentVersionTransitions {
				t := BucketLifecycleNCTransition{StorageClass: string(tr.StorageClass)}
				if tr.NoncurrentDays != nil {
					d := int64(*tr.NoncurrentDays)
					t.NoncurrentDays = &d
				}
				if tr.NewerNoncurrentVersions != nil {
					n := int64(*tr.NewerNoncurrentVersions)
					t.NewerNoncurrentVersions = &n
				}
				trs = append(trs, t)
			}
			out.NoncurrentVersionTransitions = &trs
		}
		if rule.AbortIncompleteMultipartUpload != nil {
			ab := &BucketLifecycleAbortUpload{}
			if rule.AbortIncompleteMultipartUpload.DaysAfterInitiation != nil {
				d := int64(*rule.AbortIncompleteMultipartUpload.DaysAfterInitiation)
				ab.DaysAfterInitiation = &d
			}
			out.AbortIncompleteMultipartUpload = ab
		}
		rules = append(rules, out)
	}
	return &BucketLifecycle{Rules: rules}, nil
}

func observedLifecycleFilter(in *s3types.LifecycleRuleFilter) *BucketLifecycleFilter {
	if in == nil {
		return nil
	}
	out := &BucketLifecycleFilter{
		Prefix:                in.Prefix,
		ObjectSizeGreaterThan: in.ObjectSizeGreaterThan,
		ObjectSizeLessThan:    in.ObjectSizeLessThan,
	}
	if in.Tag != nil {
		out.Tag = &BucketLifecycleTag{
			Key:   aws.ToString(in.Tag.Key),
			Value: aws.ToString(in.Tag.Value),
		}
	}
	if in.And != nil {
		and := &BucketLifecycleAnd{
			Prefix:                in.And.Prefix,
			ObjectSizeGreaterThan: in.And.ObjectSizeGreaterThan,
			ObjectSizeLessThan:    in.And.ObjectSizeLessThan,
		}
		if len(in.And.Tags) > 0 {
			tags := make(map[string]string, len(in.And.Tags))
			for _, t := range in.And.Tags {
				tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
			}
			and.Tags = &tags
		}
		out.And = and
	}
	if out.Prefix == nil && out.Tag == nil &&
		out.ObjectSizeGreaterThan == nil && out.ObjectSizeLessThan == nil && out.And == nil {
		return nil
	}
	return out
}

func readObservedObjectLock(
	ctx context.Context, client *s3.Client, bucket string,
) (*BucketObservedObjectLock, error) {
	resp, err := client.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		if isNotFound(err, "NoSuchBucket", "ObjectLockConfigurationNotFoundError") ||
			isHTTPNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get bucket object lock %s: %w", bucket, err)
	}
	if resp == nil || resp.ObjectLockConfiguration == nil {
		return nil, nil
	}
	out := &BucketObservedObjectLock{
		Enabled: resp.ObjectLockConfiguration.ObjectLockEnabled == s3types.ObjectLockEnabledEnabled,
	}
	if resp.ObjectLockConfiguration.Rule != nil &&
		resp.ObjectLockConfiguration.Rule.DefaultRetention != nil {
		dr := resp.ObjectLockConfiguration.Rule.DefaultRetention
		out.Mode = string(dr.Mode)
		out.Days = int64(aws.ToInt32(dr.Days))
		out.Years = int64(aws.ToInt32(dr.Years))
	}
	return out, nil
}

func (r *BucketResource) tagsDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Tags == nil {
		return false
	}
	if observed.ObservedTags == nil {
		return len(*r.Tags) > 0
	}
	return !maps.Equal(*observed.ObservedTags, *r.Tags)
}

func (r *BucketResource) versioningDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Versioning == nil {
		return false
	}
	if observed.ObservedVersioning == nil {
		return true
	}
	if observed.ObservedVersioning.Status != r.Versioning.Status {
		return true
	}
	if r.Versioning.MfaDelete != nil &&
		observed.ObservedVersioning.MfaDelete != *r.Versioning.MfaDelete {
		return true
	}
	return false
}

func (r *BucketResource) publicAccessBlockDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.PublicAccessBlock == nil {
		return false
	}
	if observed.ObservedPublicAccessBlock == nil {
		return true
	}
	want := BucketObservedPublicAccessBlock{
		BlockPublicAcls:       ptr.Value(r.PublicAccessBlock.BlockPublicAcls),
		BlockPublicPolicy:     ptr.Value(r.PublicAccessBlock.BlockPublicPolicy),
		IgnorePublicAcls:      ptr.Value(r.PublicAccessBlock.IgnorePublicAcls),
		RestrictPublicBuckets: ptr.Value(r.PublicAccessBlock.RestrictPublicBuckets),
	}
	return *observed.ObservedPublicAccessBlock != want
}

func (r *BucketResource) ownershipControlsDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.OwnershipControls == nil {
		return false
	}
	return ptr.Value(observed.ObservedOwnershipControls) != r.OwnershipControls.ObjectOwnership
}

func (r *BucketResource) accelerateDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Accelerate == nil {
		return false
	}
	return ptr.Value(observed.ObservedAccelerate) != r.Accelerate.Status
}

func (r *BucketResource) encryptionDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Encryption == nil {
		return false
	}
	if observed.ObservedEncryption == nil {
		return true
	}
	if observed.ObservedEncryption.SSEAlgorithm != r.Encryption.SSEAlgorithm {
		return true
	}
	if r.Encryption.KMSMasterKeyID != nil &&
		observed.ObservedEncryption.KMSMasterKeyID != *r.Encryption.KMSMasterKeyID {
		return true
	}
	if r.Encryption.BucketKeyEnabled != nil &&
		observed.ObservedEncryption.BucketKeyEnabled != *r.Encryption.BucketKeyEnabled {
		return true
	}
	return false
}

func (r *BucketResource) corsDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Cors == nil {
		return false
	}
	return !reflect.DeepEqual(observed.ObservedCors, r.Cors)
}

func (r *BucketResource) websiteDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Website == nil {
		return false
	}
	return !reflect.DeepEqual(observed.ObservedWebsite, r.Website)
}

func (r *BucketResource) loggingDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Logging == nil {
		return false
	}
	return !reflect.DeepEqual(observed.ObservedLogging, r.Logging)
}

func (r *BucketResource) lifecycleDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || r.Lifecycle == nil {
		return false
	}
	return !reflect.DeepEqual(observed.ObservedLifecycle, r.Lifecycle)
}

func (r *BucketResource) objectLockDrifted(observed *BucketResourceOutput) bool {
	if observed == nil || !ptr.Value(r.ObjectLockEnabled) {
		return false
	}
	if observed.ObservedObjectLock == nil || !observed.ObservedObjectLock.Enabled {
		return true
	}
	if r.ObjectLock == nil {
		return observed.ObservedObjectLock.Mode != "" ||
			observed.ObservedObjectLock.Days != 0 ||
			observed.ObservedObjectLock.Years != 0
	}
	dr := r.ObjectLock.Rule.DefaultRetention
	return observed.ObservedObjectLock.Mode != dr.Mode ||
		observed.ObservedObjectLock.Days != ptr.Value(dr.Days) ||
		observed.ObservedObjectLock.Years != ptr.Value(dr.Years)
}
