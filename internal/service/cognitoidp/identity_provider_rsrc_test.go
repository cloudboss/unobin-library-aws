package cognitoidp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"testing"

	idp "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type providerFake struct {
	calls             []any
	region            string
	response          *idp.DescribeIdentityProviderOutput
	writeErr, readErr error
}

func (f *providerFake) Options() idp.Options {
	return idp.Options{Region: f.region}
}

func (f *providerFake) CreateIdentityProvider(
	ctx context.Context, in *idp.CreateIdentityProviderInput, _ ...func(*idp.Options),
) (*idp.CreateIdentityProviderOutput, error) {
	f.calls = append(f.calls, in)
	return &idp.CreateIdentityProviderOutput{
		IdentityProvider: &types.IdentityProviderType{ProviderName: new("ignored")},
	}, errors.Join(ctx.Err(), f.writeErr)
}

func (f *providerFake) DescribeIdentityProvider(
	ctx context.Context, in *idp.DescribeIdentityProviderInput, _ ...func(*idp.Options),
) (*idp.DescribeIdentityProviderOutput, error) {
	f.calls = append(f.calls, in)
	return f.response, errors.Join(ctx.Err(), f.readErr)
}

func (f *providerFake) UpdateIdentityProvider(
	ctx context.Context, in *idp.UpdateIdentityProviderInput, _ ...func(*idp.Options),
) (*idp.UpdateIdentityProviderOutput, error) {
	f.calls = append(f.calls, in)
	return &idp.UpdateIdentityProviderOutput{
		IdentityProvider: &types.IdentityProviderType{ProviderName: new("ignored")},
	}, errors.Join(ctx.Err(), f.writeErr)
}

func (f *providerFake) DeleteIdentityProvider(
	ctx context.Context, in *idp.DeleteIdentityProviderInput, _ ...func(*idp.Options),
) (*idp.DeleteIdentityProviderOutput, error) {
	f.calls = append(f.calls, in)
	return nil, errors.Join(ctx.Err(), f.writeErr)
}

func providerFixture() (*IdentityProviderResource, identityProviderPrior, *providerFake) {
	f := &providerFake{response: &idp.DescribeIdentityProviderOutput{
		IdentityProvider: &types.IdentityProviderType{
			UserPoolId: new("pool"), ProviderName: new("provider"), ProviderType: "OIDC",
		},
	}}
	r := &IdentityProviderResource{
		UserPoolID: "pool", ProviderName: "provider", ProviderType: "OIDC",
		ProviderDetails: map[string]string{"client_secret": "value"},
		clientFor: func(_ context.Context, cfg *awsCfg) (identityProviderAPI, error) {
			f.region = *cfg.Region
			return f, nil
		},
	}
	prior := identityProviderPrior{
		Inputs: *r,
		Outputs: &IdentityProviderResourceOutput{
			UserPoolID: "pool", ProviderName: "provider", ProviderType: "OIDC", Region: "east",
			ProviderDetails: maps.Clone(r.ProviderDetails), IDPIdentifiers: []string{},
			AttributeMapping: map[string]string{},
		},
		Configuration: &awsCfg{Region: new("previous")},
	}
	return r, prior, f
}

func providerDescribe() *idp.DescribeIdentityProviderInput {
	return &idp.DescribeIdentityProviderInput{UserPoolId: new("pool"), ProviderName: new("provider")}
}

func providerCreate() *idp.CreateIdentityProviderInput {
	return &idp.CreateIdentityProviderInput{
		UserPoolId: new("pool"), ProviderName: new("provider"), ProviderType: "OIDC",
		ProviderDetails: map[string]string{"client_secret": "value"},
	}
}

