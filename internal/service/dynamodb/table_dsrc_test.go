package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	db "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"
)

type tableLookupCall struct {
	Operation string
	Selector  string
}

type tableLookupMock struct {
	calls  []tableLookupCall
	table  *db.DescribeTableOutput
	backup *db.DescribeContinuousBackupsOutput
	ttl    *db.DescribeTimeToLiveOutput
	tags   *db.ListTagsOfResourceOutput
	fail   string
	err    error
}

func (m *tableLookupMock) DescribeTable(
	_ context.Context, in *db.DescribeTableInput, _ ...func(*db.Options),
) (*db.DescribeTableOutput, error) {
	m.calls = append(m.calls, tableLookupCall{"table", aws.ToString(in.TableName)})
	if m.fail == "table" {
		return nil, m.err
	}
	return m.table, nil
}

func (m *tableLookupMock) DescribeContinuousBackups(
	_ context.Context, in *db.DescribeContinuousBackupsInput, _ ...func(*db.Options),
) (*db.DescribeContinuousBackupsOutput, error) {
	m.calls = append(m.calls, tableLookupCall{"backups", aws.ToString(in.TableName)})
	if m.fail == "backups" {
		return m.backup, m.err
	}
	return m.backup, nil
}

func (m *tableLookupMock) DescribeTimeToLive(
	_ context.Context, in *db.DescribeTimeToLiveInput, _ ...func(*db.Options),
) (*db.DescribeTimeToLiveOutput, error) {
	m.calls = append(m.calls, tableLookupCall{"ttl", aws.ToString(in.TableName)})
	if m.fail == "ttl" {
		return nil, m.err
	}
	return m.ttl, nil
}

func (m *tableLookupMock) ListTagsOfResource(
	_ context.Context, in *db.ListTagsOfResourceInput, _ ...func(*db.Options),
) (*db.ListTagsOfResourceOutput, error) {
	m.calls = append(m.calls, tableLookupCall{"tags", aws.ToString(in.ResourceArn)})
	if m.fail == "tags" {
		return nil, m.err
	}
	return m.tags, nil
}

func lookupMock() *tableLookupMock {
	return &tableLookupMock{
		table: &db.DescribeTableOutput{Table: &types.TableDescription{
			TableName: aws.String("returned"), TableArn: aws.String("returned-arn"),
		}},
	}
}

func lookupCalls(selector string) []tableLookupCall {
	return []tableLookupCall{
		{"table", selector}, {"backups", "returned"}, {"ttl", "returned"},
		{"tags", "returned-arn"},
	}
}

func TestTableLookupSelectorsAndDefaults(t *testing.T) {
	for _, selector := range []string{"", " Name!☃ ", "arn:aws:dynamodb:r:a:table/example"} {
		t.Run(selector, func(t *testing.T) {
			mock := lookupMock()
			out, err := (&TableDataSource{Name: selector}).read(t.Context(), mock)
			require.NoError(t, err)
			require.Equal(t, lookupCalls(selector), mock.calls)
			require.Equal(t, &TableDataSourceOutput{
				TableName: "returned", TableArn: "returned-arn",
				BillingModeSummary:     tableLookupBilling{"PROVISIONED"},
				TableClassSummary:      tableLookupClass{"STANDARD"},
				AttributeDefinitions:   []tableLookupAttribute{},
				LocalSecondaryIndexes:  []tableLookupLocalIndex{},
				GlobalSecondaryIndexes: []tableLookupGlobalIndex{},
				Replicas:               []tableLookupReplica{}, Tags: map[string]string{},
			}, out)
		})
	}
}

func TestTableLookupErrorsStopReads(t *testing.T) {
	cause := errors.New("failure")
	for i, operation := range []string{"table", "backups", "ttl", "tags"} {
		t.Run(operation, func(t *testing.T) {
			mock := lookupMock()
			mock.fail, mock.err = operation, cause
			out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
			require.Nil(t, out)
			require.ErrorIs(t, err, cause)
			require.ErrorContains(t, err, "selector")
			require.Equal(t, lookupCalls("selector")[:i+1], mock.calls)
		})
	}
	for _, response := range []*db.DescribeTableOutput{nil, {}} {
		mock := lookupMock()
		mock.table = response
		_, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
		require.ErrorContains(t, err, "describe table \"selector\": empty response")
		require.Equal(t, lookupCalls("selector")[:1], mock.calls)
	}
	missing := &types.ResourceNotFoundException{Message: aws.String("gone")}
	mock := lookupMock()
	mock.fail, mock.err = "table", missing
	_, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
	var typed *types.ResourceNotFoundException
	require.ErrorAs(t, err, &typed)
	require.Equal(t, lookupCalls("selector")[:1], mock.calls)
}

