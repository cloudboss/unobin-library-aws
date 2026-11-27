package eventbridge

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/cloudboss/unobin/pkg/runtime"
)

func readConnection(ctx context.Context, client connectionClient, name string,
	configured *ConnectionAuthInput, previous *ConnectionAuthOutput,
) (*ConnectionResourceOutput, error) {
	out, err := client.DescribeConnection(ctx,
		&eventbridge.DescribeConnectionInput{Name: aws.String(name)})
	if isNotFound(err) || (err == nil && out == nil) {
		return nil, runtime.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("describe connection %s: %w", name, err)
	}
	return &ConnectionResourceOutput{
		ConnectionArn: aws.ToString(out.ConnectionArn), Name: aws.ToString(out.Name),
		AuthorizationType: string(out.AuthorizationType), Description: aws.ToString(out.Description),
		KmsKeyIdentifier: aws.ToString(out.KmsKeyIdentifier), SecretArn: aws.ToString(out.SecretArn),
		InvocationConnectivityParameters: connectionConnectivityOutput(
			out.InvocationConnectivityParameters),
		AuthParameters: connectionAuthOutput(out.AuthParameters, configured, previous),
	}, nil
}

func connectionConnectivityOutput(in *types.DescribeConnectionConnectivityParameters,
) *ConnectivityOutput {
	if in == nil {
		return nil
	}
	out := &ConnectivityOutput{}
	if r := in.ResourceParameters; r != nil {
		out.ResourceParameters = &ConnectionConnectivityResourceOutput{
			ResourceConfigurationArn: aws.ToString(r.ResourceConfigurationArn),
			ResourceAssociationArn:   aws.ToString(r.ResourceAssociationArn)}
	}
	return out
}

func connectionAuthOutput(in *types.ConnectionAuthResponseParameters,
	configured *ConnectionAuthInput, previous *ConnectionAuthOutput,
) *ConnectionAuthOutput {
	if in == nil {
		return previous
	}
	if configured == nil {
		configured = &ConnectionAuthInput{}
	}
	if previous == nil {
		previous = &ConnectionAuthOutput{}
	}
	out := &ConnectionAuthOutput{
		ConnectivityParameters: connectionConnectivityOutput(in.ConnectivityParameters),
		InvocationHttpParameters: connectionHTTPOutput(in.InvocationHttpParameters,
			configured.InvocationHttpParameters, previous.InvocationHttpParameters),
	}
	if b := in.BasicAuthParameters; b != nil {
		var secret *string
		if previous.BasicAuthParameters != nil {
			secret = previous.BasicAuthParameters.Password
		}
		if configured.Basic != nil && configured.Basic.Password != "" {
			secret = aws.String(configured.Basic.Password)
		}
		out.BasicAuthParameters = &ConnectionBasicOutput{
			Username: aws.ToString(b.Username), Password: secret}
	}
	if k := in.ApiKeyAuthParameters; k != nil {
		var secret *string
		if previous.ApiKeyAuthParameters != nil {
			secret = previous.ApiKeyAuthParameters.ApiKeyValue
		}
		if configured.ApiKey != nil && configured.ApiKey.Value != "" {
			secret = aws.String(configured.ApiKey.Value)
		}
		out.ApiKeyAuthParameters = &ConnectionAPIKeyOutput{
			ApiKeyName: aws.ToString(k.ApiKeyName), ApiKeyValue: secret}
	}
	if o := in.OAuthParameters; o != nil {
		var c *ConnectionOAuthClient
		var http *ConnectionHTTP
		if configured.OAuth != nil {
			c, http = configured.OAuth.ClientParameters, configured.OAuth.OAuthHttpParameters
		}
		var old *ConnectionOAuthClientOutput
		var oldHTTP *ConnectionHTTPOutput
		if previous.OAuthParameters != nil {
			old = previous.OAuthParameters.ClientParameters
			oldHTTP = previous.OAuthParameters.OAuthHttpParameters
		}
		out.OAuthParameters = &ConnectionOAuthOutput{
			AuthorizationEndpoint: aws.ToString(o.AuthorizationEndpoint), HttpMethod: string(o.HttpMethod),
			OAuthHttpParameters: connectionHTTPOutput(o.OAuthHttpParameters, http, oldHTTP),
		}
		if o.ClientParameters != nil {
			var secret *string
			if old != nil {
				secret = old.ClientSecret
			}
			if c != nil && c.ClientSecret != "" {
				secret = aws.String(c.ClientSecret)
			}
			out.OAuthParameters.ClientParameters = &ConnectionOAuthClientOutput{
				ClientID: aws.ToString(o.ClientParameters.ClientID), ClientSecret: secret}
		}
	}
	return out
}

