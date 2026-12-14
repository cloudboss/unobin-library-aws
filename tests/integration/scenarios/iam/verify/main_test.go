package main

import (
	"net/url"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/tests/integration/scenario"
)

func TestVerifyRoleLookup(t *testing.T) {
	for _, tc := range []struct {
		name          string
		duration      int32
		savedDuration int64
		tag           string
		savedTag      string
		wantError     string
	}{
		{name: "applied", duration: 3600, savedDuration: 3600,
			tag: "initial", savedTag: "initial"},
		{name: "updated", duration: 7200, savedDuration: 7200,
			tag: "updated", savedTag: "updated"},
		{name: "stale duration", duration: 7200, savedDuration: 3600,
			tag: "updated", savedTag: "updated", wantError: "role lookup max-session-duration"},
		{name: "stale tags", duration: 3600, savedDuration: 3600,
			tag: "updated", savedTag: "initial", wantError: "role lookup tags"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buildDir := t.TempDir()
			t.Setenv("VERIFY_BUILD_DIR", buildDir)
			const policy = `{"Version":"2012-10-17","Statement":[]}`
			role := &iamtypes.Role{
				RoleName: aws.String(roleName), RoleId: aws.String("role-id"),
				Arn:                      aws.String("arn:aws:iam::000000000000:role/" + roleName),
				AssumeRolePolicyDocument: aws.String(url.QueryEscape(policy)),
				MaxSessionDuration:       aws.Int32(tc.duration),
				Tags: []iamtypes.Tag{
					{Key: aws.String("Mutable"), Value: aws.String(tc.tag)},
					{Key: aws.String("aws:reserved"), Value: aws.String("ignored")},
				},
			}
			snapshot := state.NewSnapshot(state.FactoryInfo{Name: "iam"}, scenario.DefaultStack)
			snapshot.Entries = []*state.Entry{{
				Address: "data-source.iam-role-lookup", Category: "data-source",
				Binding: &state.Binding{Alias: "aws-iam", Export: "role"},
				Outputs: map[string]any{
					"role-name": roleName, "role-id": "role-id", "arn": aws.ToString(role.Arn),
					"assume-role-policy-document": policy,
					"max-session-duration":        tc.savedDuration,
					"tags":                        map[string]any{"Mutable": tc.savedTag},
				},
			}}
			require.NoError(t, scenario.SaveSnapshot(t.Context(), buildDir, "iam", snapshot))

			err := verifyRoleLookup(t.Context(), role)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
