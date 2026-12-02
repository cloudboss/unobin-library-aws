package eks_test

import (
	"maps"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/eks"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
	awseks "github.com/cloudboss/unobin-library-aws/service/eks"
)

func TestPodIdentityAssociationSchema(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t).Resources["pod-identity-association"]
	require.NotNil(t, schema)
	assert.Equal(t, typecheck.TOptional(typecheck.TString()), schema.Inputs["policy"])
	assert.Equal(t, schema.Inputs["policy"], schema.Outputs["policy"])
	workload := typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
		{Name: "enabled", Type: typecheck.TBoolean(), Optional: true},
		{Name: "provider-arn", Type: typecheck.TString(), Optional: true},
		{Name: "template-arn", Type: typecheck.TString(), Optional: true},
	}))
	assert.Equal(t, workload, schema.Inputs["workload-identity-config"])
	assert.Equal(t, workload, schema.Outputs["workload-identity-config"])
	assert.Empty(t, schema.SensitiveInputs)
	assert.Empty(t, schema.SensitiveOutputs)
	assert.Equal(t, []lang.DefaultSpec{{Field: "input.disable-session-tags", Value: "false",
		Optional: false}}, schema.Defaults)
	assert.Equal(t, 1, awseks.Library().Resources["pod-identity-association"].SchemaVersion())
}

func TestPodIdentityAssociationRegistrationBehavior(t *testing.T) {
	registration := awseks.Library().Resources["pod-identity-association"]
	input := &svc.PodIdentityAssociationResource{ClusterName: "cluster", Namespace: "ns",
		ServiceAccount: "account", RoleARN: "arn:aws:iam::111122223333:role/pod",
		DisableSessionTags: aws.Bool(true), Policy: aws.String(`{"Statement":[{"Effect":"Allow",` +
			`"Action":["s3:GetObject"],"Resource":["*"]}]}`)}
	prior := map[string]any{"cluster-name": input.ClusterName, "namespace": input.Namespace,
		"service-account": input.ServiceAccount, "role-arn": input.RoleARN,
		"disable-session-tags": true, "policy": `{"Statement":{"Resource":"*",` +
			`"Action":"s3:GetObject","Effect":"Allow"}}`}
	equal, err := registration.InputsEqual(input, prior)
	require.NoError(t, err)
	assert.True(t, equal)
	prior["policy"] = `{"Statement":[]}`
	equal, err = registration.InputsEqual(input, prior)
	require.NoError(t, err)
	assert.False(t, equal)
	assert.Equal(t, []string{"cluster-name", "namespace", "region", "service-account"},
		registration.PendingReplacementReasons(map[string][]string{
			"cluster-name": {"pending"}, "namespace": {"pending"}, "service-account": {"pending"},
			"role-arn": {"pending"}, "policy": {"pending"}, "workload-identity-config": {"pending"},
		}, true))
	var old svc.PodIdentityAssociationResourceOutput
	require.NoError(t, runtime.Decode(&old, map[string]any{"association-id": "a-old",
		"association-arn": "arn:aws:eks:us-east-1:111122223333:podidentityassociation/cluster/a-old",
		"cluster-name":    "cluster", "namespace": "ns", "service-account": "account",
		"role-arn": input.RoleARN, "disable-session-tags": false, "tags": map[string]any{}}))
	assert.Nil(t, old.Policy)
	assert.Nil(t, old.WorkloadIdentityConfig)
	id, err := registration.StableID(nil, map[string]any{"cluster-name": old.ClusterName,
		"association-id": old.AssociationID})
	require.NoError(t, err)
	require.NotNil(t, id)
	assert.Equal(t, `"cluster"/"a-old"`, *id)
}

