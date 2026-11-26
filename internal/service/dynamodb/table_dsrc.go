package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	dynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/smithy-go"
	"github.com/cloudboss/unobin/pkg/constraint"
)

// TableDataSource reads a table by name or ARN without changing it. The selector is sent
// unchanged. Additional reads use the returned table name and ARN. Tags use one API page.
type TableDataSource struct {
	Name string `ub:"name"`
}

// TableDataSourceOutput contains table metadata, TTL, continuous backups, and user tags.
// Former sets are sorted lists. Missing billing and class summaries use PROVISIONED and
// STANDARD. Default warm throughput is omitted; optional descriptive blocks stay absent.
type TableDataSourceOutput struct {
	TableName                 string                   `ub:"table-name"`
	TableArn                  string                   `ub:"table-arn"`
	DeletionProtectionEnabled bool                     `ub:"deletion-protection-enabled"`
	AttributeDefinitions      []tableLookupAttribute   `ub:"attribute-definitions"`
	BillingModeSummary        tableLookupBilling       `ub:"billing-mode-summary"`
	ProvisionedThroughput     *tableLookupCapacity     `ub:"provisioned-throughput"`
	HashKey                   string                   `ub:"hash-key"`
	RangeKey                  string                   `ub:"range-key"`
	LocalSecondaryIndexes     []tableLookupLocalIndex  `ub:"local-secondary-indexes"`
	GlobalSecondaryIndexes    []tableLookupGlobalIndex `ub:"global-secondary-indexes"`
	OnDemandThroughput        *tableLookupOnDemand     `ub:"on-demand-throughput"`
	WarmThroughput            *tableLookupWarm         `ub:"warm-throughput"`
	StreamSpecification       tableLookupStream        `ub:"stream-specification"`
	LatestStreamArn           string                   `ub:"latest-stream-arn"`
	LatestStreamLabel         string                   `ub:"latest-stream-label"`
	SSEDescription            *tableLookupSSE          `ub:"sse-description"`
	Replicas                  []tableLookupReplica     `ub:"replicas"`
	TableClassSummary         tableLookupClass         `ub:"table-class-summary"`
	PointInTimeRecovery       tableLookupRecovery      `ub:"point-in-time-recovery"`
	TTL                       tableLookupTTL           `ub:"ttl"`
	Tags                      map[string]string        `ub:"tags"`
}

type tableLookupAttribute struct {
	AttributeName string `ub:"attribute-name"`
	AttributeType string `ub:"attribute-type"`
}

type tableLookupBilling struct {
	BillingMode string `ub:"billing-mode"`
}

type tableLookupCapacity struct {
	ReadCapacityUnits  int64 `ub:"read-capacity-units"`
	WriteCapacityUnits int64 `ub:"write-capacity-units"`
}

type tableLookupLocalIndex struct {
	IndexName  string                 `ub:"index-name"`
	Projection *tableLookupProjection `ub:"projection"`
	RangeKey   string                 `ub:"range-key"`
}

type tableLookupGlobalIndex struct {
	IndexName             string                 `ub:"index-name"`
	KeySchema             []tableLookupKey       `ub:"key-schema"`
	HashKey               string                 `ub:"hash-key"`
	RangeKey              string                 `ub:"range-key"`
	Projection            *tableLookupProjection `ub:"projection"`
	ProvisionedThroughput *tableLookupCapacity   `ub:"provisioned-throughput"`
	OnDemandThroughput    *tableLookupOnDemand   `ub:"on-demand-throughput"`
	WarmThroughput        *tableLookupWarm       `ub:"warm-throughput"`
}

type tableLookupKey struct {
	AttributeName string `ub:"attribute-name"`
	KeyType       string `ub:"key-type"`
}

type tableLookupProjection struct {
	ProjectionType   string   `ub:"projection-type"`
	NonKeyAttributes []string `ub:"non-key-attributes"`
}

type tableLookupOnDemand struct {
	MaxReadRequestUnits  int64 `ub:"max-read-request-units"`
	MaxWriteRequestUnits int64 `ub:"max-write-request-units"`
}

type tableLookupWarm struct {
	ReadUnitsPerSecond  int64 `ub:"read-units-per-second"`
	WriteUnitsPerSecond int64 `ub:"write-units-per-second"`
}

type tableLookupStream struct {
	StreamEnabled  bool   `ub:"stream-enabled"`
	StreamViewType string `ub:"stream-view-type"`
}

type tableLookupSSE struct {
	Enabled         bool   `ub:"enabled"`
	KMSMasterKeyArn string `ub:"kms-master-key-arn"`
}

