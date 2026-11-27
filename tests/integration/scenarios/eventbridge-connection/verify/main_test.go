package main

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/stretchr/testify/require"
)

func TestVerifyConnection(t *testing.T) {
	out := &eventbridge.DescribeConnectionOutput{Name: aws.String(connectionName),
		ConnectionArn: aws.String(
			"arn:aws:events:us-east-1:123456789012:connection/" + connectionName + "/id"),
		AuthorizationType: types.ConnectionAuthorizationTypeBasic,
		Description:       aws.String("initial connection"),
		SecretArn:         aws.String("arn:aws:secretsmanager:us-east-1:123456789012:secret:test"),
		AuthParameters: &types.ConnectionAuthResponseParameters{
			BasicAuthParameters: &types.ConnectionBasicAuthResponseParameters{Username: aws.String(
				"dummy-initial")}}}
	require.NoError(t, verifyConnection(out, "applied"))
	require.Error(t, verifyConnection(out, "updated"))
	out.Description = aws.String("updated connection")
	out.AuthParameters.BasicAuthParameters.Username = aws.String("dummy-updated")
	require.NoError(t, verifyConnection(out, "updated"))
	require.Error(t, verifyConnection(nil, "applied"))
	out.AuthParameters = nil
	require.Error(t, verifyConnection(out, "updated"))
}
