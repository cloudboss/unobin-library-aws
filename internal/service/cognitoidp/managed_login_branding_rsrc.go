package cognitoidp

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	idp "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/document"
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type BrandingAsset struct {
	Category   string  `ub:"category"`
	ColorMode  string  `ub:"color-mode"`
	Extension  string  `ub:"extension"`
	Bytes      *string `ub:"bytes"`
	ResourceID *string `ub:"resource-id"`
}

type ManagedLoginBrandingResource struct {
	UserPoolID               string           `ub:"user-pool-id"`
	ClientID                 string           `ub:"client-id"`
	Assets                   *[]BrandingAsset `ub:"assets"`
	Settings                 *string          `ub:"settings"`
	UseCognitoProvidedValues *bool            `ub:"use-cognito-provided-values"`
}

type ManagedLoginBrandingResourceOutput struct {
	UserPoolID               string          `ub:"user-pool-id"`
	ClientID                 string          `ub:"client-id"`
	ManagedLoginBrandingID   string          `ub:"managed-login-branding-id"`
	Assets                   []BrandingAsset `ub:"assets"`
	Settings                 *string         `ub:"settings"`
	SettingsAll              *string         `ub:"settings-all"`
	UseCognitoProvidedValues bool            `ub:"use-cognito-provided-values"`
}

type brandingPrior = runtime.Prior[
	ManagedLoginBrandingResource, *ManagedLoginBrandingResourceOutput, *awsCfg,
]

type brandingDefinition = runtime.ResourceDefinition[
	ManagedLoginBrandingResource, *ManagedLoginBrandingResourceOutput, *awsCfg,
]

type brandingAPI interface {
	CreateManagedLoginBranding(
		context.Context, *idp.CreateManagedLoginBrandingInput, ...func(*idp.Options),
	) (*idp.CreateManagedLoginBrandingOutput, error)
	DescribeManagedLoginBranding(
		context.Context, *idp.DescribeManagedLoginBrandingInput, ...func(*idp.Options),
	) (*idp.DescribeManagedLoginBrandingOutput, error)
	DescribeManagedLoginBrandingByClient(
		context.Context, *idp.DescribeManagedLoginBrandingByClientInput, ...func(*idp.Options),
	) (*idp.DescribeManagedLoginBrandingByClientOutput, error)
	ListUserPoolClients(
		context.Context, *idp.ListUserPoolClientsInput, ...func(*idp.Options),
	) (*idp.ListUserPoolClientsOutput, error)
	UpdateManagedLoginBranding(
		context.Context, *idp.UpdateManagedLoginBrandingInput, ...func(*idp.Options),
	) (*idp.UpdateManagedLoginBrandingOutput, error)
	DeleteManagedLoginBranding(
		context.Context, *idp.DeleteManagedLoginBrandingInput, ...func(*idp.Options),
	) (*idp.DeleteManagedLoginBrandingOutput, error)
}

func (r ManagedLoginBrandingResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.ExactlyOneOf(r.Settings, r.UseCognitoProvidedValues).
			Message("exactly one of settings and use-cognito-provided-values is required"),
		constraint.Must(constraint.IsFormat(r.Settings, constraint.FormatJSON)).
			Message("settings must be JSON"),
		constraint.Must(constraint.MaxItems(r.Assets, 40)).Message("assets holds at most 40 entries"),
		constraint.ForEach(r.Assets, func(a BrandingAsset) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.IsFormat(a.Bytes, constraint.FormatBase64)).
					Message("asset bytes must be base64"),
				constraint.Must(constraint.OneOf(
					a.Category, "", "FAVICON_ICO", "FAVICON_SVG", "EMAIL_GRAPHIC", "SMS_GRAPHIC",
					"AUTH_APP_GRAPHIC", "PASSWORD_GRAPHIC", "PASSKEY_GRAPHIC", "PAGE_HEADER_LOGO",
					"PAGE_HEADER_BACKGROUND", "PAGE_FOOTER_LOGO", "PAGE_FOOTER_BACKGROUND",
					"PAGE_BACKGROUND", "FORM_BACKGROUND", "FORM_LOGO", "IDP_BUTTON_ICON",
				)).Message("asset category is invalid"),
				constraint.Must(constraint.OneOf(a.ColorMode, "", "LIGHT", "DARK", "DYNAMIC")).
					Message("asset color-mode is invalid"),
				constraint.Must(constraint.OneOf(a.Extension, "", "ICO", "JPEG", "PNG", "SVG", "WEBP")).
					Message("asset extension is invalid"),
			}
		}),
	}
}