func TestTableLookupBackupCodes(t *testing.T) {
	for _, code := range []string{
		"UnknownOperationException", "TableNotFoundException", "ResourceNotFoundException", "Other",
	} {
		t.Run(code, func(t *testing.T) {
			mock := lookupMock()
			mock.fail = "backups"
			mock.err = &smithy.GenericAPIError{Code: code, Message: "unavailable"}
			out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
			if code == "UnknownOperationException" || code == "TableNotFoundException" {
				require.NoError(t, err)
				require.Equal(t, tableLookupRecovery{}, out.PointInTimeRecovery)
				require.Equal(t, lookupCalls("selector"), mock.calls)
			} else {
				require.ErrorIs(t, err, mock.err)
				require.Equal(t, lookupCalls("selector")[:2], mock.calls)
			}
		})
	}
}

func TestTableLookupTags(t *testing.T) {
	mock := lookupMock()
	mock.tags = &db.ListTagsOfResourceOutput{
		NextToken: aws.String("ignored"),
		Tags: []types.Tag{
			{Key: aws.String("user"), Value: aws.String("first")},
			{Key: aws.String("aws:system"), Value: aws.String("hidden")},
			{Key: aws.String("user"), Value: aws.String("last")},
			{Key: aws.String("empty")}, {},
		},
	}
	out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"user": "last", "empty": "", "": ""}, out.Tags)
	require.Equal(t, lookupCalls("selector"), mock.calls)
	mock = lookupMock()
	mock.table.Table.TableArn = nil
	out, err = (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
	require.NoError(t, err)
	require.Equal(t, map[string]string{}, out.Tags)
	require.Equal(t, lookupCalls("selector")[:3], mock.calls)
}