func TestIdentityProviderCreate(t *testing.T) {
	r, _, f := providerFixture()
	cfg := &awsCfg{Region: new("west")}
	got, err := r.Create(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, []any{providerCreate(), providerDescribe()}, f.calls)
	assert.Equal(t, &IdentityProviderResourceOutput{
		UserPoolID: "pool", ProviderName: "provider", ProviderType: "OIDC", Region: "west",
		ProviderDetails: map[string]string{}, AttributeMapping: map[string]string{},
		IDPIdentifiers: []string{},
	}, got)

	f.calls = nil
	r.ProviderDetails["empty"] = ""
	r.ProviderDetails["ActiveEncryptionCertificate"] = "cert"
	r.AttributeMapping = &map[string]string{"email": "mail", "name": ""}
	r.IDPIdentifiers = &[]string{"z", "a", "z"}
	remote := f.response.IdentityProvider
	remote.ProviderDetails = maps.Clone(r.ProviderDetails)
	remote.ProviderDetails["endpoint"] = "generated"
	remote.AttributeMapping = map[string]string{"email": "mail", "name": "", "username": "sub"}
	remote.IdpIdentifiers = []string{"b", "b", "a"}
	remote.ProviderType = "SAML"
	got, err = r.Create(t.Context(), cfg)
	require.NoError(t, err)
	in := providerCreate()
	in.ProviderDetails["empty"] = ""
	in.ProviderDetails["ActiveEncryptionCertificate"] = "cert"
	in.AttributeMapping = map[string]string{"email": "mail", "name": ""}
	in.IdpIdentifiers = []string{"z", "a", "z"}
	assert.Equal(t, []any{in, providerDescribe()}, f.calls)
	assert.Equal(t, &IdentityProviderResourceOutput{
		UserPoolID: "pool", ProviderName: "provider", ProviderType: "SAML", Region: "west",
		ProviderDetails: map[string]string{
			"client_secret": "value", "empty": "", "ActiveEncryptionCertificate": "cert",
			"endpoint": "generated",
		},
		AttributeMapping: map[string]string{"email": "mail", "name": "", "username": "sub"},
		IDPIdentifiers:   []string{"b", "b", "a"},
	}, got)

	f.calls = nil
	r.ProviderDetails = map[string]string{}
	r.AttributeMapping = &map[string]string{}
	r.IDPIdentifiers = &[]string{}
	f.writeErr = errors.New("missing details")
	_, err = r.Create(t.Context(), cfg)
	require.ErrorIs(t, err, f.writeErr)
	in = providerCreate()
	in.ProviderDetails = nil
	assert.Equal(t, []any{in}, f.calls)
}

func TestIdentityProviderUpdate(t *testing.T) {
	type fields = map[string]string
	for _, tc := range []struct {
		name    string
		mapping *fields
		ids     *[]string
		details fields
		want    *idp.UpdateIdentityProviderInput
	}{
		{"unmanaged mapping", nil, nil, nil, nil},
		{"mapping", &fields{"name": "subject"}, nil, nil,
			&idp.UpdateIdentityProviderInput{AttributeMapping: fields{"name": "subject"}}},
		{"clear mapping", &fields{}, nil, nil,
			&idp.UpdateIdentityProviderInput{AttributeMapping: fields{}}},
		{"identifiers", nil, &[]string{"c", "b", "c"}, nil,
			&idp.UpdateIdentityProviderInput{IdpIdentifiers: []string{"c", "b", "c"}}},
		{"certificate", nil, nil, fields{"ActiveEncryptionCertificate": "cert"},
			&idp.UpdateIdentityProviderInput{ProviderDetails: fields{}}},
		{"combined", &fields{}, &[]string{"test"}, fields{
			"ActiveEncryptionCertificate": "cert", "activeEncryptionCertificate": "a",
			"client_secret": "new", "empty": "",
		}, &idp.UpdateIdentityProviderInput{
			AttributeMapping: fields{}, IdpIdentifiers: []string{"test"},
			ProviderDetails: fields{"activeEncryptionCertificate": "a", "client_secret": "new", "empty": ""},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, prior, f := providerFixture()
			prior.Outputs.AttributeMapping = fields{"username": "sub"}
			prior.Outputs.ProviderDetails["issuer"] = "generated"
			r.AttributeMapping = tc.mapping
			r.IDPIdentifiers = tc.ids
			if tc.details != nil {
				r.ProviderDetails = maps.Clone(tc.details)
			}
			r.UserPoolID, r.ProviderName = "other", "new"
			got, err := r.Update(t.Context(), &awsCfg{Region: new("west")}, prior)
			require.NoError(t, err)
			if tc.want == nil {
				assert.Nil(t, f.calls)
				assert.Equal(t, prior.Outputs, got)
				return
			}
			tc.want.UserPoolId = new("pool")
			tc.want.ProviderName = new("provider")
			assert.Equal(t, []any{tc.want, providerDescribe()}, f.calls)
			assert.Equal(t, &IdentityProviderResourceOutput{
				UserPoolID: "pool", ProviderName: "provider", Region: "east", ProviderType: "OIDC",
				ProviderDetails: fields{}, AttributeMapping: fields{}, IDPIdentifiers: []string{},
			}, got)
			if tc.details != nil {
				assert.Equal(t, tc.details, r.ProviderDetails)
			}
		})
	}
}

