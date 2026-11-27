package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/state/local"
)

const documentName = "unobin-association-document-it"

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	client := ssm.NewFromConfig(cfg)
	phase := os.Getenv("VERIFY_PHASE")
	build := os.Getenv("VERIFY_BUILD_DIR")
	idPath := filepath.Join(build, "association-id")
	if phase == "destroyed" {
		id, err := os.ReadFile(idPath)
		if err != nil {
			return err
		}
		_, err = client.DescribeAssociation(ctx, &ssm.DescribeAssociationInput{
			AssociationId: aws.String(string(id))})
		var missing *types.AssociationDoesNotExist
		if !errors.As(err, &missing) {
			return fmt.Errorf("association remains after destroy: %w", err)
		}
		_, err = client.DescribeDocument(ctx, &ssm.DescribeDocumentInput{Name: aws.String(documentName)})
		var invalid *types.InvalidDocument
		if !errors.As(err, &invalid) {
			return fmt.Errorf("managed document remains after destroy: %w", err)
		}
		return nil
	}
	if phase != "applied" && phase != "updated" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	store, err := local.NewStore(filepath.Join(build, ".unobin", "state"),
		"ssm-association", "config", encrypters.Noop{})
	if err != nil {
		return err
	}
	snapshot, err := store.Current()
	if err != nil {
		return err
	}
	entry := snapshot.Find("resource.subject")
	if entry == nil {
		return errors.New("missing managed association outputs")
	}
	id, ok := entry.Outputs["association-id"].(string)
	if !ok || id == "" {
		return errors.New("missing association ID")
	}
	if phase == "applied" {
		if err := os.WriteFile(idPath, []byte(id), 0o600); err != nil {
			return err
		}
	} else {
		previous, err := os.ReadFile(idPath)
		if err != nil {
			return err
		}
		if string(previous) != id {
			return errors.New("association update changed its identity")
		}
	}
	response, err := client.DescribeAssociation(ctx, &ssm.DescribeAssociationInput{
		AssociationId: aws.String(id)})
	if err != nil {
		return err
	}
	d := response.AssociationDescription
	message, concurrency := "initial", "1"
	if phase == "updated" {
		message, concurrency = "updated", "2"
	}
	if d == nil || aws.ToString(d.Name) != documentName ||
		aws.ToString(d.AssociationName) != "unobin-association-it" ||
		aws.ToString(d.MaxConcurrency) != concurrency || aws.ToString(d.MaxErrors) != "0" ||
		d.ComplianceSeverity != types.AssociationComplianceSeverityLow ||
		aws.ToString(d.ScheduleExpression) != "rate(1 day)" ||
		!reflect.DeepEqual(d.Parameters, map[string][]string{"Message": {message}}) ||
		!reflect.DeepEqual(d.Targets, []types.Target{{Key: aws.String("tag:unobin-association-it"),
			Values: []string{"managed-test-target"}}}) {
		return fmt.Errorf("unexpected association: %+v", d)
	}
	if entry.Outputs["name"] != documentName ||
		entry.Outputs["document-version"] != aws.ToString(d.DocumentVersion) ||
		!reflect.DeepEqual(entry.Outputs["parameters"], map[string]any{"Message": message}) {
		return errors.New("managed association outputs differ from remote values")
	}
	if arn, ok := entry.Outputs["arn"].(string); !ok || !strings.HasSuffix(arn, ":association/"+id) {
		return errors.New("invalid association ARN")
	}
	tags, err := client.ListTagsForResource(ctx, &ssm.ListTagsForResourceInput{
		ResourceId: aws.String(id), ResourceType: types.ResourceTypeForTaggingAssociation})
	if err != nil {
		return err
	}
	actual := map[string]string{}
	for _, tag := range tags.TagList {
		key := aws.ToString(tag.Key)
		if !strings.HasPrefix(key, "aws:") {
			actual[key] = aws.ToString(tag.Value)
		}
	}
	wantTags := map[string]string{"unobin": "ssm-association-it", "state": message}
	if !reflect.DeepEqual(actual, wantTags) {
		return fmt.Errorf("unexpected association tags: %v", actual)
	}
	return nil
}
