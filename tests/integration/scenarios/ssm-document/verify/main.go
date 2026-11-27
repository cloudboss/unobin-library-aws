package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/state/local"
)

const documentName = "unobin-document-it"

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
	described, err := client.DescribeDocument(ctx, &ssm.DescribeDocumentInput{
		Name: aws.String(documentName)})
	if phase == "destroyed" {
		var invalid *types.InvalidDocument
		if errors.As(err, &invalid) {
			return nil
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("document remains after destroy")
	}
	if err != nil {
		return err
	}
	if phase != "applied" && phase != "updated" {
		return fmt.Errorf("unknown phase %q", phase)
	}
	if described.Document == nil || described.Document.Status != types.DocumentStatusActive {
		return fmt.Errorf("document is not Active")
	}
	content, err := client.GetDocument(ctx, &ssm.GetDocumentInput{
		Name: aws.String(documentName), DocumentVersion: aws.String("$LATEST"),
		DocumentFormat: types.DocumentFormatJson})
	if err != nil {
		return err
	}
	message := "initial"
	if phase == "updated" {
		message = "updated"
	}
	want := map[string]any{
		"schemaVersion": "2.2", "description": "Unobin managed document integration",
		"mainSteps": []any{map[string]any{"action": "aws:runShellScript", "name": "script",
			"inputs": map[string]any{"runCommand": []any{message}}}}}
	var actual map[string]any
	if err := json.Unmarshal([]byte(aws.ToString(content.Content)), &actual); err != nil {
		return err
	}
	if !reflect.DeepEqual(want, actual) {
		return fmt.Errorf("unexpected document content: %v", actual)
	}
	tags, err := client.ListTagsForResource(ctx, &ssm.ListTagsForResourceInput{
		ResourceId: aws.String(documentName), ResourceType: types.ResourceTypeForTaggingDocument})
	if err != nil {
		return err
	}
	tagMap := map[string]string{}
	for _, tag := range tags.TagList {
		tagMap[aws.ToString(tag.Key)] = aws.ToString(tag.Value)
	}
	if !reflect.DeepEqual(map[string]string{"unobin": "ssm-document-it", "state": message}, tagMap) {
		return fmt.Errorf("unexpected document tags: %v", tagMap)
	}
	store, err := local.NewStore(filepath.Join(os.Getenv("VERIFY_BUILD_DIR"), ".unobin", "state"),
		"ssm-document", "config", encrypters.Noop{})
	if err != nil {
		return err
	}
	snapshot, err := store.Current()
	if err != nil {
		return err
	}
	entry := snapshot.Find("resource.document")
	if entry == nil || entry.Outputs["name"] != documentName ||
		entry.Outputs["default-version"] != aws.ToString(described.Document.DefaultVersion) ||
		entry.Outputs["content"] != aws.ToString(content.Content) {
		return fmt.Errorf("managed outputs differ from remote document")
	}
	if phase == "updated" && aws.ToString(described.Document.DefaultVersion) == "1" {
		return fmt.Errorf("updated document did not promote a new version")
	}
	return nil
}
