package dynamodb

import (
	"encoding/json"
	"sort"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func projectTableLookup(table *types.TableDescription) *TableDataSourceOutput {
	out := &TableDataSourceOutput{
		TableName: aws.ToString(table.TableName), TableArn: aws.ToString(table.TableArn),
		DeletionProtectionEnabled: aws.ToBool(table.DeletionProtectionEnabled),
		AttributeDefinitions:      []tableLookupAttribute{},
		BillingModeSummary:        tableLookupBilling{"PROVISIONED"},
		ProvisionedThroughput:     lookupCapacity(table.ProvisionedThroughput),
		LocalSecondaryIndexes:     []tableLookupLocalIndex{},
		GlobalSecondaryIndexes:    []tableLookupGlobalIndex{},
		OnDemandThroughput:        lookupOnDemand(table.OnDemandThroughput),
		LatestStreamArn:           aws.ToString(table.LatestStreamArn),
		LatestStreamLabel:         aws.ToString(table.LatestStreamLabel),
		Replicas:                  []tableLookupReplica{},
		TableClassSummary:         tableLookupClass{"STANDARD"},
		Tags:                      map[string]string{},
	}
	if table.BillingModeSummary != nil {
		out.BillingModeSummary.BillingMode = string(table.BillingModeSummary.BillingMode)
	}
	if table.TableClassSummary != nil {
		out.TableClassSummary.TableClass = string(table.TableClassSummary.TableClass)
	}
	for _, attribute := range table.AttributeDefinitions {
		out.AttributeDefinitions = append(out.AttributeDefinitions, tableLookupAttribute{
			aws.ToString(attribute.AttributeName), string(attribute.AttributeType),
		})
	}
	for _, key := range table.KeySchema {
		switch key.KeyType {
		case types.KeyTypeHash:
			out.HashKey = aws.ToString(key.AttributeName)
		case types.KeyTypeRange:
			out.RangeKey = aws.ToString(key.AttributeName)
		}
	}
	for _, index := range table.LocalSecondaryIndexes {
		projected := tableLookupLocalIndex{
			IndexName: aws.ToString(index.IndexName), Projection: lookupProjection(index.Projection),
		}
		for _, key := range index.KeySchema {
			if key.KeyType == types.KeyTypeRange {
				projected.RangeKey = aws.ToString(key.AttributeName)
			}
		}
		out.LocalSecondaryIndexes = append(out.LocalSecondaryIndexes, projected)
	}
	for _, index := range table.GlobalSecondaryIndexes {
		projected := tableLookupGlobalIndex{
			IndexName: aws.ToString(index.IndexName), KeySchema: []tableLookupKey{},
			HashKey:               lookupSingleKey(index.KeySchema, types.KeyTypeHash),
			RangeKey:              lookupSingleKey(index.KeySchema, types.KeyTypeRange),
			Projection:            lookupProjection(index.Projection),
			ProvisionedThroughput: lookupCapacity(index.ProvisionedThroughput),
			OnDemandThroughput:    lookupOnDemand(index.OnDemandThroughput),
		}
		for _, key := range index.KeySchema {
			projected.KeySchema = append(projected.KeySchema, tableLookupKey{
				aws.ToString(key.AttributeName), string(key.KeyType),
			})
		}
		if index.WarmThroughput != nil {
			projected.WarmThroughput = lookupWarm(index.WarmThroughput.ReadUnitsPerSecond,
				index.WarmThroughput.WriteUnitsPerSecond)
		}
		out.GlobalSecondaryIndexes = append(out.GlobalSecondaryIndexes, projected)
	}
	if table.WarmThroughput != nil {
		out.WarmThroughput = lookupWarm(table.WarmThroughput.ReadUnitsPerSecond,
			table.WarmThroughput.WriteUnitsPerSecond)
	}
	if stream := table.StreamSpecification; stream != nil {
		out.StreamSpecification = tableLookupStream{
			aws.ToBool(stream.StreamEnabled), string(stream.StreamViewType),
		}
	}
	if sse := table.SSEDescription; sse != nil {
		out.SSEDescription = &tableLookupSSE{
			Enabled:         sse.Status == types.SSEStatusEnabled,
			KMSMasterKeyArn: aws.ToString(sse.KMSMasterKeyArn),
		}
	}
	for _, replica := range table.Replicas {
		out.Replicas = append(out.Replicas, tableLookupReplica{
			aws.ToString(replica.RegionName), aws.ToString(replica.KMSMasterKeyId),
		})
	}
	out.AttributeDefinitions = lookupSorted(out.AttributeDefinitions)
	out.LocalSecondaryIndexes = lookupSorted(out.LocalSecondaryIndexes)
	out.GlobalSecondaryIndexes = lookupSorted(out.GlobalSecondaryIndexes)
	out.Replicas = lookupSorted(out.Replicas)
	return out
}

func lookupProjection(in *types.Projection) *tableLookupProjection {
	if in == nil {
		return nil
	}
	return &tableLookupProjection{
		ProjectionType:   string(in.ProjectionType),
		NonKeyAttributes: append([]string{}, in.NonKeyAttributes...),
	}
}

func lookupCapacity(in *types.ProvisionedThroughputDescription) *tableLookupCapacity {
	if in == nil {
		return nil
	}
	return &tableLookupCapacity{
		aws.ToInt64(in.ReadCapacityUnits), aws.ToInt64(in.WriteCapacityUnits),
	}
}

func lookupOnDemand(in *types.OnDemandThroughput) *tableLookupOnDemand {
	if in == nil {
		return nil
	}
	return &tableLookupOnDemand{
		aws.ToInt64(in.MaxReadRequestUnits), aws.ToInt64(in.MaxWriteRequestUnits),
	}
}

func lookupWarm(read, write *int64) *tableLookupWarm {
	r, w := aws.ToInt64(read), aws.ToInt64(write)
	if (r < 12000 && w < 4000) || (r == 12000 && w == 4000) {
		return nil
	}
	return &tableLookupWarm{r, w}
}

func lookupSingleKey(keys []types.KeySchemaElement, keyType types.KeyType) string {
	value, count := "", 0
	for _, key := range keys {
		if key.KeyType == keyType {
			value = aws.ToString(key.AttributeName)
			count++
		}
	}
	if count != 1 {
		return ""
	}
	return value
}

func lookupSorted[T any](values []T) []T {
	keys := make([]string, 0, len(values))
	byKey := make(map[string]T, len(values))
	for _, value := range values {
		// These output structs contain only JSON-compatible scalar and collection values.
		encoded, _ := json.Marshal(value)
		key := string(encoded)
		if _, exists := byKey[key]; !exists {
			keys = append(keys, key)
			byKey[key] = value
		}
	}
	sort.Strings(keys)
	out := make([]T, 0, len(keys))
	for _, key := range keys {
		out = append(out, byKey[key])
	}
	return out
}