func (*ManagedLoginBrandingResource) ResourceDefinition() brandingDefinition {
	assets := runtime.InputField(func(r *ManagedLoginBrandingResource) **[]BrandingAsset {
		return &r.Assets
	})
	settings := runtime.InputField(func(r *ManagedLoginBrandingResource) **string {
		return &r.Settings
	})
	return brandingDefinition{
		SchemaVersion: 1,
		Validate: func(_ context.Context, r ManagedLoginBrandingResource, _ *awsCfg) error {
			_, err := r.prepare()
			return err
		},
		Equality: []runtime.InputEqualityRule[ManagedLoginBrandingResource]{
			runtime.EqualBy(settings, sameSettings),
			runtime.EqualBy(assets, func(a, b *[]BrandingAsset) bool {
				return reflect.DeepEqual(brandingAssets(a), brandingAssets(b))
			}),
		},
		Replace: runtime.Replacement[
			ManagedLoginBrandingResource, *ManagedLoginBrandingResourceOutput, *awsCfg,
		]{
			Fields: []runtime.AnyInputField[ManagedLoginBrandingResource]{
				assets,
				runtime.InputField(func(r *ManagedLoginBrandingResource) *string {
					return &r.UserPoolID
				}),
				runtime.InputField(func(r *ManagedLoginBrandingResource) *string {
					return &r.ClientID
				}),
			},
			Drift: []runtime.DriftRule[*ManagedLoginBrandingResourceOutput]{
				runtime.ReplaceOnDrift(
					runtime.OutputField(func(out *ManagedLoginBrandingResourceOutput) *string {
						return &out.ClientID
					}), runtime.Changed[string],
				),
				runtime.ReplaceOnDrift(
					runtime.OutputField(func(out *ManagedLoginBrandingResourceOutput) *[]BrandingAsset {
						return &out.Assets
					}), func(a, b []BrandingAsset) bool {
						return !reflect.DeepEqual(brandingAssets(&a), brandingAssets(&b))
					},
				),
			},
		},
		StableID: func(_ ManagedLoginBrandingResource, out *ManagedLoginBrandingResourceOutput,
		) (string, error) {
			return out.identity()
		},
	}
}

func (r *ManagedLoginBrandingResource) Create(ctx context.Context, cfg *awsCfg,
) (*ManagedLoginBrandingResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.create(ctx, client)
}

func (r *ManagedLoginBrandingResource) Read(ctx context.Context, cfg *awsCfg, prior brandingPrior,
) (*ManagedLoginBrandingResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return prior.Outputs.read(ctx, client)
}

func (r *ManagedLoginBrandingResource) Update(ctx context.Context, cfg *awsCfg, prior brandingPrior,
) (*ManagedLoginBrandingResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.update(ctx, client, prior)
}

func (r *ManagedLoginBrandingResource) Delete(ctx context.Context, cfg *awsCfg, prior brandingPrior,
) error {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return err
	}
	return prior.Outputs.delete(ctx, client)
}

func (r *ManagedLoginBrandingResource) create(ctx context.Context, client brandingAPI,
) (*ManagedLoginBrandingResourceOutput, error) {
	input, err := r.prepare()
	if err != nil {
		return nil, err
	}
	result, err := client.CreateManagedLoginBranding(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("create managed login branding: %w", err)
	}
	if result == nil || result.ManagedLoginBranding == nil {
		return nil, errors.New("create managed login branding returned no style")
	}
	style := result.ManagedLoginBranding
	return r.afterWrite(ctx, client, aws.ToString(style.ManagedLoginBrandingId), style)
}

func (out *ManagedLoginBrandingResourceOutput) read(ctx context.Context, client brandingAPI,
) (*ManagedLoginBrandingResourceOutput, error) {
	custom, err := out.describe(ctx, client, false)
	if err != nil {
		return nil, err
	}
	settings, err := brandingSettings(custom.Settings, out.Settings)
	if err != nil {
		return nil, err
	}
	merged, err := out.describe(ctx, client, true)
	if err != nil {
		return nil, err
	}
	all, err := brandingSettings(merged.Settings, out.SettingsAll)
	if err != nil {
		return nil, err
	}
	assets := make([]BrandingAsset, 0, len(custom.Assets))
	for _, a := range custom.Assets {
		asset := BrandingAsset{
			Category: string(a.Category), ColorMode: string(a.ColorMode), Extension: string(a.Extension),
			ResourceID: a.ResourceId,
		}
		if len(a.Bytes) > 0 {
			asset.Bytes = new(base64.StdEncoding.EncodeToString(a.Bytes))
		}
		assets = append(assets, asset)
	}
	observed := &ManagedLoginBrandingResourceOutput{
		UserPoolID:               aws.ToString(custom.UserPoolId),
		ManagedLoginBrandingID:   aws.ToString(custom.ManagedLoginBrandingId),
		ClientID:                 out.ClientID,
		Assets:                   brandingAssets(&assets),
		Settings:                 settings,
		SettingsAll:              all,
		UseCognitoProvidedValues: custom.UseCognitoProvidedValues,
	}
	if err := observed.findClient(ctx, client, out.UserPoolID); err != nil {
		return nil, err
	}
	return observed, nil
}

