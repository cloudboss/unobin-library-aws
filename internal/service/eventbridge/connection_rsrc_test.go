package eventbridge

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func basicConnection() ConnectionResource {
	return ConnectionResource{Name: "test", AuthorizationType: "BASIC",
		AuthParameters: &ConnectionAuthInput{
			Basic: &ConnectionBasic{Username: "user", Password: "secret"}}}
}

func TestConnectionPrepareBasic(t *testing.T) {
	r := basicConnection()
	got, err := r.prepareConnection("prior")
	require.NoError(t, err)
	assert.Equal(t, &eventbridge.CreateConnectionInput{
		Name: aws.String("prior"), AuthorizationType: types.ConnectionAuthorizationTypeBasic,
		AuthParameters: &types.CreateConnectionAuthRequestParameters{
			BasicAuthParameters: &types.CreateConnectionBasicAuthRequestParameters{
				Username: aws.String("user"), Password: aws.String("secret")}}}, got)
}

type connectionFake struct {
	calls []any
	read  func(context.Context) (
		*eventbridge.DescribeConnectionOutput, error,
	)
	createErr, updateErr, deleteErr error
	onDelete                        func(context.Context)
}

func (f *connectionFake) CreateConnection(_ context.Context, in *eventbridge.CreateConnectionInput,
	_ ...func(*eventbridge.Options)) (*eventbridge.CreateConnectionOutput, error) {
	f.calls = append(f.calls, in)
	return nil, f.createErr
}
func (f *connectionFake) DescribeConnection(ctx context.Context,
	in *eventbridge.DescribeConnectionInput,
	_ ...func(*eventbridge.Options)) (*eventbridge.DescribeConnectionOutput, error) {
	f.calls = append(f.calls, in)
	return f.read(ctx)
}
func (f *connectionFake) UpdateConnection(_ context.Context, in *eventbridge.UpdateConnectionInput,
	_ ...func(*eventbridge.Options)) (*eventbridge.UpdateConnectionOutput, error) {
	f.calls = append(f.calls, in)
	return nil, f.updateErr
}
func (f *connectionFake) DeleteConnection(ctx context.Context,
	in *eventbridge.DeleteConnectionInput,
	_ ...func(*eventbridge.Options)) (*eventbridge.DeleteConnectionOutput, error) {
	f.calls = append(f.calls, in)
	if f.onDelete != nil {
		f.onDelete(ctx)
	}
	return nil, f.deleteErr
}