func connectionHTTPOutput(in *types.ConnectionHttpParameters, configured *ConnectionHTTP,
	previous *ConnectionHTTPOutput,
) *ConnectionHTTPOutput {
	if in == nil {
		return nil
	}
	if configured == nil {
		configured = &ConnectionHTTP{}
	}
	if previous == nil {
		previous = &ConnectionHTTPOutput{}
	}
	value := func(remote *string, index int, configured []*ConnectionHTTPParameter,
		old []ConnectionHTTPParameterOutput) *string {
		if remote != nil {
			return remote
		}
		if index < len(configured) && configured[index] != nil && configured[index].Value != nil {
			return configured[index].Value
		}
		if index < len(old) {
			return old[index].Value
		}
		return nil
	}
	out := &ConnectionHTTPOutput{}
	for i, item := range in.BodyParameters {
		out.BodyParameters = append(out.BodyParameters, ConnectionHTTPParameterOutput{
			Key: aws.ToString(item.Key), IsValueSecret: item.IsValueSecret,
			Value: value(item.Value, i, connectionHTTPItems(configured.Body), previous.BodyParameters)})
	}
	for i, item := range in.HeaderParameters {
		out.HeaderParameters = append(out.HeaderParameters, ConnectionHTTPParameterOutput{
			Key: aws.ToString(item.Key), IsValueSecret: item.IsValueSecret,
			Value: value(item.Value, i, connectionHTTPItems(configured.Header), previous.HeaderParameters)})
	}
	for i, item := range in.QueryStringParameters {
		out.QueryStringParameters = append(out.QueryStringParameters, ConnectionHTTPParameterOutput{
			Key: aws.ToString(item.Key), IsValueSecret: item.IsValueSecret,
			Value: value(item.Value, i, connectionHTTPItems(configured.QueryString),
				previous.QueryStringParameters)})
	}
	return out
}

func connectionSubmittedAuth(in *eventbridge.CreateConnectionInput,
	configured *ConnectionAuthInput,
) *ConnectionAuthOutput {
	a := in.AuthParameters
	if a == nil {
		return nil
	}
	response := &types.ConnectionAuthResponseParameters{
		InvocationHttpParameters: a.InvocationHttpParameters,
	}
	if b := a.BasicAuthParameters; b != nil {
		response.BasicAuthParameters = &types.ConnectionBasicAuthResponseParameters{Username: b.Username}
	}
	if k := a.ApiKeyAuthParameters; k != nil {
		response.ApiKeyAuthParameters = &types.ConnectionApiKeyAuthResponseParameters{
			ApiKeyName: k.ApiKeyName}
	}
	if o := a.OAuthParameters; o != nil {
		response.OAuthParameters = &types.ConnectionOAuthResponseParameters{
			AuthorizationEndpoint: o.AuthorizationEndpoint, HttpMethod: o.HttpMethod,
			OAuthHttpParameters: o.OAuthHttpParameters,
		}
		if c := o.ClientParameters; c != nil {
			response.OAuthParameters.ClientParameters = &types.ConnectionOAuthClientResponseParameters{
				ClientID: c.ClientID}
		}
	}
	if c := a.ConnectivityParameters; c != nil {
		response.ConnectivityParameters = &types.DescribeConnectionConnectivityParameters{}
		if c.ResourceParameters != nil {
			response.ConnectivityParameters.ResourceParameters = &types.DescribeConnectionResourceParameters{
				ResourceConfigurationArn: c.ResourceParameters.ResourceConfigurationArn}
		}
	}
	return connectionAuthOutput(response, configured, nil)
}
