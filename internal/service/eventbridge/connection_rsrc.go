package eventbridge

import (
	"context"

	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

// ConnectionResource manages EventBridge authorization credentials and connectivity.
// Auth parameters are sensitive. Describe cannot return credentials, so refresh preserves
// configured secrets. Name and configured region changes replace the connection.
// Empty description, KMS and connectivity values are omitted rather than cleared.
type ConnectionResource struct {
	Name                             string                  `ub:"name"`
	AuthorizationType                string                  `ub:"authorization-type"`
	AuthParameters                   *ConnectionAuthInput    `ub:"auth-parameters,sensitive"`
	Description                      *string                 `ub:"description"`
	KmsKeyIdentifier                 *string                 `ub:"kms-key-identifier"`
	InvocationConnectivityParameters *ConnectionConnectivity `ub:"invocation-connectivity-parameters"`
}

type ConnectionAuthInput struct {
	ApiKey                   *ConnectionAPIKey       `ub:"api-key"`
	Basic                    *ConnectionBasic        `ub:"basic"`
	OAuth                    *ConnectionOAuth        `ub:"oauth"`
	InvocationHttpParameters *ConnectionHTTP         `ub:"invocation-http-parameters"`
	ConnectivityParameters   *ConnectionConnectivity `ub:"connectivity-parameters"`
}

type ConnectionAPIKey struct {
	Key   string `ub:"key"`
	Value string `ub:"value,sensitive"`
}

type ConnectionBasic struct {
	Username string `ub:"username"`
	Password string `ub:"password,sensitive"`
}

type ConnectionOAuth struct {
	AuthorizationEndpoint string                 `ub:"authorization-endpoint"`
	HttpMethod            string                 `ub:"http-method"`
	ClientParameters      *ConnectionOAuthClient `ub:"client-parameters"`
	OAuthHttpParameters   *ConnectionHTTP        `ub:"oauth-http-parameters"`
}

type ConnectionOAuthClient struct {
	ClientID     string `ub:"client-id"`
	ClientSecret string `ub:"client-secret,sensitive"`
}

type ConnectionHTTP struct {
	Body        *[]*ConnectionHTTPParameter `ub:"body"`
	Header      *[]*ConnectionHTTPParameter `ub:"header"`
	QueryString *[]*ConnectionHTTPParameter `ub:"query-string"`
}

type ConnectionHTTPParameter struct {
	Key           *string `ub:"key"`
	Value         *string `ub:"value,sensitive"`
	IsValueSecret *bool   `ub:"is-value-secret"`
}

type ConnectionConnectivity struct {
	ResourceParameters *ConnectionResourceParameters `ub:"resource-parameters"`
}

type ConnectionResourceParameters struct {
	ResourceConfigurationArn string `ub:"resource-configuration-arn"`
}

// ConnectionResourceOutput contains Describe metadata and configured secret values.
// Password, API key value and client secret are retained inputs, not remote observations.
type ConnectionResourceOutput struct {
	ConnectionArn                    string                `ub:"connection-arn"`
	Name                             string                `ub:"name"`
	AuthorizationType                string                `ub:"authorization-type"`
	AuthParameters                   *ConnectionAuthOutput `ub:"auth-parameters,sensitive"`
	Description                      string                `ub:"description"`
	KmsKeyIdentifier                 string                `ub:"kms-key-identifier"`
	InvocationConnectivityParameters *ConnectivityOutput   `ub:"invocation-connectivity-parameters"`
	SecretArn                        string                `ub:"secret-arn"`
}

type ConnectionAuthOutput struct {
	ApiKeyAuthParameters     *ConnectionAPIKeyOutput `ub:"api-key-auth-parameters"`
	BasicAuthParameters      *ConnectionBasicOutput  `ub:"basic-auth-parameters"`
	OAuthParameters          *ConnectionOAuthOutput  `ub:"oauth-parameters"`
	InvocationHttpParameters *ConnectionHTTPOutput   `ub:"invocation-http-parameters"`
	ConnectivityParameters   *ConnectivityOutput     `ub:"connectivity-parameters"`
}

type ConnectionAPIKeyOutput struct {
	ApiKeyName  string  `ub:"api-key-name"`
	ApiKeyValue *string `ub:"api-key-value,sensitive"`
}

type ConnectionBasicOutput struct {
	Username string  `ub:"username"`
	Password *string `ub:"password,sensitive"`
}

type ConnectionOAuthOutput struct {
	AuthorizationEndpoint string                       `ub:"authorization-endpoint"`
	HttpMethod            string                       `ub:"http-method"`
	ClientParameters      *ConnectionOAuthClientOutput `ub:"client-parameters"`
	OAuthHttpParameters   *ConnectionHTTPOutput        `ub:"oauth-http-parameters"`
}

type ConnectionOAuthClientOutput struct {
	ClientID     string  `ub:"client-id"`
	ClientSecret *string `ub:"client-secret,sensitive"`
}

type ConnectionHTTPOutput struct {
	BodyParameters        []ConnectionHTTPParameterOutput `ub:"body-parameters"`
	HeaderParameters      []ConnectionHTTPParameterOutput `ub:"header-parameters"`
	QueryStringParameters []ConnectionHTTPParameterOutput `ub:"query-string-parameters"`
}

type ConnectionHTTPParameterOutput struct {
	Key           string  `ub:"key"`
	Value         *string `ub:"value,sensitive"`
	IsValueSecret bool    `ub:"is-value-secret"`
}

type ConnectivityOutput struct {
	ResourceParameters *ConnectionConnectivityResourceOutput `ub:"resource-parameters"`
}

type ConnectionConnectivityResourceOutput struct {
	ResourceConfigurationArn string `ub:"resource-configuration-arn"`
	ResourceAssociationArn   string `ub:"resource-association-arn"`
}

func (r ConnectionResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.NotEquals(r.Name, nil)).Message("name is required"),
		constraint.Must(constraint.Expr(
			"@core.byte-length(input.name) >= 1 && "+
				"@core.byte-length(input.name) <= 64",
			constraint.Bind("name", r.Name),
		)).Message("name must be 1-64 bytes"),
		constraint.Must(constraint.IsMatch(r.Name, `^[0-9A-Za-z_.-]+`)).
			Message("name must start with a letter, digit, underscore, dot or hyphen"),
		constraint.Must(constraint.NotEquals(r.AuthorizationType, nil),
			constraint.OneOf(r.AuthorizationType, "BASIC", "API_KEY", "OAUTH_CLIENT_CREDENTIALS")).
			Message("authorization-type must be BASIC, API_KEY or OAUTH_CLIENT_CREDENTIALS"),
		constraint.Must(constraint.NotEquals(r.AuthParameters, nil)).
			Message("auth-parameters is required"),
		constraint.ExactlyOneOf(r.AuthParameters.ApiKey,
			r.AuthParameters.Basic, r.AuthParameters.OAuth).
			Message("auth-parameters requires exactly one of api-key, basic or oauth"),
		constraint.When(constraint.NotEquals(r.AuthParameters.ApiKey, nil)).Require(
			constraint.NotEquals(r.AuthParameters.ApiKey.Key, nil),
			constraint.NotEquals(r.AuthParameters.ApiKey.Value, nil),
			constraint.Expr("@core.byte-length(input.key ?? '') >= 1 && "+
				"@core.byte-length(input.key ?? '') <= 512",
				constraint.Bind("key", r.AuthParameters.ApiKey.Key)),
			constraint.Expr("@core.byte-length(input.value ?? '') >= 1 && "+
				"@core.byte-length(input.value ?? '') <= 512",
				constraint.Bind("value", r.AuthParameters.ApiKey.Value)),
		).Message("api-key key and value must be 1-512 bytes"),
		constraint.When(constraint.NotEquals(r.AuthParameters.Basic, nil)).Require(
			constraint.NotEquals(r.AuthParameters.Basic.Username, nil),
			constraint.NotEquals(r.AuthParameters.Basic.Password, nil),
			constraint.Expr("@core.byte-length(input.username ?? '') >= 1 && "+
				"@core.byte-length(input.username ?? '') <= 512",
				constraint.Bind("username", r.AuthParameters.Basic.Username)),
			constraint.Expr("@core.byte-length(input.password ?? '') >= 1 && "+
				"@core.byte-length(input.password ?? '') <= 512",
				constraint.Bind("password", r.AuthParameters.Basic.Password)),
		).Message("basic username and password must be 1-512 bytes"),
		constraint.When(constraint.NotEquals(r.AuthParameters.OAuth, nil)).Require(
			constraint.NotEquals(r.AuthParameters.OAuth.AuthorizationEndpoint, nil),
			constraint.Expr("@core.byte-length(input.endpoint ?? '') >= 1 && "+
				"@core.byte-length(input.endpoint ?? '') <= 2048",
				constraint.Bind("endpoint", r.AuthParameters.OAuth.AuthorizationEndpoint)),
			constraint.NotEquals(r.AuthParameters.OAuth.HttpMethod, nil),
			constraint.OneOf(r.AuthParameters.OAuth.HttpMethod, "GET", "POST", "PUT"),
			constraint.NotEquals(r.AuthParameters.OAuth.OAuthHttpParameters, nil),
		).Message("oauth requires a 1-2048 byte endpoint, GET/POST/PUT and oauth-http-parameters"),
		constraint.When(constraint.NotEquals(r.AuthParameters.OAuth.ClientParameters, nil)).Require(
			constraint.NotEquals(r.AuthParameters.OAuth.ClientParameters.ClientID, nil),
			constraint.NotEquals(r.AuthParameters.OAuth.ClientParameters.ClientSecret, nil),
			constraint.Expr("@core.byte-length(input.id ?? '') >= 1 && "+
				"@core.byte-length(input.id ?? '') <= 512",
				constraint.Bind("id", r.AuthParameters.OAuth.ClientParameters.ClientID)),
			constraint.Expr("@core.byte-length(input.secret ?? '') >= 1 && "+
				"@core.byte-length(input.secret ?? '') <= 512",
				constraint.Bind("secret", r.AuthParameters.OAuth.ClientParameters.ClientSecret)),
		).Message("oauth client-id and client-secret must be 1-512 bytes"),
		constraint.When(constraint.NotEquals(r.AuthParameters.InvocationHttpParameters, nil)).Require(
			constraint.Any(
				constraint.NotEquals(r.AuthParameters.InvocationHttpParameters.Body, nil),
				constraint.NotEquals(r.AuthParameters.InvocationHttpParameters.Header, nil),
				constraint.NotEquals(r.AuthParameters.InvocationHttpParameters.QueryString, nil),
			),
		).Message("invocation-http-parameters requires body, header or query-string"),
		constraint.When(constraint.NotEquals(r.AuthParameters.OAuth.OAuthHttpParameters, nil)).Require(
			constraint.Any(
				constraint.NotEquals(r.AuthParameters.OAuth.OAuthHttpParameters.Body, nil),
				constraint.NotEquals(r.AuthParameters.OAuth.OAuthHttpParameters.Header, nil),
				constraint.NotEquals(r.AuthParameters.OAuth.OAuthHttpParameters.QueryString, nil),
			),
		).Message("oauth-http-parameters requires body, header or query-string"),
		constraint.When(constraint.NotEquals(r.InvocationConnectivityParameters, nil)).Require(
			constraint.NotEquals(r.InvocationConnectivityParameters.ResourceParameters, nil),
			constraint.NotEquals(
				r.InvocationConnectivityParameters.ResourceParameters.ResourceConfigurationArn, nil),
		).Message("invocation connectivity requires resource-parameters and resource-configuration-arn"),
		constraint.When(constraint.NotEquals(r.AuthParameters.ConnectivityParameters, nil)).Require(
			constraint.NotEquals(r.AuthParameters.ConnectivityParameters.ResourceParameters, nil),
			constraint.NotEquals(
				r.AuthParameters.ConnectivityParameters.ResourceParameters.ResourceConfigurationArn, nil),
		).Message("auth connectivity requires resource-parameters and resource-configuration-arn"),
		constraint.Must(constraint.Expr("@core.byte-length(input.description ?? '') <= 512",
			constraint.Bind("description", r.Description))).
			Message("description must be at most 512 bytes"),
		constraint.Must(constraint.Expr("@core.byte-length(input.key ?? '') <= 2048",
			constraint.Bind("key", r.KmsKeyIdentifier))).
			Message("kms-key-identifier must be at most 2048 bytes"),
		constraint.Must(constraint.IsMatch(r.KmsKeyIdentifier, `^[a-zA-Z0-9_\-/:]*$`)).
			Message("kms-key-identifier contains invalid characters"),
	}
}

func (r *ConnectionResource) ResourceDefinition() runtime.ResourceDefinition[
	ConnectionResource, *ConnectionResourceOutput, *awsCfg,
] {
	return runtime.ResourceDefinition[ConnectionResource, *ConnectionResourceOutput, *awsCfg]{
		SchemaVersion: 1,
		Validate: func(_ context.Context, in ConnectionResource, _ *awsCfg) error {
			_, err := in.prepareConnection(in.Name)
			return err
		},
		Replace: runtime.Replacement[ConnectionResource, *ConnectionResourceOutput, *awsCfg]{
			Fields: []runtime.AnyInputField[ConnectionResource]{
				runtime.InputField(func(in *ConnectionResource) *string { return &in.Name }),
			},
			ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
				runtime.ConfigurationField(func(cfg *awsCfg) **string { return &cfg.Region }),
			},
		},
	}
}
