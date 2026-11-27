package eventbridge

import (
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
)

func (r *ConnectionResource) prepareConnection(name string) (
	*eventbridge.CreateConnectionInput, error,
) {
	connectivity := func(in *ConnectionConnectivity) (
		*types.ConnectivityResourceParameters, error,
	) {
		if in == nil || in.ResourceParameters == nil {
			return nil, nil
		}
		value := in.ResourceParameters.ResourceConfigurationArn
		if value == "" {
			return &types.ConnectivityResourceParameters{
				ResourceParameters: &types.ConnectivityResourceConfigurationArn{}}, nil
		}
		parts := strings.SplitN(value, ":", 6)
		if len(parts) != 6 || parts[0] != "arn" ||
			!archivePartition.MatchString(parts[1]) || parts[5] == "" ||
			(parts[3] != "" && !archiveRegion.MatchString(parts[3])) ||
			(parts[4] != "" && !archiveAccount.MatchString(parts[4])) {
			return nil, errors.New("resource-configuration-arn must be a valid ARN")
		}
		return &types.ConnectivityResourceParameters{
			ResourceParameters: &types.ConnectivityResourceConfigurationArn{
				ResourceConfigurationArn: aws.String(value)}}, nil
	}
	invocation, err := connectivity(r.InvocationConnectivityParameters)
	if err != nil {
		return nil, err
	}
	in := &eventbridge.CreateConnectionInput{
		Name: aws.String(name), AuthorizationType: types.ConnectionAuthorizationType(r.AuthorizationType),
		Description:                      archiveNonempty(r.Description),
		KmsKeyIdentifier:                 archiveNonempty(r.KmsKeyIdentifier),
		InvocationConnectivityParameters: invocation,
	}
	if a := r.AuthParameters; a != nil {
		conn, err := connectivity(a.ConnectivityParameters)
		if err != nil {
			return nil, err
		}
		in.AuthParameters = &types.CreateConnectionAuthRequestParameters{
			ConnectivityParameters:   conn,
			InvocationHttpParameters: connectionHTTP(a.InvocationHttpParameters),
		}
		if b := a.Basic; b != nil {
			in.AuthParameters.BasicAuthParameters = &types.CreateConnectionBasicAuthRequestParameters{
				Username: aws.String(b.Username), Password: aws.String(b.Password)}
		}
		if k := a.ApiKey; k != nil {
			in.AuthParameters.ApiKeyAuthParameters = &types.CreateConnectionApiKeyAuthRequestParameters{
				ApiKeyName: aws.String(k.Key), ApiKeyValue: aws.String(k.Value)}
		}
		if o := a.OAuth; o != nil {
			in.AuthParameters.OAuthParameters = &types.CreateConnectionOAuthRequestParameters{
				AuthorizationEndpoint: aws.String(o.AuthorizationEndpoint),
				HttpMethod:            types.ConnectionOAuthHttpMethod(o.HttpMethod),
				OAuthHttpParameters:   connectionHTTP(o.OAuthHttpParameters),
			}
			if c := o.ClientParameters; c != nil {
				in.AuthParameters.OAuthParameters.ClientParameters =
					&types.CreateConnectionOAuthClientRequestParameters{
						ClientID: aws.String(c.ClientID), ClientSecret: aws.String(c.ClientSecret)}
			}
		}
	}
	return in, nil
}

func connectionHTTP(in *ConnectionHTTP) *types.ConnectionHttpParameters {
	if in == nil {
		return nil
	}
	out := &types.ConnectionHttpParameters{}
	for _, item := range connectionHTTPItems(in.Body) {
		if item != nil {
			out.BodyParameters = append(out.BodyParameters, types.ConnectionBodyParameter{
				Key: archiveNonempty(item.Key), Value: archiveNonempty(item.Value),
				IsValueSecret: aws.ToBool(item.IsValueSecret)})
		}
	}
	for _, item := range connectionHTTPItems(in.Header) {
		if item != nil {
			out.HeaderParameters = append(out.HeaderParameters, types.ConnectionHeaderParameter{
				Key: archiveNonempty(item.Key), Value: archiveNonempty(item.Value),
				IsValueSecret: aws.ToBool(item.IsValueSecret)})
		}
	}
	for _, item := range connectionHTTPItems(in.QueryString) {
		if item != nil {
			out.QueryStringParameters = append(out.QueryStringParameters,
				types.ConnectionQueryStringParameter{
					Key: archiveNonempty(item.Key), Value: archiveNonempty(item.Value),
					IsValueSecret: aws.ToBool(item.IsValueSecret)})
		}
	}
	return out
}

func connectionUpdate(in *eventbridge.CreateConnectionInput) *eventbridge.UpdateConnectionInput {
	out := &eventbridge.UpdateConnectionInput{
		Name: in.Name, AuthorizationType: in.AuthorizationType,
		Description: in.Description, KmsKeyIdentifier: in.KmsKeyIdentifier,
		InvocationConnectivityParameters: in.InvocationConnectivityParameters,
	}
	if a := in.AuthParameters; a != nil {
		out.AuthParameters = &types.UpdateConnectionAuthRequestParameters{
			ConnectivityParameters:   a.ConnectivityParameters,
			InvocationHttpParameters: a.InvocationHttpParameters,
		}
		if b := a.BasicAuthParameters; b != nil {
			out.AuthParameters.BasicAuthParameters = &types.UpdateConnectionBasicAuthRequestParameters{
				Username: b.Username, Password: b.Password}
		}
		if k := a.ApiKeyAuthParameters; k != nil {
			out.AuthParameters.ApiKeyAuthParameters = &types.UpdateConnectionApiKeyAuthRequestParameters{
				ApiKeyName: k.ApiKeyName, ApiKeyValue: k.ApiKeyValue}
		}
		if o := a.OAuthParameters; o != nil {
			out.AuthParameters.OAuthParameters = &types.UpdateConnectionOAuthRequestParameters{
				AuthorizationEndpoint: o.AuthorizationEndpoint, HttpMethod: o.HttpMethod,
				OAuthHttpParameters: o.OAuthHttpParameters,
			}
			if c := o.ClientParameters; c != nil {
				out.AuthParameters.OAuthParameters.ClientParameters =
					&types.UpdateConnectionOAuthClientRequestParameters{
						ClientID: c.ClientID, ClientSecret: c.ClientSecret}
			}
		}
	}
	return out
}

func connectionHTTPItems(in *[]*ConnectionHTTPParameter) []*ConnectionHTTPParameter {
	if in == nil {
		return nil
	}
	return *in
}