func TestTableLookupFullProjection(t *testing.T) {
	mock := lookupMock()
	mock.table.Table = &types.TableDescription{
		TableName: aws.String("returned"), TableArn: aws.String("returned-arn"),
		DeletionProtectionEnabled: aws.Bool(true),
		AttributeDefinitions: []types.AttributeDefinition{
			{AttributeName: aws.String("z"), AttributeType: "N"},
			{AttributeName: aws.String("a"), AttributeType: "S"},
		},
		BillingModeSummary: &types.BillingModeSummary{BillingMode: "FUTURE"},
		ProvisionedThroughput: &types.ProvisionedThroughputDescription{
			ReadCapacityUnits: aws.Int64(12),
		},
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String("old"), KeyType: "HASH"},
			{AttributeName: aws.String("a"), KeyType: "HASH"},
			{AttributeName: aws.String("z"), KeyType: "RANGE"},
		},
		LocalSecondaryIndexes: []types.LocalSecondaryIndexDescription{{
			IndexName: aws.String("local"),
			KeySchema: []types.KeySchemaElement{
				{AttributeName: aws.String("ignored"), KeyType: "HASH"},
				{AttributeName: aws.String("old"), KeyType: "RANGE"},
				{AttributeName: aws.String("z"), KeyType: "RANGE"},
			},
		}},
		GlobalSecondaryIndexes: []types.GlobalSecondaryIndexDescription{{
			IndexName: aws.String("global"),
			KeySchema: []types.KeySchemaElement{
				{AttributeName: aws.String("z"), KeyType: "RANGE"},
				{AttributeName: aws.String("a"), KeyType: "HASH"},
			},
			Projection: &types.Projection{
				ProjectionType: "INCLUDE", NonKeyAttributes: []string{"z", "a"},
			},
			ProvisionedThroughput: &types.ProvisionedThroughputDescription{},
			OnDemandThroughput:    &types.OnDemandThroughput{MaxWriteRequestUnits: aws.Int64(-1)},
			WarmThroughput: &types.GlobalSecondaryIndexWarmThroughputDescription{
				ReadUnitsPerSecond: aws.Int64(12000), WriteUnitsPerSecond: aws.Int64(3999),
			},
		}},
		OnDemandThroughput: &types.OnDemandThroughput{MaxReadRequestUnits: aws.Int64(-1)},
		WarmThroughput: &types.TableWarmThroughputDescription{
			ReadUnitsPerSecond: aws.Int64(11999), WriteUnitsPerSecond: aws.Int64(4000),
		},
		StreamSpecification: &types.StreamSpecification{
			StreamEnabled: aws.Bool(true), StreamViewType: "NEW_IMAGE",
		},
		LatestStreamArn: aws.String("stream-arn"), LatestStreamLabel: aws.String("label"),
		SSEDescription: &types.SSEDescription{
			Status: "ENABLED", KMSMasterKeyArn: aws.String("default-key-arn"),
		},
		Replicas: []types.ReplicaDescription{
			{RegionName: aws.String("z"), KMSMasterKeyId: aws.String("default-key-id")},
			{RegionName: aws.String("a")},
		},
		TableClassSummary: &types.TableClassSummary{TableClass: "FUTURE"},
	}
	mock.backup = &db.DescribeContinuousBackupsOutput{
		ContinuousBackupsDescription: &types.ContinuousBackupsDescription{
			PointInTimeRecoveryDescription: &types.PointInTimeRecoveryDescription{
				PointInTimeRecoveryStatus: "ENABLED", RecoveryPeriodInDays: aws.Int32(7),
			},
		},
	}
	mock.ttl = &db.DescribeTimeToLiveOutput{TimeToLiveDescription: &types.TimeToLiveDescription{
		TimeToLiveStatus: "ENABLED", AttributeName: aws.String("expires"),
	}}
	want := &TableDataSourceOutput{
		TableName: "returned", TableArn: "returned-arn", DeletionProtectionEnabled: true,
		AttributeDefinitions:  []tableLookupAttribute{{"a", "S"}, {"z", "N"}},
		BillingModeSummary:    tableLookupBilling{"FUTURE"},
		ProvisionedThroughput: &tableLookupCapacity{12, 0}, HashKey: "a", RangeKey: "z",
		LocalSecondaryIndexes: []tableLookupLocalIndex{{IndexName: "local", RangeKey: "z"}},
		GlobalSecondaryIndexes: []tableLookupGlobalIndex{{
			IndexName: "global", KeySchema: []tableLookupKey{{"z", "RANGE"}, {"a", "HASH"}},
			HashKey: "a", RangeKey: "z",
			Projection:            &tableLookupProjection{"INCLUDE", []string{"z", "a"}},
			ProvisionedThroughput: &tableLookupCapacity{},
			OnDemandThroughput:    &tableLookupOnDemand{0, -1},
			WarmThroughput:        &tableLookupWarm{12000, 3999},
		}},
		OnDemandThroughput:  &tableLookupOnDemand{-1, 0},
		WarmThroughput:      &tableLookupWarm{11999, 4000},
		StreamSpecification: tableLookupStream{true, "NEW_IMAGE"},
		LatestStreamArn:     "stream-arn", LatestStreamLabel: "label",
		SSEDescription:      &tableLookupSSE{true, "default-key-arn"},
		Replicas:            []tableLookupReplica{{"a", ""}, {"z", "default-key-id"}},
		TableClassSummary:   tableLookupClass{"FUTURE"},
		PointInTimeRecovery: tableLookupRecovery{true, 7},
		TTL:                 tableLookupTTL{true, "expires"}, Tags: map[string]string{},
	}
	out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
	require.NoError(t, err)
	require.Equal(t, want, out)
	slices.Reverse(mock.table.Table.AttributeDefinitions)
	slices.Reverse(mock.table.Table.Replicas)
	out, err = (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
	require.NoError(t, err)
	require.Equal(t, want, out)
}

