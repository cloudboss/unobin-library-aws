package main

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/stretchr/testify/require"
)

func TestVerifyConfiguredAssociation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*ekstypes.PodIdentityAssociation,
			map[string]any, map[string]any)
		want string
	}{
		{name: "current"},
		{name: "stale embedded tags", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.Tags["scenario"] = "other"
		}, want: "tags differ"},
		{name: "unexpected embedded tag", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.Tags["extra"] = "unexpected"
		}, want: "tags differ"},
		{name: "missing embedded tag", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			delete(a.Tags, "empty")
		}, want: "tags differ"},
		{name: "unsupported unmanaged workload omitted", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			delete(i, "workload-identity-config")
			a.WorkloadIdentityConfig = nil
		}},
		{name: "stale policy", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.Policy = aws.String(`{"Statement":[]}`)
		}, want: "policy"},
		{name: "missing workload", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.WorkloadIdentityConfig = nil
		}, want: "workload"},
		{name: "wrong disabled value", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.WorkloadIdentityConfig.Enabled = aws.Bool(true)
		}, want: "workload"},
		{name: "changed identity", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.AssociationId = aws.String("different")
		}, want: "identity"},
		{name: "wrong role", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			a.RoleArn = aws.String("different")
		}, want: "role-arn"},
		{name: "stale saved policy", change: func(a *ekstypes.PodIdentityAssociation,
			i, o map[string]any) {
			o["policy"] = `{"Statement":[]}`
		}, want: "output policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := `{"Statement":{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}}`
			arn := "arn:aws:eks:us-east-1:111122223333:podidentityassociation/" + cluster + "/a-example"
			association := &ekstypes.PodIdentityAssociation{AssociationId: aws.String("a-example"),
				AssociationArn: aws.String(arn), ClusterName: aws.String(cluster),
				Namespace: aws.String("unobin"), ServiceAccount: aws.String("restricted"),
				RoleArn:            aws.String("arn:aws:iam::111122223333:role/pod"),
				DisableSessionTags: aws.Bool(true), Policy: aws.String(policy),
				Tags: map[string]string{"scenario": "pod-identity-association", "empty": "",
					"aws:owner": "eks"},
				WorkloadIdentityConfig: &ekstypes.WorkloadIdentityConfigResponse{Enabled: aws.Bool(false)}}
			inputs := map[string]any{"cluster-name": cluster, "namespace": "unobin",
				"service-account": "restricted", "role-arn": *association.RoleArn,
				"disable-session-tags": true, "policy": policy,
				"tags":                     map[string]any{"scenario": "pod-identity-association", "empty": ""},
				"workload-identity-config": map[string]any{"enabled": false}}
			outputs := map[string]any{"association-id": "a-example", "association-arn": arn,
				"policy": policy, "workload-identity-config": map[string]any{"enabled": false}}
			if tc.change != nil {
				tc.change(association, inputs, outputs)
			}
			err := verifyConfiguredAssociation(association, "a-example", inputs, outputs)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
		})
	}
}

func TestVerifyAssociationTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		tags map[string]string
		want string
	}{
		{name: "embedded tags", tags: map[string]string{"phase": "constant", "aws:owner": "eks"}},
		{name: "stale tags", tags: map[string]string{"phase": "stale"}, want: "tags differ"},
		{name: "extra tag", tags: map[string]string{"phase": "constant", "extra": "x"},
			want: "tags differ"},
		{name: "missing tags", want: "tags differ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyAssociationTags(tc.tags, map[string]any{"phase": "constant"})
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
		})
	}
}
