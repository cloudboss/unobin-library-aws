package main

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	sdkstate "github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/cloudboss/unobin/pkg/state/local"
	"github.com/stretchr/testify/require"
)

type fakePolicy struct {
	policy   *types.Policy
	document string
	err      error
	requests []any
}

func (f *fakePolicy) GetPolicy(_ context.Context, in *iam.GetPolicyInput,
	_ ...func(*iam.Options)) (*iam.GetPolicyOutput, error) {
	f.requests = append(f.requests, in)
	return &iam.GetPolicyOutput{Policy: f.policy}, f.err
}
func (f *fakePolicy) GetPolicyVersion(_ context.Context, in *iam.GetPolicyVersionInput,
	_ ...func(*iam.Options)) (*iam.GetPolicyVersionOutput, error) {
	f.requests = append(f.requests, in)
	return &iam.GetPolicyVersionOutput{PolicyVersion: &types.PolicyVersion{
		Document: aws.String(url.QueryEscape(f.document))}}, nil
}

func TestVerifyPolicyLookupPhases(t *testing.T) {
	for _, updated := range []bool{false, true} {
		t.Run(map[bool]string{false: "applied", true: "updated"}[updated], func(t *testing.T) {
			doc := `{"Statement":[{"Action":["s3:GetObject"],"Effect":"Allow","Resource":"*"}],` +
				`"Version":"2012-10-17"}`
			if updated {
				doc = `{"Statement":[{"Action":["s3:GetObject","s3:ListBucket"],"Effect":"Allow",` +
					`"Resource":"*"}],"Version":"2012-10-17"}`
			}
			client := &fakePolicy{policy: &types.Policy{Arn: aws.String("arn"),
				PolicyName: aws.String(policyName), Path: aws.String(policyPath), PolicyId: aws.String("id"),
				Description: aws.String("description"), DefaultVersionId: aws.String("v2"),
				AttachmentCount: aws.Int32(3),
				Tags: []types.Tag{
					{Key: aws.String("Scenario"), Value: aws.String("iam-policy-lookup")}}},
				document: doc}
			outputs := map[string]any{"arn": "arn", "policy-name": policyName, "path": policyPath,
				"policy-id": "id", "description": "description", "attachment-count": int64(3),
				"document": doc, "tags": map[string]any{"Scenario": "iam-policy-lookup"}}
			store, err := local.NewStore(t.TempDir(), "iam-policy-lookup", "config", encrypters.Noop{})
			require.NoError(t, err)
			snapshot := sdkstate.NewSnapshot(sdkstate.FactoryInfo{Name: "iam-policy-lookup"}, "config")
			for _, name := range []string{"by-arn", "by-name", "by-path", "by-name-path"} {
				snapshot.Entries = append(snapshot.Entries, &sdkstate.Entry{
					Address: "data-source." + name, Category: "data-source", Outputs: outputs,
					Binding: &sdkstate.Binding{Alias: "aws-iam", Export: "policy"},
				})
			}
			rev, err := store.Write(snapshot)
			require.NoError(t, err)
			require.NoError(t, store.SetCurrent(rev))
			saved, err := store.Current()
			require.NoError(t, err)
			lookups := map[string]map[string]any{}
			for _, name := range []string{"by-arn", "by-name", "by-path", "by-name-path"} {
				entry := saved.Find("data-source." + name)
				require.NotNil(t, entry)
				require.Equal(t, outputs, entry.Outputs)
				lookups[name] = entry.Outputs
			}
			require.NoError(t, verifyLookups(t.Context(), client, "arn", updated, lookups))
			require.Equal(t, []any{&iam.GetPolicyInput{PolicyArn: aws.String("arn")},
				&iam.GetPolicyVersionInput{PolicyArn: aws.String("arn"), VersionId: aws.String("v2")}},
				client.requests)
			for _, tc := range []struct {
				name  string
				key   string
				value any
			}{
				{name: "count", key: "attachment-count", value: int64(4)},
				{name: "document", key: "document", value: "{}"},
				{name: "tags", key: "tags", value: map[string]any{"Scenario": "wrong"}},
				{name: "extra output", key: "unexpected", value: "extra"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					changed := maps.Clone(lookups["by-arn"])
					changed[tc.key] = tc.value
					require.ErrorContains(t, verifyLookups(t.Context(), client, "arn", updated,
						map[string]map[string]any{"by-arn": changed}), "by-arn lookup differs")
				})
			}
			require.ErrorContains(t, verifyLookups(t.Context(), client, "arn", !updated, lookups),
				"remote default document differs")
		})
	}
}

func TestVerifyPolicyGone(t *testing.T) {
	missing := &types.NoSuchEntityException{}
	client := &fakePolicy{err: missing}
	require.NoError(t, verifyGone(t.Context(), client, "arn"))
	require.Equal(t, []any{&iam.GetPolicyInput{PolicyArn: aws.String("arn")}}, client.requests)
	client.err = errors.New("denied")
	require.ErrorIs(t, verifyGone(t.Context(), client, "arn"), client.err)
	client.err = nil
	require.ErrorContains(t, verifyGone(t.Context(), client, "arn"), "still exists")
}