func TestTableLookupKeyCardinality(t *testing.T) {
	for _, tc := range []struct {
		name   string
		keys   []types.KeySchemaElement
		last   string
		single string
	}{
		{name: "nil"}, {name: "empty", keys: []types.KeySchemaElement{}},
		{name: "no match", keys: []types.KeySchemaElement{{KeyType: "OTHER"}}},
		{name: "one", keys: []types.KeySchemaElement{
			{KeyType: "RANGE", AttributeName: aws.String("one")},
		}, last: "one", single: "one"},
		{name: "multiple", keys: []types.KeySchemaElement{
			{KeyType: "RANGE", AttributeName: aws.String("one")},
			{KeyType: "RANGE", AttributeName: aws.String("two")},
		}, last: "two"},
		{name: "nil overwrite", keys: []types.KeySchemaElement{
			{KeyType: "RANGE", AttributeName: aws.String("one")}, {KeyType: "RANGE"},
		}},
		{name: "empty overwrite", keys: []types.KeySchemaElement{
			{KeyType: "RANGE", AttributeName: aws.String("one")},
			{KeyType: "RANGE", AttributeName: aws.String("")},
		}},
		{name: "sole nil", keys: []types.KeySchemaElement{{KeyType: "RANGE"}}},
		{name: "sole empty", keys: []types.KeySchemaElement{
			{KeyType: "RANGE", AttributeName: aws.String("")},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, keyType := range []types.KeyType{"HASH", "RANGE"} {
				keys := slices.Clone(tc.keys)
				for i := range keys {
					if keys[i].KeyType == "RANGE" {
						keys[i].KeyType = keyType
					}
				}
				mock := lookupMock()
				mock.table.Table.KeySchema = keys
				mock.table.Table.LocalSecondaryIndexes = []types.LocalSecondaryIndexDescription{
					{KeySchema: keys},
				}
				mock.table.Table.GlobalSecondaryIndexes = []types.GlobalSecondaryIndexDescription{
					{KeySchema: keys},
				}
				out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
				require.NoError(t, err)
				if keyType == "HASH" {
					require.Equal(t, tc.last, out.HashKey)
					require.Empty(t, out.LocalSecondaryIndexes[0].RangeKey)
					require.Equal(t, tc.single, out.GlobalSecondaryIndexes[0].HashKey)
				} else {
					require.Equal(t, tc.last, out.RangeKey)
					require.Equal(t, tc.last, out.LocalSecondaryIndexes[0].RangeKey)
					require.Equal(t, tc.single, out.GlobalSecondaryIndexes[0].RangeKey)
				}
			}
		})
	}
}

func TestTableLookupWarmBoundaries(t *testing.T) {
	for _, tc := range []struct {
		read, write *int64
		want        *tableLookupWarm
	}{
		{}, {aws.Int64(12000), aws.Int64(4000), nil},
		{aws.Int64(11999), aws.Int64(3999), nil},
		{aws.Int64(12000), aws.Int64(3999), &tableLookupWarm{12000, 3999}},
		{aws.Int64(11999), aws.Int64(4000), &tableLookupWarm{11999, 4000}},
		{aws.Int64(12001), aws.Int64(3999), &tableLookupWarm{12001, 3999}},
		{aws.Int64(11999), aws.Int64(4001), &tableLookupWarm{11999, 4001}},
		{nil, aws.Int64(4001), &tableLookupWarm{0, 4001}},
		{aws.Int64(12001), nil, &tableLookupWarm{12001, 0}},
	} {
		mock := lookupMock()
		mock.table.Table.WarmThroughput = &types.TableWarmThroughputDescription{
			ReadUnitsPerSecond: tc.read, WriteUnitsPerSecond: tc.write,
		}
		mock.table.Table.GlobalSecondaryIndexes = []types.GlobalSecondaryIndexDescription{{
			WarmThroughput: &types.GlobalSecondaryIndexWarmThroughputDescription{
				ReadUnitsPerSecond: tc.read, WriteUnitsPerSecond: tc.write,
			},
		}}
		out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
		require.NoError(t, err)
		require.Equal(t, tc.want, out.WarmThroughput)
		require.Equal(t, tc.want, out.GlobalSecondaryIndexes[0].WarmThroughput)
	}
}

