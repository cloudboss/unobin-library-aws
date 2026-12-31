package acm

import (
	"context"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acm"
	"github.com/aws/aws-sdk-go-v2/service/acm/types"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/internal/ptr"
	"github.com/cloudboss/unobin-library-aws/internal/tagsync"
)

func acmeTags(tags []types.Tag) map[string]string {
	out := make(map[string]string, len(tags))
	for _, tag := range tags {
		key := aws.ToString(tag.Key)
		if !strings.HasPrefix(key, "aws:") {
			out[key] = aws.ToString(tag.Value)
		}
	}
	return out
}

func readACMETags(ctx context.Context, client *acm.Client, arn string) (map[string]string, error) {
	out, err := client.ListTagsForResource(ctx, &acm.ListTagsForResourceInput{ResourceArn: &arn})
	if isNotFound(err) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("list tags for %s: %w", arn, err)
	}
	return acmeTags(out.Tags), nil
}

func syncACMETags(
	ctx context.Context, client *acm.Client, arn string,
	current map[string]string, prior, desired *map[string]string,
) error {
	if prior == nil && desired == nil {
		return nil
	}
	upsert, remove := tagsync.Diff(current, ptr.Value(desired))
	if len(remove) > 0 {
		_, err := client.UntagResource(ctx, &acm.UntagResourceInput{
			ResourceArn: &arn, TagKeys: remove,
		})
		if err != nil {
			return fmt.Errorf("untag %s: %w", arn, err)
		}
	}
	if len(upsert) > 0 {
		_, err := client.TagResource(ctx, &acm.TagResourceInput{
			ResourceArn: &arn, Tags: certificateTags(upsert),
		})
		if err != nil {
			return fmt.Errorf("tag %s: %w", arn, err)
		}
	}
	return nil
}
