package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
)

const tableName = "unobin-it-table-lookup"

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err == nil {
		err = verify(ctx, dynamodb.NewFromConfig(cfg), os.Getenv("VERIFY_PHASE"))
	}
	if err != nil {
		log.Fatal(err)
	}
}

func verify(ctx context.Context, client *dynamodb.Client, phase string) error {
	if phase != "applied" && phase != "updated" && phase != "destroyed" {
		return fmt.Errorf("unexpected phase %q", phase)
	}
	table, err := client.DescribeTable(ctx,
		&dynamodb.DescribeTableInput{TableName: aws.String(tableName)})
	if phase == "destroyed" {
		var missing *types.ResourceNotFoundException
		if !errors.As(err, &missing) {
			return fmt.Errorf("table still exists or describe failed: %v", err)
		}
		fmt.Println("ok: lookup fixture table destroyed")
		return nil
	}
	if err != nil {
		return err
	}
	if table.Table == nil || table.Table.TableStatus != types.TableStatusActive {
		return errors.New("fixture table is absent or inactive")
	}
	marker, stream, configPath := "initial", "NEW_IMAGE", "config.ub"
	if phase == "updated" {
		marker, stream, configPath = "updated", "NEW_AND_OLD_IMAGES", "update/config.ub"
	}
	remote := table.Table
	if aws.ToString(remote.TableName) != tableName || aws.ToString(remote.TableArn) == "" {
		return fmt.Errorf("unexpected table identity: %+v", remote)
	}
	if remote.StreamSpecification == nil || !aws.ToBool(remote.StreamSpecification.StreamEnabled) ||
		string(remote.StreamSpecification.StreamViewType) != stream {
		return fmt.Errorf("unexpected cloud stream: %+v", remote.StreamSpecification)
	}
	tags, err := client.ListTagsOfResource(ctx,
		&dynamodb.ListTagsOfResourceInput{ResourceArn: remote.TableArn})
	if err != nil {
		return err
	}
	wantTags := map[string]any{"unobin": "dynamodb-table-lookup", "marker": marker, "empty": ""}
	cloudTags := map[string]any{}
	for _, tag := range tags.Tags {
		cloudTags[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	if !reflect.DeepEqual(wantTags, cloudTags) {
		return fmt.Errorf("cloud tags = %#v, want %#v", cloudTags, wantTags)
	}
	ttl, err := client.DescribeTimeToLive(ctx,
		&dynamodb.DescribeTimeToLiveInput{TableName: remote.TableName})
	if err != nil {
		return err
	}
	if ttl.TimeToLiveDescription == nil ||
		ttl.TimeToLiveDescription.TimeToLiveStatus != types.TimeToLiveStatusEnabled ||
		aws.ToString(ttl.TimeToLiveDescription.AttributeName) != "expires" {
		return fmt.Errorf("unexpected cloud TTL: %+v", ttl.TimeToLiveDescription)
	}
	backups, err := client.DescribeContinuousBackups(ctx,
		&dynamodb.DescribeContinuousBackupsInput{TableName: remote.TableName})
	if err != nil {
		return err
	}
	if backups.ContinuousBackupsDescription == nil ||
		backups.ContinuousBackupsDescription.PointInTimeRecoveryDescription == nil {
		return errors.New("cloud recovery description is absent")
	}
	recovery := backups.ContinuousBackupsDescription.PointInTimeRecoveryDescription
	if recovery.PointInTimeRecoveryStatus != types.PointInTimeRecoveryStatusEnabled ||
		aws.ToInt32(recovery.RecoveryPeriodInDays) != 7 {
		return fmt.Errorf("unexpected cloud recovery: %+v", recovery)
	}
	steps, err := lookupSteps(ctx, configPath)
	if err != nil {
		return err
	}
	byName, byARN := steps["data-source.by-name"], steps["data-source.by-arn"]
	if byName == nil || !reflect.DeepEqual(byName, byARN) {
		return fmt.Errorf("name and ARN lookups differ: %#v / %#v", byName, byARN)
	}
	want := map[string]any{
		"table-name": tableName, "table-arn": aws.ToString(remote.TableArn),
		"hash-key": "id", "range-key": "sort",
		"attribute-definitions": []any{
			map[string]any{"attribute-name": "id", "attribute-type": "S"},
			map[string]any{"attribute-name": "lookup", "attribute-type": "S"},
			map[string]any{"attribute-name": "sort", "attribute-type": "N"},
		},
		"local-secondary-indexes": []any{map[string]any{
			"index-name": "local-sort", "range-key": "sort",
			"projection": map[string]any{"projection-type": "KEYS_ONLY", "non-key-attributes": []any{}},
		}},
		"stream-specification":   map[string]any{"stream-enabled": true, "stream-view-type": stream},
		"latest-stream-arn":      aws.ToString(remote.LatestStreamArn),
		"latest-stream-label":    aws.ToString(remote.LatestStreamLabel),
		"ttl":                    map[string]any{"enabled": true, "attribute-name": "expires"},
		"point-in-time-recovery": map[string]any{"enabled": true, "recovery-period-in-days": int64(7)},
		"tags":                   wantTags,
	}
	for field, expected := range want {
		if !reflect.DeepEqual(expected, byName[field]) {
			return fmt.Errorf("lookup %s = %#v, want %#v", field, byName[field], expected)
		}
	}
	indexes, ok := byName["global-secondary-indexes"].([]any)
	if !ok || len(indexes) != 1 {
		return fmt.Errorf("unexpected lookup global indexes: %#v", byName["global-secondary-indexes"])
	}
	index, ok := indexes[0].(map[string]any)
	if !ok {
		return fmt.Errorf("unexpected global index: %#v", indexes[0])
	}
	wantIndex := map[string]any{
		"index-name": "by-lookup", "hash-key": "lookup", "range-key": "sort",
		"key-schema": []any{
			map[string]any{"attribute-name": "lookup", "key-type": "HASH"},
			map[string]any{"attribute-name": "sort", "key-type": "RANGE"},
		},
		"projection": map[string]any{"projection-type": "ALL", "non-key-attributes": []any{}},
	}
	for field, expected := range wantIndex {
		if !reflect.DeepEqual(expected, index[field]) {
			return fmt.Errorf("lookup global index %s = %#v, want %#v", field, index[field], expected)
		}
	}
	fmt.Printf("ok: %s lookups match cloud keys, indexes, stream, TTL, recovery and tags\n", phase)
	return nil
}

func lookupSteps(ctx context.Context, configPath string) (map[string]map[string]any, error) {
	dir := os.Getenv("VERIFY_BUILD_DIR")
	if dir == "" {
		return nil, errors.New("VERIFY_BUILD_DIR is required")
	}
	command := exec.CommandContext(ctx, filepath.Join(dir, "dynamodb-table"),
		"plan", "-c", configPath, "-o", "lookup.json")
	command.Dir = dir
	if out, err := command.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("plan table lookups: %w\n%s", err, out)
	}
	body, err := os.ReadFile(filepath.Join(dir, "lookup.json"))
	if err != nil {
		return nil, err
	}
	plan, err := runtime.OpenPlan(body,
		func(*runtime.StateRef) (encrypt.Encrypter, error) { return encrypters.Noop{}, nil })
	if err != nil {
		return nil, err
	}
	steps := map[string]map[string]any{}
	for _, step := range plan.Steps {
		if step.Kind == "data-source" && step.Decision == runtime.DecisionRead {
			steps[step.Address] = step.ObservedOutputs
		}
	}
	return steps, nil
}