func TestConnectionCompleteRequests(t *testing.T) {
	conn := &ConnectionConnectivity{ResourceParameters: &ConnectionResourceParameters{
		ResourceConfigurationArn: "arn:aws:vpc-lattice:us-east-1:123456789012:resourceconfiguration/x"}}
	wantConn := &types.ConnectivityResourceParameters{
		ResourceParameters: &types.ConnectivityResourceConfigurationArn{
			ResourceConfigurationArn: aws.String(conn.ResourceParameters.ResourceConfigurationArn)}}
	http := &ConnectionHTTP{
		Body: new([]*ConnectionHTTPParameter{nil, {}, {Key: aws.String(""), Value: aws.String("")},
			{Key: aws.String("second"), Value: aws.String("body"), IsValueSecret: aws.Bool(true)}}),
		Header: new([]*ConnectionHTTPParameter{{Key: aws.String("header"), Value: aws.String("value")}}),
		QueryString: new([]*ConnectionHTTPParameter{
			{Key: aws.String("query"), Value: aws.String("value"), IsValueSecret: aws.Bool(false)}}),
	}
	wantHTTP := &types.ConnectionHttpParameters{
		BodyParameters: []types.ConnectionBodyParameter{{}, {},
			{Key: aws.String("second"), Value: aws.String("body"), IsValueSecret: true}},
		HeaderParameters: []types.ConnectionHeaderParameter{
			{Key: aws.String("header"), Value: aws.String("value")}},
		QueryStringParameters: []types.ConnectionQueryStringParameter{
			{Key: aws.String("query"), Value: aws.String("value")}},
	}
	for _, mode := range []string{"BASIC", "API_KEY", "OAUTH_CLIENT_CREDENTIALS"} {
		t.Run(mode, func(t *testing.T) {
			r := ConnectionResource{Name: "test", AuthorizationType: mode,
				Description: aws.String("description"), KmsKeyIdentifier: aws.String("alias/key"),
				InvocationConnectivityParameters: conn,
				AuthParameters: &ConnectionAuthInput{
					ConnectivityParameters: conn, InvocationHttpParameters: http}}
			want := &eventbridge.CreateConnectionInput{Name: aws.String("test"),
				AuthorizationType: types.ConnectionAuthorizationType(mode),
				Description:       aws.String("description"), KmsKeyIdentifier: aws.String("alias/key"),
				InvocationConnectivityParameters: wantConn,
				AuthParameters: &types.CreateConnectionAuthRequestParameters{
					ConnectivityParameters: wantConn, InvocationHttpParameters: wantHTTP}}
			update := &eventbridge.UpdateConnectionInput{Name: want.Name,
				AuthorizationType: want.AuthorizationType, Description: want.Description,
				KmsKeyIdentifier: want.KmsKeyIdentifier, InvocationConnectivityParameters: wantConn,
				AuthParameters: &types.UpdateConnectionAuthRequestParameters{
					ConnectivityParameters: wantConn, InvocationHttpParameters: wantHTTP}}
			switch mode {
			case "BASIC":
				r.AuthParameters.Basic = &ConnectionBasic{Username: "u", Password: "p"}
				want.AuthParameters.BasicAuthParameters = &types.CreateConnectionBasicAuthRequestParameters{
					Username: aws.String("u"), Password: aws.String("p")}
				update.AuthParameters.BasicAuthParameters = &types.UpdateConnectionBasicAuthRequestParameters{
					Username: aws.String("u"), Password: aws.String("p")}
			case "API_KEY":
				r.AuthParameters.ApiKey = &ConnectionAPIKey{Key: "k", Value: "v"}
				want.AuthParameters.ApiKeyAuthParameters = &types.CreateConnectionApiKeyAuthRequestParameters{
					ApiKeyName: aws.String("k"), ApiKeyValue: aws.String("v")}
				update.AuthParameters.ApiKeyAuthParameters = &types.UpdateConnectionApiKeyAuthRequestParameters{
					ApiKeyName: aws.String("k"), ApiKeyValue: aws.String("v")}
			case "OAUTH_CLIENT_CREDENTIALS":
				r.AuthParameters.OAuth = &ConnectionOAuth{AuthorizationEndpoint: "endpoint.invalid",
					HttpMethod: "POST", OAuthHttpParameters: http,
					ClientParameters: &ConnectionOAuthClient{ClientID: "id", ClientSecret: "secret"}}
				want.AuthParameters.OAuthParameters = &types.CreateConnectionOAuthRequestParameters{
					AuthorizationEndpoint: aws.String("endpoint.invalid"), HttpMethod: "POST",
					OAuthHttpParameters: wantHTTP,
					ClientParameters: &types.CreateConnectionOAuthClientRequestParameters{
						ClientID: aws.String("id"), ClientSecret: aws.String("secret")}}
				update.AuthParameters.OAuthParameters = &types.UpdateConnectionOAuthRequestParameters{
					AuthorizationEndpoint: aws.String("endpoint.invalid"), HttpMethod: "POST",
					OAuthHttpParameters: wantHTTP,
					ClientParameters: &types.UpdateConnectionOAuthClientRequestParameters{
						ClientID: aws.String("id"), ClientSecret: aws.String("secret")}}
			}
			got, err := r.prepareConnection(r.Name)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			assert.Equal(t, update, connectionUpdate(got))
		})
	}
}

func TestConnectionRequestOmissionsAndARN(t *testing.T) {
	r := basicConnection()
	r.Description, r.KmsKeyIdentifier = aws.String(""), aws.String("")
	r.AuthParameters.InvocationHttpParameters = &ConnectionHTTP{
		Body: new([]*ConnectionHTTPParameter{})}
	r.AuthParameters.ConnectivityParameters = &ConnectionConnectivity{
		ResourceParameters: &ConnectionResourceParameters{}}
	got, err := r.prepareConnection(r.Name)
	require.NoError(t, err)
	assert.Nil(t, got.Description)
	assert.Nil(t, got.KmsKeyIdentifier)
	assert.Nil(t, got.InvocationConnectivityParameters)
	assert.Equal(t, &types.ConnectionHttpParameters{}, got.AuthParameters.InvocationHttpParameters)
	assert.Equal(t, &types.ConnectivityResourceParameters{
		ResourceParameters: &types.ConnectivityResourceConfigurationArn{}},
		got.AuthParameters.ConnectivityParameters)
	for _, arn := range []string{"bad", "arn:aws123:svc:::x", "arn:aws:svc:useast1::x",
		"arn:aws:svc::123:x", "arn:aws:svc:::"} {
		r.InvocationConnectivityParameters = &ConnectionConnectivity{
			ResourceParameters: &ConnectionResourceParameters{ResourceConfigurationArn: arn}}
		_, err := r.prepareConnection(r.Name)
		require.ErrorContains(t, err, "resource-configuration-arn")
		f := &connectionFake{}
		_, err = r.createConnection(t.Context(), f)
		require.Error(t, err)
		assert.Empty(t, f.calls)
	}
	for _, arn := range []string{"", "arn:aws:::partner-managed:x:y",
		"arn:aws-us-gov:any:us-gov-west-1:cw1234567890:x"} {
		r.InvocationConnectivityParameters.ResourceParameters.ResourceConfigurationArn = arn
		_, err := r.prepareConnection(r.Name)
		require.NoError(t, err)
	}
}