func TestTableLookupStatusesAndPartialBlocks(t *testing.T) {
	for _, status := range []string{
		"", "DISABLED", "DISABLING", "ENABLING", "UPDATING", "ENABLED", "FUTURE",
	} {
		mock := lookupMock()
		mock.table.Table.SSEDescription = &types.SSEDescription{Status: types.SSEStatus(status)}
		mock.table.Table.BillingModeSummary = &types.BillingModeSummary{}
		mock.table.Table.TableClassSummary = &types.TableClassSummary{}
		mock.table.Table.StreamSpecification = &types.StreamSpecification{}
		mock.backup = &db.DescribeContinuousBackupsOutput{
			ContinuousBackupsDescription: &types.ContinuousBackupsDescription{
				PointInTimeRecoveryDescription: &types.PointInTimeRecoveryDescription{
					PointInTimeRecoveryStatus: types.PointInTimeRecoveryStatus(status),
					RecoveryPeriodInDays:      aws.Int32(35),
				},
			},
		}
		mock.ttl = &db.DescribeTimeToLiveOutput{
			TimeToLiveDescription: &types.TimeToLiveDescription{
				TimeToLiveStatus: types.TimeToLiveStatus(status), AttributeName: aws.String("ttl"),
			},
		}
		out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
		require.NoError(t, err)
		require.Equal(t, &tableLookupSSE{Enabled: status == "ENABLED"}, out.SSEDescription)
		require.Equal(t, tableLookupTTL{status == "ENABLED", "ttl"}, out.TTL)
		period := int64(0)
		if status == "ENABLED" {
			period = 35
		}
		require.Equal(t, tableLookupRecovery{status == "ENABLED", period}, out.PointInTimeRecovery)
		require.Equal(t, tableLookupBilling{}, out.BillingModeSummary)
		require.Equal(t, tableLookupClass{}, out.TableClassSummary)
		require.Equal(t, tableLookupStream{}, out.StreamSpecification)
	}
	for _, backups := range []*db.DescribeContinuousBackupsOutput{
		nil, {}, {ContinuousBackupsDescription: &types.ContinuousBackupsDescription{}},
	} {
		mock := lookupMock()
		mock.backup, mock.ttl = backups, &db.DescribeTimeToLiveOutput{}
		out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
		require.NoError(t, err)
		require.Equal(t, tableLookupRecovery{}, out.PointInTimeRecovery)
		require.Equal(t, tableLookupTTL{}, out.TTL)
	}
}

func TestTableLookupDeterministicSetsAndEmptyMembers(t *testing.T) {
	mock := lookupMock()
	table := mock.table.Table
	table.AttributeDefinitions = []types.AttributeDefinition{
		{AttributeName: aws.String("z"), AttributeType: "S"}, {},
	}
	table.LocalSecondaryIndexes = []types.LocalSecondaryIndexDescription{
		{IndexName: aws.String("z"), Projection: &types.Projection{}}, {},
	}
	table.GlobalSecondaryIndexes = []types.GlobalSecondaryIndexDescription{
		{IndexName: aws.String("z"), Projection: &types.Projection{}}, {},
	}
	table.Replicas = []types.ReplicaDescription{{RegionName: aws.String("z")}, {}}
	for range 2 {
		out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
		require.NoError(t, err)
		require.Equal(t, []tableLookupAttribute{{}, {"z", "S"}}, out.AttributeDefinitions)
		require.Equal(t, []tableLookupLocalIndex{
			{}, {IndexName: "z", Projection: &tableLookupProjection{NonKeyAttributes: []string{}}},
		}, out.LocalSecondaryIndexes)
		require.Equal(t, []tableLookupGlobalIndex{
			{KeySchema: []tableLookupKey{}},
			{IndexName: "z", KeySchema: []tableLookupKey{},
				Projection: &tableLookupProjection{NonKeyAttributes: []string{}}},
		}, out.GlobalSecondaryIndexes)
		require.Equal(t, []tableLookupReplica{{}, {RegionName: "z"}}, out.Replicas)
		slices.Reverse(table.AttributeDefinitions)
		slices.Reverse(table.LocalSecondaryIndexes)
		slices.Reverse(table.GlobalSecondaryIndexes)
		slices.Reverse(table.Replicas)
	}
}

func TestTableLookupBackupAllowedErrorRetainsResponse(t *testing.T) {
	for _, cause := range []error{
		&types.TableNotFoundException{},
		fmt.Errorf("wrapped: %w", &smithy.GenericAPIError{Code: "UnknownOperationException"}),
	} {
		mock := lookupMock()
		mock.fail, mock.err = "backups", cause
		mock.backup = &db.DescribeContinuousBackupsOutput{
			ContinuousBackupsDescription: &types.ContinuousBackupsDescription{
				PointInTimeRecoveryDescription: &types.PointInTimeRecoveryDescription{
					PointInTimeRecoveryStatus: "ENABLED", RecoveryPeriodInDays: aws.Int32(1),
				},
			},
		}
		out, err := (&TableDataSource{Name: "selector"}).read(t.Context(), mock)
		require.NoError(t, err)
		require.Equal(t, tableLookupRecovery{true, 1}, out.PointInTimeRecovery)
		require.Equal(t, lookupCalls("selector"), mock.calls)
	}
}
