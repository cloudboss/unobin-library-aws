package cognitoidp

import (
	"context"
	"errors"
	"fmt"
	"testing"

	idp "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/document"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type brandingCall struct {
	input  any
	output any
	err    error
}

type brandingFake struct {
	t     *testing.T
	calls []brandingCall
}

func brandingScript(t *testing.T, calls ...brandingCall) *brandingFake {
	f := &brandingFake{t, calls}
	t.Cleanup(func() { assert.Empty(t, f.calls) })
	return f
}

func brandingReply[T any](f *brandingFake, ctx context.Context, in any) (*T, error) {
	f.t.Helper()
	require.Equal(f.t, f.t.Context(), ctx)
	require.NotEmpty(f.t, f.calls, "unexpected request %#v", in)
	call := f.calls[0]
	f.calls = f.calls[1:]
	require.Equal(f.t, call.input, in)
	if call.output == nil {
		return nil, call.err
	}
	return call.output.(*T), call.err
}

func (f *brandingFake) CreateManagedLoginBranding(
	ctx context.Context, in *idp.CreateManagedLoginBrandingInput, _ ...func(*idp.Options),
) (*idp.CreateManagedLoginBrandingOutput, error) {
	return brandingReply[idp.CreateManagedLoginBrandingOutput](f, ctx, in)
}

func (f *brandingFake) DescribeManagedLoginBranding(
	ctx context.Context, in *idp.DescribeManagedLoginBrandingInput, _ ...func(*idp.Options),
) (*idp.DescribeManagedLoginBrandingOutput, error) {
	return brandingReply[idp.DescribeManagedLoginBrandingOutput](f, ctx, in)
}

func (f *brandingFake) DescribeManagedLoginBrandingByClient(
	ctx context.Context, in *idp.DescribeManagedLoginBrandingByClientInput, _ ...func(*idp.Options),
) (*idp.DescribeManagedLoginBrandingByClientOutput, error) {
	return brandingReply[idp.DescribeManagedLoginBrandingByClientOutput](f, ctx, in)
}

func (f *brandingFake) ListUserPoolClients(
	ctx context.Context, in *idp.ListUserPoolClientsInput, _ ...func(*idp.Options),
) (*idp.ListUserPoolClientsOutput, error) {
	return brandingReply[idp.ListUserPoolClientsOutput](f, ctx, in)
}

func (f *brandingFake) UpdateManagedLoginBranding(
	ctx context.Context, in *idp.UpdateManagedLoginBrandingInput, _ ...func(*idp.Options),
) (*idp.UpdateManagedLoginBrandingOutput, error) {
	return brandingReply[idp.UpdateManagedLoginBrandingOutput](f, ctx, in)
}

func (f *brandingFake) DeleteManagedLoginBranding(
	ctx context.Context, in *idp.DeleteManagedLoginBrandingInput, _ ...func(*idp.Options),
) (*idp.DeleteManagedLoginBrandingOutput, error) {
	return brandingReply[idp.DeleteManagedLoginBrandingOutput](f, ctx, in)
}

func recordedBranding() *ManagedLoginBrandingResourceOutput {
	return &ManagedLoginBrandingResourceOutput{
		UserPoolID: "pool", ClientID: "client", ManagedLoginBrandingID: "style",
		Assets: []BrandingAsset{},
	}
}

func describeBranding(merged bool, out *types.ManagedLoginBrandingType) brandingCall {
	return brandingCall{
		input: &idp.DescribeManagedLoginBrandingInput{
			UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"), ReturnMergedResources: merged,
		},
		output: &idp.DescribeManagedLoginBrandingOutput{ManagedLoginBranding: out},
	}
}

func listBranding(token, next *string, ids ...*string) brandingCall {
	result := &idp.ListUserPoolClientsOutput{NextToken: next}
	for _, id := range ids {
		result.UserPoolClients = append(result.UserPoolClients,
			types.UserPoolClientDescription{ClientId: id})
	}
	return brandingCall{
		input:  &idp.ListUserPoolClientsInput{UserPoolId: new("pool"), NextToken: token},
		output: result,
	}
}

func lookupBranding(client string, result *types.ManagedLoginBrandingType) brandingCall {
	return brandingCall{
		input: &idp.DescribeManagedLoginBrandingByClientInput{
			UserPoolId: new("pool"), ClientId: new(client),
		},
		output: &idp.DescribeManagedLoginBrandingByClientOutput{ManagedLoginBranding: result},
	}
}

func TestManagedLoginBrandingAssets(t *testing.T) {
	binary := BrandingAsset{"FORM_LOGO", "LIGHT", "PNG", new("/wA="), new("logo")}
	empty := BrandingAsset{"FORM_LOGO", "LIGHT", "PNG", new(""), new("")}
	missing := BrandingAsset{"FORM_LOGO", "LIGHT", "PNG", nil, nil}
	r := ManagedLoginBrandingResource{
		UserPoolID: "pool", ClientID: "client", UseCognitoProvidedValues: new(true),
		Assets: &[]BrandingAsset{binary, missing, empty, {"FORM_LOGO", "LIGHT", "PNG", new(""), new("")}},
	}
	expected := []types.AssetType{
		{Category: "FORM_LOGO", ColorMode: "LIGHT", Extension: "PNG", Bytes: []byte{}},
		{Category: "FORM_LOGO", ColorMode: "LIGHT", Extension: "PNG",
			Bytes: []byte{}, ResourceId: new("")},
		{Category: "FORM_LOGO", ColorMode: "LIGHT", Extension: "PNG",
			Bytes: []byte{255, 0}, ResourceId: new("logo")},
	}
	custom := &types.ManagedLoginBrandingType{
		ManagedLoginBrandingId: new("style"), UserPoolId: new("pool"), Assets: expected,
		Settings: document.NewLazyDocument(map[string]any{"nested": []any{true, nil, 1.0}}),
	}
	merged := &types.ManagedLoginBrandingType{
		UseCognitoProvidedValues: true, Settings: document.NewLazyDocument(map[string]any{"a": true}),
	}
	fake := brandingScript(t, brandingCall{
		input: &idp.CreateManagedLoginBrandingInput{
			UserPoolId: new("pool"), ClientId: new("client"), Assets: expected,
			UseCognitoProvidedValues: true,
		},
		output: &idp.CreateManagedLoginBrandingOutput{ManagedLoginBranding: custom},
	}, describeBranding(true, merged))
	created, err := r.create(t.Context(), fake)
	require.NoError(t, err)
	want := recordedBranding()
	want.Assets = []BrandingAsset{missing, empty, binary}
	want.SettingsAll = new(`{"a":true}`)
	require.Equal(t, want, created)

	typed := lookupBranding("", nil)
	typed.err = fmt.Errorf("lookup: %w", &types.ResourceNotFoundException{})
	absent := lookupBranding("nil", nil)
	absent.output = nil
	fake = brandingScript(t, describeBranding(false, custom), describeBranding(true, merged),
		listBranding(nil, new("p2"), new("one"), new("none"), nil),
		lookupBranding("one", custom), lookupBranding("none", nil), typed,
		listBranding(new("p2"), new("p3")),
		listBranding(new("p3"), nil, new("nil"), new("two"), new("three")),
		absent, lookupBranding("two", custom),
		lookupBranding("three", &types.ManagedLoginBrandingType{ManagedLoginBrandingId: new("other")}),
	)
	got, err := created.read(t.Context(), fake)
	require.NoError(t, err)
	want.ClientID = "two"
	want.Settings = new(`{"nested":[true,null,1]}`)
	want.Assets[1].Bytes = nil
	assert.Equal(t, want, got)
}

func TestManagedLoginBrandingSettings(t *testing.T) {
	for _, tc := range []struct {
		text *string
		doc  document.Interface
	}{
		{nil, nil},
		{new("null"), document.NewLazyDocument(nil)},
		{new(`{ "a": [1, false] }`), document.NewLazyDocument(map[string]any{"a": []any{1.0, false}})},
	} {
		r := ManagedLoginBrandingResource{
			UserPoolID: "pool", ClientID: "client", Settings: tc.text,
		}
		if tc.text == nil {
			r.UseCognitoProvidedValues = new(false)
		}
		fake := brandingScript(t, brandingCall{
			input: &idp.CreateManagedLoginBrandingInput{
				UserPoolId: new("pool"), ClientId: new("client"), Settings: tc.doc, Assets: []types.AssetType{},
			},
			output: &idp.CreateManagedLoginBrandingOutput{
				ManagedLoginBranding: &types.ManagedLoginBrandingType{
					ManagedLoginBrandingId: new("style"), UseCognitoProvidedValues: true,
				}},
		}, describeBranding(true, &types.ManagedLoginBrandingType{Settings: tc.doc}))
		got, err := r.create(t.Context(), fake)
		require.NoError(t, err)
		want := recordedBranding()
		want.UseCognitoProvidedValues = true
		want.Settings = tc.text
		want.SettingsAll = tc.text
		if tc.text != nil && *tc.text != "null" {
			want.SettingsAll = new(`{"a":[1,false]}`)
		}
		assert.Equal(t, want, got)
	}
}

func TestManagedLoginBrandingUpdate(t *testing.T) {
	asset := BrandingAsset{Category: "FORM_LOGO", ColorMode: "LIGHT", Extension: "SVG"}
	for _, tc := range []struct {
		name     string
		old      *string
		flag     *bool
		desired  *string
		observed *ManagedLoginBrandingResourceOutput
		send     bool
	}{
		{"edit", new("{}"), nil, new("false"), nil, true},
		{"to custom", nil, nil, new("false"), nil, true},
		{"to defaults", new("{}"), new(true), nil, nil, false},
		{"disable", nil, new(false), nil, nil, false},
		{"drift", new("false"), nil, new("false"), recordedBranding(), true},
		{"explicit flag drift", nil, new(true), nil, recordedBranding(), false},
		{"to matching custom", nil, nil, new("false"),
			&ManagedLoginBrandingResourceOutput{Settings: new("false")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := brandingPrior{Outputs: recordedBranding(), Observed: tc.observed}
			prior.Inputs.Settings = tc.old
			if tc.old == nil {
				prior.Inputs.UseCognitoProvidedValues = new(true)
			}
			r := ManagedLoginBrandingResource{UserPoolID: "pool", ClientID: "client",
				Settings: tc.desired, UseCognitoProvidedValues: tc.flag, Assets: &[]BrandingAsset{asset},
			}
			in := &idp.UpdateManagedLoginBrandingInput{
				UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"),
				Assets: []types.AssetType{{
					Category: "FORM_LOGO", ColorMode: "LIGHT", Extension: "SVG", Bytes: []byte{},
				}},
				UseCognitoProvidedValues: tc.flag != nil && *tc.flag,
			}
			if tc.send {
				in.Settings = document.NewLazyDocument(false)
			}
			fake := brandingScript(t, brandingCall{
				input: in, output: &idp.UpdateManagedLoginBrandingOutput{
					ManagedLoginBranding: &types.ManagedLoginBrandingType{
						ManagedLoginBrandingId: new("ignored"),
					},
				},
			},
				describeBranding(true, &types.ManagedLoginBrandingType{
					UseCognitoProvidedValues: true, Settings: document.NewLazyDocument(nil),
				}))
			got, err := r.update(t.Context(), fake, prior)
			require.NoError(t, err)
			want := recordedBranding()
			want.Settings = tc.desired
			want.Assets = []BrandingAsset{asset}
			want.SettingsAll = new("null")
			want.UseCognitoProvidedValues = true
			assert.Equal(t, want, got)
		})
	}
}

func TestManagedLoginBrandingComputedDrift(t *testing.T) {
	prior := recordedBranding()
	prior.Settings = new(` { "b":2,"a":1 } `)
	prior.SettingsAll = new(`{"y":1, "x":2}`)
	custom := &types.ManagedLoginBrandingType{
		UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"),
		Settings: document.NewLazyDocument(map[string]any{"a": 1, "b": 2}),
	}
	merged := &types.ManagedLoginBrandingType{
		Settings: document.NewLazyDocument(map[string]any{"x": 2, "y": 1}),
	}
	fake := brandingScript(t, describeBranding(false, custom), describeBranding(true, merged),
		listBranding(nil, nil))
	got, err := prior.read(t.Context(), fake)
	require.NoError(t, err)
	require.Equal(t, prior, got)
	r := ManagedLoginBrandingResource{UserPoolID: "pool", ClientID: "client", Settings: prior.Settings}
	for _, flag := range []bool{false, true} {
		prior.UseCognitoProvidedValues = flag
		got.UseCognitoProvidedValues = flag
		got.SettingsAll = new("{}")
		want := *got
		updated, err := r.update(t.Context(), fake, brandingPrior{
			Inputs: r, Outputs: prior, Observed: got,
		})
		require.NoError(t, err)
		assert.Equal(t, &want, updated)
	}
}

func TestManagedLoginBrandingLookupErrors(t *testing.T) {
	missing := fmt.Errorf("missing: %w", &types.ResourceNotFoundException{})
	failure := errors.New("access denied")
	custom := &types.ManagedLoginBrandingType{
		UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"),
	}
	for stage := range 5 {
		for _, err := range []error{nil, missing, failure, context.Canceled} {
			calls := []brandingCall{describeBranding(false, custom), describeBranding(true, custom),
				listBranding(nil, new("p2"), new("client")), lookupBranding("client", custom),
				listBranding(new("p2"), nil),
			}
			calls[stage].output = nil
			calls[stage].err = err
			if stage == 3 && (err == nil || err == missing) {
				continue
			}
			t.Run(fmt.Sprintf("stage%d/%v", stage, err), func(t *testing.T) {
				f := brandingScript(t, calls[:stage+1]...)
				_, got := recordedBranding().read(t.Context(), f)
				require.Error(t, got)
				if stage == 0 && (err == nil || err == missing) {
					assert.ErrorIs(t, got, runtime.ErrNotFound)
				} else {
					assert.NotErrorIs(t, got, runtime.ErrNotFound)
					if err != nil {
						assert.ErrorIs(t, got, err)
					}
				}
			})
		}
	}
	for _, merged := range []bool{false, true} {
		calls := []brandingCall{describeBranding(merged, nil)}
		if merged {
			calls = append([]brandingCall{describeBranding(false, custom)}, calls...)
		}
		_, err := recordedBranding().read(t.Context(), brandingScript(t, calls...))
		require.Error(t, err)
		assert.Equal(t, !merged, errors.Is(err, runtime.ErrNotFound))
	}
}

func TestManagedLoginBrandingWriteErrors(t *testing.T) {
	r := ManagedLoginBrandingResource{UserPoolID: "pool", ClientID: "client",
		UseCognitoProvidedValues: new(true), Assets: &[]BrandingAsset{}}
	create := &idp.CreateManagedLoginBrandingInput{UserPoolId: new("pool"), ClientId: new("client"),
		UseCognitoProvidedValues: true, Assets: []types.AssetType{}}
	update := &idp.UpdateManagedLoginBrandingInput{
		UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"),
		UseCognitoProvidedValues: true, Assets: []types.AssetType{}}
	prior := brandingPrior{Outputs: recordedBranding()}
	prior.Inputs.Settings = new("{}")
	for _, out := range []*idp.CreateManagedLoginBrandingOutput{
		nil, {}, {ManagedLoginBranding: &types.ManagedLoginBrandingType{}},
		{ManagedLoginBranding: &types.ManagedLoginBrandingType{ManagedLoginBrandingId: new("")}},
	} {
		_, err := r.create(t.Context(), brandingScript(t, brandingCall{input: create, output: out}))
		require.Error(t, err)
	}
	for _, cause := range []error{context.Canceled, &types.ResourceNotFoundException{},
		errors.New("denied")} {
		for _, after := range []bool{false, true} {
			calls := []brandingCall{{input: create, err: cause}}
			if after {
				calls = []brandingCall{{input: create, output: &idp.CreateManagedLoginBrandingOutput{
					ManagedLoginBranding: &types.ManagedLoginBrandingType{ManagedLoginBrandingId: new("style")},
				}}, {input: describeBranding(true, nil).input, err: cause}}
			}
			_, err := r.create(t.Context(), brandingScript(t, calls...))
			require.ErrorIs(t, err, cause)
			assert.NotErrorIs(t, err, runtime.ErrNotFound)
			calls[0].input = update
			calls[0].output = nil
			_, err = r.update(t.Context(), brandingScript(t, calls...), prior)
			require.ErrorIs(t, err, cause)
			assert.NotErrorIs(t, err, runtime.ErrNotFound)
		}
	}
}

func TestManagedLoginBrandingConversionErrors(t *testing.T) {
	fake := brandingScript(t)
	for _, r := range []ManagedLoginBrandingResource{
		{Settings: new("")}, {Settings: new("{")}, {Settings: new("1e999")},
		{Assets: &[]BrandingAsset{{Bytes: new("bad!")}}},
	} {
		_, err := r.create(t.Context(), fake)
		require.Error(t, err)
	}
	_, err := brandingSettings(document.NewLazyDocument(make(chan int)), nil)
	require.Error(t, err)
}

func TestManagedLoginBrandingDelete(t *testing.T) {
	denied := errors.New("denied")
	for _, cause := range []error{nil, fmt.Errorf("wrapped: %w", &types.ResourceNotFoundException{}),
		denied, context.Canceled} {
		fake := brandingScript(t, brandingCall{input: &idp.DeleteManagedLoginBrandingInput{
			UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"),
		}, err: cause})
		err := recordedBranding().delete(t.Context(), fake)
		if cause == denied || cause == context.Canceled {
			require.ErrorIs(t, err, cause)
		} else {
			require.NoError(t, err)
		}
	}
}

func TestManagedLoginBrandingRecordedPool(t *testing.T) {
	for _, pool := range []string{"pool", "unexpected"} {
		custom := &types.ManagedLoginBrandingType{
			UserPoolId: new(pool), ManagedLoginBrandingId: new("style"),
		}
		merged := &types.ManagedLoginBrandingType{Assets: []types.AssetType{{Category: "FORM_LOGO"}},
			UseCognitoProvidedValues: true}
		fake := brandingScript(t, describeBranding(false, custom), describeBranding(true, merged),
			listBranding(nil, nil, new("other")),
			lookupBranding("other", &types.ManagedLoginBrandingType{
				ManagedLoginBrandingId: new("unrelated"),
			}))
		got, err := recordedBranding().read(t.Context(), fake)
		require.NoError(t, err)
		want := recordedBranding()
		want.UserPoolID = pool
		assert.Equal(t, want, got)
	}
}

func TestManagedLoginBrandingEmptyAssetUpdate(t *testing.T) {
	for _, assets := range []*[]BrandingAsset{nil, {}} {
		for _, flag := range []bool{true, false} {
			r := ManagedLoginBrandingResource{
				UserPoolID: "pool", ClientID: "client", Assets: assets, UseCognitoProvidedValues: new(flag),
			}
			prior := brandingPrior{Outputs: recordedBranding()}
			prior.Inputs.Settings = new("{}")
			fake := brandingScript(t, brandingCall{input: &idp.UpdateManagedLoginBrandingInput{
				UserPoolId: new("pool"), ManagedLoginBrandingId: new("style"),
				Assets: []types.AssetType{}, UseCognitoProvidedValues: flag,
			}}, describeBranding(true, &types.ManagedLoginBrandingType{}))
			got, err := r.update(t.Context(), fake, prior)
			require.NoError(t, err)
			assert.Equal(t, recordedBranding(), got)
		}
	}
}