func connectionDescription() *eventbridge.DescribeConnectionOutput {
	return &eventbridge.DescribeConnectionOutput{Name: aws.String("test"),
		ConnectionArn:     aws.String("arn:aws:events:us-east-1:123456789012:connection/test/id"),
		AuthorizationType: "BASIC", ConnectionState: "AUTHORIZED", Description: aws.String("remote"),
		KmsKeyIdentifier: aws.String("remote-key"), SecretArn: aws.String("secret-arn"),
		AuthParameters: &types.ConnectionAuthResponseParameters{
			BasicAuthParameters: &types.ConnectionBasicAuthResponseParameters{Username: aws.String("user")}}}
}

func TestConnectionReadSecrets(t *testing.T) {
	r := basicConnection()
	remote := connectionDescription()
	f := &connectionFake{read: func(context.Context) (
		*eventbridge.DescribeConnectionOutput, error,
	) {
		return remote, nil
	}}
	prior := &ConnectionAuthOutput{BasicAuthParameters: &ConnectionBasicOutput{
		Username: "old-user", Password: aws.String("old-password")}}
	got, err := readConnection(t.Context(), f, "test", r.AuthParameters, prior)
	require.NoError(t, err)
	assert.Equal(t, &ConnectionResourceOutput{Name: "test",
		ConnectionArn:     "arn:aws:events:us-east-1:123456789012:connection/test/id",
		AuthorizationType: "BASIC", Description: "remote", KmsKeyIdentifier: "remote-key",
		SecretArn: "secret-arn", AuthParameters: &ConnectionAuthOutput{
			BasicAuthParameters: &ConnectionBasicOutput{Username: "user", Password: aws.String("secret")}}},
		got)
	got, err = readConnection(t.Context(), f, "test", nil, prior)
	require.NoError(t, err)
	assert.Equal(t, aws.String("old-password"), got.AuthParameters.BasicAuthParameters.Password)
	remote.AuthParameters = &types.ConnectionAuthResponseParameters{
		ApiKeyAuthParameters: &types.ConnectionApiKeyAuthResponseParameters{
			ApiKeyName: aws.String("key")}}
	got, err = readConnection(t.Context(), f, "test", r.AuthParameters, prior)
	require.NoError(t, err)
	assert.Equal(t, &ConnectionAuthOutput{ApiKeyAuthParameters: &ConnectionAPIKeyOutput{
		ApiKeyName: "key"}},
		got.AuthParameters)
	remote.AuthParameters = nil
	got, err = readConnection(t.Context(), f, "test", r.AuthParameters, prior)
	require.NoError(t, err)
	assert.Equal(t, prior, got.AuthParameters)
	for _, missing := range []bool{true, false} {
		f.read = func(context.Context) (
			*eventbridge.DescribeConnectionOutput, error,
		) {
			if missing {
				return nil, &types.ResourceNotFoundException{}
			}
			return nil, nil
		}
		_, err := readConnection(t.Context(), f, "test", nil, nil)
		require.ErrorIs(t, err, runtime.ErrNotFound)
	}
}