func TestIdentityProviderObservedDrift(t *testing.T) {
	r, prior, f := providerFixture()
	prior.Inputs.AttributeMapping = &map[string]string{"email": "mail"}
	prior.Inputs.IDPIdentifiers = &[]string{"a", "b"}
	prior.Outputs.IDPIdentifiers = []string{"a", "b"}
	prior.Outputs.AttributeMapping = map[string]string{"email": "mail"}
	observed := *prior.Outputs
	prior.Observed = &observed
	observed.AttributeMapping = map[string]string{"username": "sub"}
	got, err := r.Update(t.Context(), nil, prior)
	require.NoError(t, err)
	assert.Equal(t, []any{&idp.UpdateIdentityProviderInput{
		UserPoolId: new("pool"), ProviderName: new("provider"), IdpIdentifiers: []string{},
	}, providerDescribe()}, f.calls)
	require.NotNil(t, got)
	f.calls = nil
	r.IDPIdentifiers = prior.Inputs.IDPIdentifiers
	got, err = r.Update(t.Context(), nil, prior)
	require.NoError(t, err)
	assert.Equal(t, &observed, got)
	assert.Nil(t, f.calls)
	r.AttributeMapping = prior.Inputs.AttributeMapping
	observed.IDPIdentifiers = []string{"b", "a"}
	observed.ProviderDetails = map[string]string{"client_secret": "drift"}
	_, err = r.Update(t.Context(), nil, prior)
	require.NoError(t, err)
	assert.Equal(t, []any{&idp.UpdateIdentityProviderInput{
		UserPoolId: new("pool"), ProviderName: new("provider"), IdpIdentifiers: []string{"a", "b"},
		AttributeMapping: map[string]string{"email": "mail"},
		ProviderDetails:  map[string]string{"client_secret": "value"},
	}, providerDescribe()}, f.calls)
}

func TestIdentityProviderMissingKey(t *testing.T) {
	r, prior, _ := providerFixture()
	r.clientFor = func(context.Context, *awsCfg) (identityProviderAPI, error) {
		t.Fatal("client called without key")
		return nil, nil
	}
	for _, o := range []*IdentityProviderResourceOutput{
		nil, {UserPoolID: "pool"}, {ProviderName: "provider"},
	} {
		prior.Outputs = o
		_, err := r.Read(t.Context(), nil, prior)
		require.ErrorContains(t, err, "prior")
		_, err = r.Update(t.Context(), nil, prior)
		require.ErrorContains(t, err, "prior")
		require.ErrorContains(t, r.Delete(t.Context(), nil, prior), "prior")
	}
}

func TestIdentityProviderAbsenceAndErrors(t *testing.T) {
	cfg := &awsCfg{Region: new("west")}
	absent := fmt.Errorf("wrapped: %w", &types.ResourceNotFoundException{})
	denied := errors.New("ResourceNotFoundException")
	update := &idp.UpdateIdentityProviderInput{
		UserPoolId: new("pool"), ProviderName: new("provider"), IdpIdentifiers: []string{"id"},
	}
	deletion := &idp.DeleteIdentityProviderInput{
		UserPoolId: new("pool"), ProviderName: new("provider"),
	}
	for _, tc := range []struct {
		name   string
		result *idp.DescribeIdentityProviderOutput
		err    error
	}{
		{"typed", nil, absent}, {"nil", nil, nil}, {"empty", &idp.DescribeIdentityProviderOutput{}, nil},
		{"unrelated", nil, denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, prior, f := providerFixture()
			f.response, f.readErr = tc.result, tc.err
			_, err := r.Create(t.Context(), cfg)
			require.ErrorContains(t, err, "describe")
			require.NotErrorIs(t, err, runtime.ErrNotFound)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)
			}
			assert.Equal(t, []any{providerCreate(), providerDescribe()}, f.calls)
			f.calls = nil
			r.UserPoolID, r.ProviderName = "new", "new"
			want := runtime.ErrNotFound
			if tc.err == denied {
				want = denied
			}
			_, err = r.Read(t.Context(), cfg, prior)
			require.ErrorIs(t, err, want)
			assert.Equal(t, "east", f.region)
			assert.Equal(t, []any{providerDescribe()}, f.calls)
			f.calls = nil
			r.IDPIdentifiers = &[]string{"id"}
			_, err = r.Update(t.Context(), cfg, prior)
			require.ErrorIs(t, err, want)
			assert.Equal(t, []any{update, providerDescribe()}, f.calls)
		})
	}
	for _, failure := range []error{nil, absent, denied, context.Canceled} {
		r, prior, f := providerFixture()
		ctx, cancel := context.WithCancel(t.Context())
		if failure == context.Canceled {
			cancel()
		} else {
			f.writeErr = failure
		}
		if failure != nil {
			_, err := r.Create(ctx, cfg)
			require.ErrorIs(t, err, failure)
			require.ErrorContains(t, err, "create")
			require.NotContains(t, err.Error(), "client_secret")
			assert.Equal(t, []any{providerCreate()}, f.calls)
			f.calls = nil
			r.IDPIdentifiers = &[]string{"id"}
			_, err = r.Update(ctx, cfg, prior)
			require.ErrorIs(t, err, failure)
			require.ErrorContains(t, err, "update")
			assert.Equal(t, []any{update}, f.calls)
			f.calls = nil
		}
		r.UserPoolID, r.ProviderName = "new", "new"
		err := r.Delete(ctx, cfg, prior)
		cancel()
		if failure == nil || failure == absent {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, failure)
			require.ErrorContains(t, err, "delete")
		}
		assert.Equal(t, []any{deletion}, f.calls)
		assert.Equal(t, "east", f.region)
	}
}