type tableLookupReplica struct {
	RegionName     string `ub:"region-name"`
	KMSMasterKeyID string `ub:"kms-master-key-id"`
}

type tableLookupClass struct {
	TableClass string `ub:"table-class"`
}

type tableLookupRecovery struct {
	Enabled              bool  `ub:"enabled"`
	RecoveryPeriodInDays int64 `ub:"recovery-period-in-days"`
}

type tableLookupTTL struct {
	Enabled       bool   `ub:"enabled"`
	AttributeName string `ub:"attribute-name"`
}

func (r TableDataSource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.Name, nil)).Message("name is required"),
	}
}

type tableLookupAPI interface {
	DescribeTable(context.Context, *dynamodb.DescribeTableInput,
		...func(*dynamodb.Options)) (*dynamodb.DescribeTableOutput, error)
	DescribeContinuousBackups(context.Context, *dynamodb.DescribeContinuousBackupsInput,
		...func(*dynamodb.Options)) (*dynamodb.DescribeContinuousBackupsOutput, error)
	DescribeTimeToLive(context.Context, *dynamodb.DescribeTimeToLiveInput,
		...func(*dynamodb.Options)) (*dynamodb.DescribeTimeToLiveOutput, error)
	ListTagsOfResource(context.Context, *dynamodb.ListTagsOfResourceInput,
		...func(*dynamodb.Options)) (*dynamodb.ListTagsOfResourceOutput, error)
}

func (r *TableDataSource) Read(
	ctx context.Context, cfg *awsCfg,
) (*TableDataSourceOutput, error) {
	client, err := newClient(ctx, cfg, func(options *dynamodb.Options) {
		options.Retryer = tableLookupRetryer{Retryer: options.Retryer}
	})
	if err != nil {
		return nil, err
	}
	return r.read(ctx, client)
}

func (r *TableDataSource) read(
	ctx context.Context, client tableLookupAPI,
) (*TableDataSourceOutput, error) {
	response, err := client.DescribeTable(ctx, &dynamodb.DescribeTableInput{
		TableName: aws.String(r.Name),
	})
	if err != nil {
		return nil, fmt.Errorf("describe table %q: %w", r.Name, err)
	}
	if response == nil || response.Table == nil {
		return nil, fmt.Errorf("describe table %q: empty response", r.Name)
	}
	table := response.Table
	out := projectTableLookup(table)
	backups, err := client.DescribeContinuousBackups(ctx,
		&dynamodb.DescribeContinuousBackupsInput{TableName: table.TableName})
	if err != nil {
		var apiErr smithy.APIError
		if !errors.As(err, &apiErr) || (apiErr.ErrorCode() != "UnknownOperationException" &&
			apiErr.ErrorCode() != "TableNotFoundException") {
			return nil, fmt.Errorf("describe table continuous backups %q: %w", r.Name, err)
		}
	}
	if backups != nil && backups.ContinuousBackupsDescription != nil {
		recovery := backups.ContinuousBackupsDescription.PointInTimeRecoveryDescription
		if recovery != nil && recovery.PointInTimeRecoveryStatus == "ENABLED" {
			out.PointInTimeRecovery.Enabled = true
			out.PointInTimeRecovery.RecoveryPeriodInDays = int64(
				aws.ToInt32(recovery.RecoveryPeriodInDays))
		}
	}
	ttl, err := client.DescribeTimeToLive(ctx,
		&dynamodb.DescribeTimeToLiveInput{TableName: table.TableName})
	if err != nil {
		return nil, fmt.Errorf("describe table time to live %q: %w", r.Name, err)
	}
	if ttl != nil && ttl.TimeToLiveDescription != nil {
		out.TTL = tableLookupTTL{
			Enabled:       ttl.TimeToLiveDescription.TimeToLiveStatus == "ENABLED",
			AttributeName: aws.ToString(ttl.TimeToLiveDescription.AttributeName),
		}
	}
	if aws.ToString(table.TableArn) != "" {
		tags, err := client.ListTagsOfResource(ctx,
			&dynamodb.ListTagsOfResourceInput{ResourceArn: table.TableArn})
		if err != nil {
			return nil, fmt.Errorf("list table tags %q: %w", r.Name, err)
		}
		if tags != nil {
			for _, tag := range tags.Tags {
				if key := aws.ToString(tag.Key); !strings.HasPrefix(key, "aws:") {
					out.Tags[key] = aws.ToString(tag.Value)
				}
			}
		}
	}
	return out, nil
}