func TestConnectionOAuthAndHTTPRead(t *testing.T) {
	old := &ConnectionAuthOutput{
		ApiKeyAuthParameters: &ConnectionAPIKeyOutput{
			ApiKeyName: "obsolete", ApiKeyValue: aws.String("old")},
		OAuthParameters: &ConnectionOAuthOutput{ClientParameters: &ConnectionOAuthClientOutput{
			ClientSecret: aws.String("old-client-secret")}},
	}
	configured := &ConnectionAuthInput{OAuth: &ConnectionOAuth{
		ClientParameters: &ConnectionOAuthClient{ClientSecret: "new-client-secret"},
		OAuthHttpParameters: &ConnectionHTTP{Body: new([]*ConnectionHTTPParameter{
			{Key: aws.String("different-key"), Value: aws.String("positional")}})}}}
	remote := &types.ConnectionAuthResponseParameters{
		OAuthParameters: &types.ConnectionOAuthResponseParameters{
			AuthorizationEndpoint: aws.String("endpoint.invalid"), HttpMethod: "PUT",
			ClientParameters: &types.ConnectionOAuthClientResponseParameters{ClientID: aws.String("id")},
			OAuthHttpParameters: &types.ConnectionHttpParameters{
				BodyParameters: []types.ConnectionBodyParameter{
					{Key: aws.String("remote-key"), IsValueSecret: true},
					{Key: aws.String("visible"), Value: aws.String("remote-value")},
					{Key: aws.String("unknown")}}}}}
	want := &ConnectionAuthOutput{OAuthParameters: &ConnectionOAuthOutput{
		AuthorizationEndpoint: "endpoint.invalid", HttpMethod: "PUT",
		ClientParameters: &ConnectionOAuthClientOutput{
			ClientID: "id", ClientSecret: aws.String("new-client-secret")},
		OAuthHttpParameters: &ConnectionHTTPOutput{BodyParameters: []ConnectionHTTPParameterOutput{
			{Key: "remote-key", Value: aws.String("positional"), IsValueSecret: true},
			{Key: "visible", Value: aws.String("remote-value")}, {Key: "unknown"}}}}}
	assert.Equal(t, want, connectionAuthOutput(remote, configured, old))
	configured.OAuth.ClientParameters = nil
	want.OAuthParameters.ClientParameters.ClientSecret = aws.String("old-client-secret")
	assert.Equal(t, want, connectionAuthOutput(remote, configured, old))
	remote.OAuthParameters.ClientParameters = nil
	want.OAuthParameters.ClientParameters = nil
	assert.Equal(t, want, connectionAuthOutput(remote, configured, old))
	for _, collection := range []string{"body", "header", "query"} {
		t.Run(collection, func(t *testing.T) {
			in := &types.ConnectionHttpParameters{}
			config := &ConnectionHTTP{}
			prior := &ConnectionHTTPOutput{}
			items := []*ConnectionHTTPParameter{nil,
				{Value: aws.String("configured")}, {Value: aws.String("")}}
			oldItems := []ConnectionHTTPParameterOutput{{Value: aws.String("saved")}}
			wantItems := []ConnectionHTTPParameterOutput{
				{Key: "first", Value: aws.String("saved")}, {Key: "reordered", Value: aws.String("remote")},
				{Key: "empty", Value: aws.String("")}, {Key: "unavailable"}}
			want := &ConnectionHTTPOutput{}
			switch collection {
			case "body":
				in.BodyParameters = []types.ConnectionBodyParameter{{Key: aws.String("first")},
					{Key: aws.String("reordered"), Value: aws.String("remote")},
					{Key: aws.String("empty")}, {Key: aws.String("unavailable")}}
				config.Body, prior.BodyParameters, want.BodyParameters = &items, oldItems, wantItems
			case "header":
				in.HeaderParameters = []types.ConnectionHeaderParameter{{Key: aws.String("first")},
					{Key: aws.String("reordered"), Value: aws.String("remote")},
					{Key: aws.String("empty")}, {Key: aws.String("unavailable")}}
				config.Header, prior.HeaderParameters, want.HeaderParameters = &items, oldItems, wantItems
			case "query":
				in.QueryStringParameters = []types.ConnectionQueryStringParameter{{Key: aws.String("first")},
					{Key: aws.String("reordered"), Value: aws.String("remote")},
					{Key: aws.String("empty")}, {Key: aws.String("unavailable")}}
				config.QueryString = &items
				prior.QueryStringParameters, want.QueryStringParameters = oldItems, wantItems
			}
			assert.Equal(t, want, connectionHTTPOutput(in, config, prior))
		})
	}
}