func (r *ManagedLoginBrandingResource) update(
	ctx context.Context, client brandingAPI, prior brandingPrior,
) (*ManagedLoginBrandingResourceOutput, error) {
	if _, err := prior.Outputs.identity(); err != nil {
		return nil, err
	}
	settings := prior.Inputs.Settings
	current := prior.Outputs
	if prior.Observed != nil {
		current = prior.Observed
		settings = current.Settings
	}
	changed := !sameSettings(settings, r.Settings)
	flagDrift := prior.Observed != nil && r.UseCognitoProvidedValues != nil &&
		current.UseCognitoProvidedValues != *r.UseCognitoProvidedValues
	if !changed && !flagDrift &&
		!runtime.Changed(prior.Inputs.UseCognitoProvidedValues, r.UseCognitoProvidedValues) {
		return current, nil
	}
	prepared, err := r.prepare()
	if err != nil {
		return nil, err
	}
	id := prior.Outputs.ManagedLoginBrandingID
	input := &idp.UpdateManagedLoginBrandingInput{
		UserPoolId:               prepared.UserPoolId,
		ManagedLoginBrandingId:   new(id),
		Assets:                   prepared.Assets,
		UseCognitoProvidedValues: prepared.UseCognitoProvidedValues,
	}
	if changed && prepared.Settings != nil {
		input.Settings = prepared.Settings
		input.UseCognitoProvidedValues = false
	}
	if _, err := client.UpdateManagedLoginBranding(ctx, input); err != nil {
		return nil, fmt.Errorf("update managed login branding %s: %w", id, err)
	}
	return r.afterWrite(ctx, client, id, nil)
}

func (out *ManagedLoginBrandingResourceOutput) delete(
	ctx context.Context, client brandingAPI,
) error {
	if _, err := out.identity(); err != nil {
		return err
	}
	_, err := client.DeleteManagedLoginBranding(ctx, &idp.DeleteManagedLoginBrandingInput{
		UserPoolId: new(out.UserPoolID), ManagedLoginBrandingId: new(out.ManagedLoginBrandingID),
	})
	if err != nil && !isUserPoolNotFound(err) {
		return fmt.Errorf("delete managed login branding %s: %w", out.ManagedLoginBrandingID, err)
	}
	return nil
}

func (r *ManagedLoginBrandingResource) prepare() (*idp.CreateManagedLoginBrandingInput, error) {
	assets := brandingAssets(r.Assets)
	input := &idp.CreateManagedLoginBrandingInput{
		UserPoolId: new(r.UserPoolID), ClientId: new(r.ClientID),
		Assets:                   make([]types.AssetType, 0, len(assets)),
		UseCognitoProvidedValues: aws.ToBool(r.UseCognitoProvidedValues),
	}
	if r.Settings != nil {
		var value any
		if err := json.Unmarshal([]byte(*r.Settings), &value); err != nil {
			return nil, fmt.Errorf("decode managed login settings: %w", err)
		}
		input.Settings = document.NewLazyDocument(value)
	}
	for _, a := range assets {
		data, err := base64.StdEncoding.DecodeString(aws.ToString(a.Bytes))
		if err != nil {
			return nil, fmt.Errorf("decode %s asset: %w", a.Category, err)
		}
		input.Assets = append(input.Assets, types.AssetType{
			Category:   types.AssetCategoryType(a.Category),
			ColorMode:  types.ColorSchemeModeType(a.ColorMode),
			Extension:  types.AssetExtensionType(a.Extension),
			ResourceId: a.ResourceID,
			Bytes:      data,
		})
	}
	return input, nil
}

func brandingSettings(doc document.Interface, prior *string) (*string, error) {
	if doc == nil {
		return nil, nil
	}
	data, err := doc.MarshalSmithyDocument()
	if err != nil {
		return nil, fmt.Errorf("marshal managed login settings: %w", err)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("decode managed login settings: %w", err)
	}
	data, err = document.NewLazyDocument(value).MarshalSmithyDocument()
	if err != nil {
		return nil, fmt.Errorf("normalize managed login settings: %w", err)
	}
	normalized := strings.TrimSpace(string(data))
	if sameSettings(prior, &normalized) {
		return prior, nil
	}
	return &normalized, nil
}

func sameSettings(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	if *a == *b {
		return true
	}
	var left, right any
	return json.Unmarshal([]byte(*a), &left) == nil && json.Unmarshal([]byte(*b), &right) == nil &&
		reflect.DeepEqual(left, right)
}

