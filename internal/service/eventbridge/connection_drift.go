package eventbridge

import (
	"reflect"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
)

func connectionNeedsUpdate(in *eventbridge.CreateConnectionInput,
	out *ConnectionResourceOutput) bool {
	if out == nil || string(in.AuthorizationType) != out.AuthorizationType ||
		(in.Description != nil && *in.Description != out.Description) ||
		(in.KmsKeyIdentifier != nil && *in.KmsKeyIdentifier != out.KmsKeyIdentifier) ||
		connectionConnectivityDrift(in.InvocationConnectivityParameters,
			out.InvocationConnectivityParameters) {
		return true
	}
	a, observed := in.AuthParameters, out.AuthParameters
	if a == nil {
		return false
	}
	if observed == nil || connectionConnectivityDrift(a.ConnectivityParameters,
		observed.ConnectivityParameters) ||
		connectionHTTPDrift(a.InvocationHttpParameters, observed.InvocationHttpParameters) {
		return true
	}
	if b := a.BasicAuthParameters; b != nil {
		if observed.BasicAuthParameters == nil ||
			aws.ToString(b.Username) != observed.BasicAuthParameters.Username {
			return true
		}
	}
	if k := a.ApiKeyAuthParameters; k != nil {
		if observed.ApiKeyAuthParameters == nil ||
			aws.ToString(k.ApiKeyName) != observed.ApiKeyAuthParameters.ApiKeyName {
			return true
		}
	}
	if o := a.OAuthParameters; o != nil {
		remote := observed.OAuthParameters
		if remote == nil || aws.ToString(o.AuthorizationEndpoint) != remote.AuthorizationEndpoint ||
			string(o.HttpMethod) != remote.HttpMethod ||
			connectionHTTPDrift(o.OAuthHttpParameters, remote.OAuthHttpParameters) {
			return true
		}
		if c := o.ClientParameters; c != nil && (remote.ClientParameters == nil ||
			aws.ToString(c.ClientID) != remote.ClientParameters.ClientID) {
			return true
		}
	}
	return false
}

func connectionConnectivityDrift(in *types.ConnectivityResourceParameters,
	out *ConnectivityOutput,
) bool {
	if in == nil || in.ResourceParameters == nil ||
		in.ResourceParameters.ResourceConfigurationArn == nil {
		return false
	}
	return out == nil || out.ResourceParameters == nil ||
		*in.ResourceParameters.ResourceConfigurationArn != out.ResourceParameters.ResourceConfigurationArn
}

func connectionHTTPDrift(in *types.ConnectionHttpParameters, out *ConnectionHTTPOutput) bool {
	if in == nil {
		return false
	}
	if out == nil {
		return true
	}
	// Compare only configured members; response-only values remain unmanaged.
	project := func(want *string, actual string) *string {
		if want == nil {
			return nil
		}
		return aws.String(actual)
	}
	remote := &types.ConnectionHttpParameters{}
	if in.BodyParameters != nil {
		for i, item := range out.BodyParameters {
			if i >= len(in.BodyParameters) {
				return true
			}
			want := in.BodyParameters[i]
			remote.BodyParameters = append(remote.BodyParameters, types.ConnectionBodyParameter{
				Key: project(want.Key, item.Key), Value: project(want.Value, aws.ToString(item.Value)),
				IsValueSecret: item.IsValueSecret})
		}
	}
	if in.HeaderParameters != nil {
		for i, item := range out.HeaderParameters {
			if i >= len(in.HeaderParameters) {
				return true
			}
			want := in.HeaderParameters[i]
			remote.HeaderParameters = append(remote.HeaderParameters, types.ConnectionHeaderParameter{
				Key: project(want.Key, item.Key), Value: project(want.Value, aws.ToString(item.Value)),
				IsValueSecret: item.IsValueSecret})
		}
	}
	if in.QueryStringParameters != nil {
		for i, item := range out.QueryStringParameters {
			if i >= len(in.QueryStringParameters) {
				return true
			}
			want := in.QueryStringParameters[i]
			remote.QueryStringParameters = append(remote.QueryStringParameters,
				types.ConnectionQueryStringParameter{
					Key: project(want.Key, item.Key), Value: project(want.Value, aws.ToString(item.Value)),
					IsValueSecret: item.IsValueSecret})
		}
	}
	return !reflect.DeepEqual(in, remote)
}