func TestConnectionLifecycleAndDrift(t *testing.T) {
	r := basicConnection()
	remote := connectionDescription()
	f := &connectionFake{read: func(context.Context) (
		*eventbridge.DescribeConnectionOutput, error,
	) {
		return remote, nil
	}}
	out, err := r.createConnection(t.Context(), f)
	require.NoError(t, err)
	create, err := r.prepareConnection("test")
	require.NoError(t, err)
	read := &eventbridge.DescribeConnectionInput{Name: aws.String("test")}
	assert.Equal(t, []any{create, read, read}, f.calls)
	prior := runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg]{
		Inputs: r, Outputs: out}
	f.calls = nil
	_, err = r.updateConnection(t.Context(), f, prior)
	require.NoError(t, err)
	assert.Empty(t, f.calls)
	observed := *out
	observed.AuthParameters = &ConnectionAuthOutput{BasicAuthParameters: &ConnectionBasicOutput{
		Username: "drift", Password: aws.String("secret")}}
	prior.Observed = &observed
	_, err = r.updateConnection(t.Context(), f, prior)
	require.NoError(t, err)
	assert.Equal(t, []any{connectionUpdate(create), read, read}, f.calls)
	f.calls = nil
	r.AuthParameters = &ConnectionAuthInput{Basic: &ConnectionBasic{Username: "user", Password: "new"}}
	updated, err := r.updateConnection(t.Context(), f, prior)
	require.NoError(t, err)
	assert.Equal(t, aws.String("new"), updated.AuthParameters.BasicAuthParameters.Password)
	f.calls = nil
	prior.Inputs = r
	r.Description, r.KmsKeyIdentifier = nil, nil
	assert.False(t, connectionNeedsUpdate(create, out))
	f.onDelete = func(context.Context) { remote = nil }
	require.NoError(t, deleteConnection(t.Context(), f, "test"))
	assert.Equal(t, []any{&eventbridge.DeleteConnectionInput{Name: aws.String("test")}, read}, f.calls)
	f.calls = nil
	f.deleteErr = &types.ResourceNotFoundException{}
	require.NoError(t, deleteConnection(t.Context(), f, "test"))
	assert.Equal(t, []any{&eventbridge.DeleteConnectionInput{Name: aws.String("test")}}, f.calls)
}

func TestConnectionCleanupAndErrors(t *testing.T) {
	failure, cleanup := errors.New("read failed"), errors.New("cleanup failed")
	for _, canceled := range []bool{false, true} {
		for _, cleanupFails := range []bool{false, true} {
			r := basicConnection()
			ctx, cancel := context.WithCancelCause(t.Context())
			var deleted bool
			f := &connectionFake{read: func(context.Context) (
				*eventbridge.DescribeConnectionOutput, error,
			) {
				if deleted {
					return nil, nil
				}
				if canceled {
					cancel(failure)
				}
				return nil, failure
			}}
			if cleanupFails {
				f.deleteErr = cleanup
			}
			f.onDelete = func(ctx context.Context) {
				assert.NoError(t, context.Cause(ctx))
				deadline, ok := ctx.Deadline()
				assert.True(t, ok)
				assert.InDelta(t, 120, time.Until(deadline).Seconds(), 1)
				deleted = true
			}
			out, err := r.createConnection(ctx, f)
			cancel(nil)
			require.ErrorIs(t, err, failure)
			assert.Nil(t, out)
			assert.Equal(t, true, deleted)
			if cleanupFails {
				require.ErrorIs(t, err, cleanup)
			}
		}
	}
	for _, operation := range []string{"create", "update", "delete", "read"} {
		r := basicConnection()
		f := &connectionFake{createErr: failure, updateErr: failure, deleteErr: failure,
			read: func(context.Context) (
				*eventbridge.DescribeConnectionOutput, error,
			) {
				return nil, failure
			}}
		var err error
		switch operation {
		case "create":
			_, err = r.createConnection(t.Context(), f)
		case "update":
			_, err = r.updateConnection(t.Context(), f,
				runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg]{})
		case "delete":
			err = deleteConnection(t.Context(), f, "test")
		case "read":
			_, err = readConnection(t.Context(), f, "test", nil, nil)
		}
		require.ErrorIs(t, err, failure)
	}
}

func TestConnectionSubmittedSecretsWithAbsentAuthResponse(t *testing.T) {
	r := basicConnection()
	remote := connectionDescription()
	remote.AuthParameters = nil
	f := &connectionFake{read: func(context.Context) (
		*eventbridge.DescribeConnectionOutput, error,
	) {
		return remote, nil
	}}
	created, err := r.createConnection(t.Context(), f)
	require.NoError(t, err)
	want := &ConnectionAuthOutput{BasicAuthParameters: &ConnectionBasicOutput{
		Username: "user", Password: aws.String("secret")}}
	assert.Equal(t, want, created.AuthParameters)
	prior := runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg]{
		Inputs: r, Outputs: &ConnectionResourceOutput{Name: "test", AuthorizationType: "BASIC",
			AuthParameters: want}}
	r.AuthParameters = &ConnectionAuthInput{Basic: &ConnectionBasic{Username: "new", Password: "new"}}
	updated, err := r.updateConnection(t.Context(), f, prior)
	require.NoError(t, err)
	assert.Equal(t, &ConnectionAuthOutput{BasicAuthParameters: &ConnectionBasicOutput{
		Username: "new", Password: aws.String("new")}}, updated.AuthParameters)
}