func brandingAssets(assets *[]BrandingAsset) []BrandingAsset {
	if assets == nil || len(*assets) == 0 {
		return []BrandingAsset{}
	}
	result := slices.Clone(*assets)
	compare := func(a, b BrandingAsset) int {
		return cmp.Or(
			cmp.Compare(a.Category, b.Category), cmp.Compare(a.ColorMode, b.ColorMode),
			cmp.Compare(a.Extension, b.Extension),
			compareAssetString(a.Bytes, b.Bytes), compareAssetString(a.ResourceID, b.ResourceID),
		)
	}
	slices.SortFunc(result, compare)
	return slices.CompactFunc(result, func(a, b BrandingAsset) bool { return compare(a, b) == 0 })
}

func (out *ManagedLoginBrandingResourceOutput) describe(
	ctx context.Context, client brandingAPI, merged bool,
) (*types.ManagedLoginBrandingType, error) {
	if _, err := out.identity(); err != nil {
		return nil, err
	}
	response, err := client.DescribeManagedLoginBranding(ctx, &idp.DescribeManagedLoginBrandingInput{
		UserPoolId:             new(out.UserPoolID),
		ManagedLoginBrandingId: new(out.ManagedLoginBrandingID),
		ReturnMergedResources:  merged,
	})
	if err == nil && (response == nil || response.ManagedLoginBranding == nil) {
		if !merged {
			return nil, runtime.ErrNotFound
		}
		return nil, errors.New("describe merged managed login branding returned no style")
	}
	if err != nil {
		if !merged && isUserPoolNotFound(err) {
			return nil, runtime.ErrNotFound
		}
		return nil, fmt.Errorf("describe managed login branding %s (merged=%t): %w",
			out.ManagedLoginBrandingID, merged, err)
	}
	return response.ManagedLoginBranding, nil
}

func (out *ManagedLoginBrandingResourceOutput) findClient(
	ctx context.Context, client brandingAPI, poolID string,
) error {
	var token *string
	for {
		page, err := client.ListUserPoolClients(ctx, &idp.ListUserPoolClientsInput{
			UserPoolId: new(poolID), NextToken: token,
		})
		if err != nil {
			return fmt.Errorf("list user pool clients: %w", err)
		}
		if page == nil {
			return errors.New("list user pool clients returned no result")
		}
		for _, entry := range page.UserPoolClients {
			clientID := aws.ToString(entry.ClientId)
			result, err := client.DescribeManagedLoginBrandingByClient(ctx,
				&idp.DescribeManagedLoginBrandingByClientInput{
					UserPoolId: new(poolID), ClientId: new(clientID),
				})
			if isUserPoolNotFound(err) {
				continue
			}
			if err != nil {
				return fmt.Errorf("describe managed login branding by client: %w", err)
			}
			if result == nil || result.ManagedLoginBranding == nil {
				continue
			}
			id := result.ManagedLoginBranding.ManagedLoginBrandingId
			if aws.ToString(id) == out.ManagedLoginBrandingID {
				out.ClientID = clientID
			}
		}
		token = page.NextToken
		if aws.ToString(token) == "" {
			return nil
		}
	}
}

func (out *ManagedLoginBrandingResourceOutput) identity() (string, error) {
	if out == nil || out.UserPoolID == "" || out.ManagedLoginBrandingID == "" {
		return "", errors.New("managed login branding has no pool or branding ID")
	}
	return fmt.Sprintf("%q/%q", out.UserPoolID, out.ManagedLoginBrandingID), nil
}

func (r *ManagedLoginBrandingResource) afterWrite(ctx context.Context, client brandingAPI,
	id string, created *types.ManagedLoginBrandingType,
) (*ManagedLoginBrandingResourceOutput, error) {
	out := &ManagedLoginBrandingResourceOutput{
		UserPoolID: r.UserPoolID, ClientID: r.ClientID, ManagedLoginBrandingID: id,
		Assets: brandingAssets(r.Assets), Settings: r.Settings,
	}
	merged, err := out.describe(ctx, client, true)
	if err != nil {
		return nil, err
	}
	out.SettingsAll, err = brandingSettings(merged.Settings, nil)
	if err != nil {
		return nil, err
	}
	out.UseCognitoProvidedValues = merged.UseCognitoProvidedValues
	if created != nil {
		out.UseCognitoProvidedValues = created.UseCognitoProvidedValues
	}
	return out, nil
}

func compareAssetString(a, b *string) int {
	if a == nil && b != nil {
		return -1
	}
	if a != nil && b == nil {
		return 1
	}
	return cmp.Compare(aws.ToString(a), aws.ToString(b))
}