func TestPodIdentityAssociationNativeConstraints(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t).Resources["pod-identity-association"]
	base := map[string]any{"cluster-name": "cluster", "namespace": "ns",
		"service-account": "account", "role-arn": "arn:aws:iam::111122223333:role/pod"}
	provider := "arn:aws:iam::111122223333:workload-identity-provider/provider"
	template := "arn:aws:iam::111122223333:workload-identity-template/template"
	for _, tc := range []struct {
		name    string
		fields  map[string]any
		invalid bool
	}{
		{name: "omitted"},
		{name: "null", fields: map[string]any{"policy": nil, "workload-identity-config": nil}},
		{name: "policy JSON", fields: map[string]any{"policy": "{}", "disable-session-tags": true}},
		{name: "scalar JSON", fields: map[string]any{"policy": "42", "disable-session-tags": true}},
		{name: "duplicate keys", fields: map[string]any{"policy": `{"a":1,"a":2}`,
			"disable-session-tags": true}},
		{name: "bad JSON", fields: map[string]any{"policy": "{", "disable-session-tags": true},
			invalid: true},
		{name: "empty JSON", fields: map[string]any{"policy": "", "disable-session-tags": true},
			invalid: true},
		{name: "policy session tags omitted", fields: map[string]any{"policy": "{}"}, invalid: true},
		{name: "policy session tags null", fields: map[string]any{"policy": "{}",
			"disable-session-tags": nil}, invalid: true},
		{name: "policy session tags false", fields: map[string]any{"policy": "{}",
			"disable-session-tags": false}, invalid: true},
		{name: "disabled", fields: map[string]any{"workload-identity-config": map[string]any{
			"enabled": false}}},
		{name: "partial enabled", fields: map[string]any{"workload-identity-config": map[string]any{
			"enabled": true}}},
		{name: "paired ARNs", fields: map[string]any{"workload-identity-config": map[string]any{
			"provider-arn": provider, "template-arn": template}}},
		{name: "paired clears", fields: map[string]any{"workload-identity-config": map[string]any{
			"provider-arn": "", "template-arn": ""}}},
		{name: "paired nulls", fields: map[string]any{"workload-identity-config": map[string]any{
			"enabled": nil, "provider-arn": nil, "template-arn": nil}}},
		{name: "one clear only", fields: map[string]any{"workload-identity-config": map[string]any{
			"provider-arn": ""}}, invalid: true},
		{name: "missing template", fields: map[string]any{"workload-identity-config": map[string]any{
			"provider-arn": provider}}, invalid: true},
		{name: "missing provider", fields: map[string]any{"workload-identity-config": map[string]any{
			"template-arn": template}}, invalid: true},
		{name: "mixed clear provider", fields: map[string]any{
			"workload-identity-config": map[string]any{
				"provider-arn": "", "template-arn": template}}, invalid: true},
		{name: "mixed clear template", fields: map[string]any{
			"workload-identity-config": map[string]any{
				"provider-arn": provider, "template-arn": ""}}, invalid: true},
		{name: "bad provider", fields: map[string]any{"workload-identity-config": map[string]any{
			"provider-arn": "invalid", "template-arn": template}}, invalid: true},
		{name: "bad template", fields: map[string]any{"workload-identity-config": map[string]any{
			"provider-arn": provider, "template-arn": "invalid"}}, invalid: true},
		{name: "disabled with target", fields: map[string]any{
			"target-role-arn":          "arn:aws:iam::111122223333:role/target",
			"workload-identity-config": map[string]any{"enabled": false}}},
		{name: "target conflict", fields: map[string]any{
			"target-role-arn":          "arn:aws:iam::111122223333:role/target",
			"workload-identity-config": map[string]any{"enabled": true}}, invalid: true},
		{name: "target clear", fields: map[string]any{"target-role-arn": "",
			"workload-identity-config": map[string]any{"enabled": true}}},
		{name: "required null", fields: map[string]any{"namespace": nil}, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := maps.Clone(base)
			maps.Copy(input, tc.fields)
			errs := testutil.CheckConstraints(t, schema, input)
			if tc.invalid {
				assert.NotEmpty(t, errs)
			} else {
				assert.Empty(t, errs)
			}
		})
	}
}
