package lambda

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	lambda "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/stretchr/testify/require"
)

type layerLookupFake struct {
	list            *lambda.ListLayerVersionsOutput
	get             *lambda.GetLayerVersionOutput
	listErr, getErr error
	lists           []*lambda.ListLayerVersionsInput
	gets            []*lambda.GetLayerVersionInput
	calls           []string
}

func (f *layerLookupFake) ListLayerVersions(ctx context.Context, in *lambda.ListLayerVersionsInput,
	_ ...func(*lambda.Options)) (*lambda.ListLayerVersionsOutput, error) {
	f.lists = append(f.lists, in)
	f.calls = append(f.calls, "List")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.list, f.listErr
}

func (f *layerLookupFake) GetLayerVersion(ctx context.Context, in *lambda.GetLayerVersionInput,
	_ ...func(*lambda.Options)) (*lambda.GetLayerVersionOutput, error) {
	f.gets = append(f.gets, in)
	f.calls = append(f.calls, "Get")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.get, f.getErr
}

func TestLayerLookupSelection(t *testing.T) {
	base := "arn:aws:lambda:us-east-1:123456789012:layer:example"
	cases := []struct {
		name  string
		input LayerVersionDataSource
		list  *lambda.ListLayerVersionsInput
		get   lambda.GetLayerVersionInput
	}{
		{"positive", LayerVersionDataSource{LayerName: aws.String("name"),
			VersionNumber: aws.Int64(4)}, nil,
			lambda.GetLayerVersionInput{LayerName: aws.String("name"), VersionNumber: aws.Int64(4)}},
		{"negative", LayerVersionDataSource{LayerName: aws.String("name"),
			VersionNumber: aws.Int64(-1)}, nil,
			lambda.GetLayerVersionInput{LayerName: aws.String("name"), VersionNumber: aws.Int64(-1)}},
		{"omitted", LayerVersionDataSource{LayerName: aws.String("name")},
			&lambda.ListLayerVersionsInput{LayerName: aws.String("name")},
			lambda.GetLayerVersionInput{LayerName: aws.String("name"), VersionNumber: aws.Int64(2)}},
		{"zero", LayerVersionDataSource{LayerName: aws.String("name"), VersionNumber: aws.Int64(0)},
			&lambda.ListLayerVersionsInput{LayerName: aws.String("name")},
			lambda.GetLayerVersionInput{LayerName: aws.String("name"), VersionNumber: aws.Int64(2)}},
		{"filters", LayerVersionDataSource{LayerName: aws.String("name"),
			CompatibleArchitecture: aws.String("arm64"), CompatibleRuntime: aws.String("java25")},
			&lambda.ListLayerVersionsInput{LayerName: aws.String("name"),
				CompatibleArchitecture: "arm64", CompatibleRuntime: "java25"},
			lambda.GetLayerVersionInput{LayerName: aws.String("name"), VersionNumber: aws.Int64(2)}},
	}
	for _, suffix := range []string{"01", "+2", "-1", "0", "2:ignored"} {
		version := map[string]int64{"01": 1, "+2": 2, "-1": -1, "0": 0, "2:ignored": 2}[suffix]
		cases = append(cases, struct {
			name  string
			input LayerVersionDataSource
			list  *lambda.ListLayerVersionsInput
			get   lambda.GetLayerVersionInput
		}{suffix, LayerVersionDataSource{LayerVersionArn: aws.String(base + ":" + suffix)}, nil,
			lambda.GetLayerVersionInput{LayerName: aws.String(base), VersionNumber: aws.Int64(version)}})
	}
	for _, selector := range []string{base, base + ":no", base + ":9223372036854775808",
		"arn:aws:::aws:resource", "arn:aws:s3:::bucket"} {
		cases = append(cases, struct {
			name  string
			input LayerVersionDataSource
			list  *lambda.ListLayerVersionsInput
			get   lambda.GetLayerVersionInput
		}{selector, LayerVersionDataSource{LayerVersionArn: aws.String(selector)},
			&lambda.ListLayerVersionsInput{LayerName: aws.String(selector)},
			lambda.GetLayerVersionInput{LayerName: aws.String(selector), VersionNumber: aws.Int64(2)}})
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			fake := &layerLookupFake{
				list: &lambda.ListLayerVersionsOutput{LayerVersions: []types.LayerVersionsListItem{
					{Version: 2}, {Version: 99}}, NextMarker: aws.String("ignored")},
				get: &lambda.GetLayerVersionOutput{Content: &types.LayerVersionContentOutput{}},
			}
			_, err := tt.input.read(t.Context(), fake)
			require.NoError(t, err)
			require.Equal(t, []*lambda.GetLayerVersionInput{&tt.get}, fake.gets)
			if tt.list == nil {
				require.Nil(t, fake.lists)
				require.Equal(t, []string{"Get"}, fake.calls)
			} else {
				require.Equal(t, []*lambda.ListLayerVersionsInput{tt.list}, fake.lists)
				require.Equal(t, []string{"List", "Get"}, fake.calls)
			}
		})
	}
}

func TestLayerLookupARNPreparation(t *testing.T) {
	for _, selector := range []string{"bad", "arn:other:s3:::bucket", "arn:aws:s3:bad::bucket",
		"arn:aws:s3::123:bucket", "arn:aws:s3:::"} {
		r := LayerVersionDataSource{LayerVersionArn: aws.String(selector)}
		fake := &layerLookupFake{}
		_, err := r.read(t.Context(), fake)
		require.ErrorContains(t, err, "layer-version-arn")
		require.Nil(t, fake.calls)
	}
	for _, selector := range []string{"arn:aws::::resource", "arn:aws-us-gov::us-gov-west-1::x",
		"arn:aws:s3::cw1234567890:x", "arn:aws:s3::partner-managed:x"} {
		r := LayerVersionDataSource{LayerVersionArn: aws.String(selector)}
		get, list, err := r.prepareLayerLookup()
		require.NoError(t, err)
		require.Nil(t, get.VersionNumber)
		require.Equal(t, &lambda.ListLayerVersionsInput{LayerName: aws.String(selector)}, list)
	}
}

func TestLayerLookupProjection(t *testing.T) {
	r := LayerVersionDataSource{LayerName: aws.String("name"), VersionNumber: aws.Int64(1)}
	f := &layerLookupFake{get: &lambda.GetLayerVersionOutput{
		LayerArn:        aws.String("arn:aws:lambda:us-east-1:123456789012:layer:actual"),
		LayerVersionArn: aws.String("response-arn"), Version: math.MaxInt64,
		CompatibleArchitectures: []types.Architecture{"x86_64", "arm64", "arm64"},
		CompatibleRuntimes:      []types.Runtime{"future", "java25", "future"},
		CreatedDate:             aws.String("unchanged"), Description: aws.String("description"),
		LicenseInfo: aws.String("license"),
		Content: &types.LayerVersionContentOutput{CodeSha256: aws.String("hash"),
			CodeSize: 1 << 40, SigningJobArn: aws.String("job"),
			SigningProfileVersionArn: aws.String("profile"), Location: aws.String("excluded")},
	}}
	out, err := r.read(t.Context(), f)
	require.NoError(t, err)
	require.Equal(t, &LayerVersionDataSourceOutput{
		LayerArn: *f.get.LayerArn, LayerVersionArn: "response-arn", LayerName: "actual",
		Version: math.MaxInt64, CompatibleArchitectures: []string{"arm64", "x86_64"},
		CompatibleRuntimes: []string{"future", "java25"}, CreatedDate: "unchanged",
		Description: "description", LicenseInfo: "license",
		Content: layerLookupContent{CodeSha256: "hash",
			CodeSize: 1 << 40, SigningJobArn: "job", SigningProfileVersionArn: "profile"},
	}, out)
	f.get = &lambda.GetLayerVersionOutput{Content: &types.LayerVersionContentOutput{}}
	for _, responseARN := range []*string{nil, aws.String("malformed")} {
		f.get.LayerArn = responseARN
		out, err = r.read(t.Context(), f)
		require.NoError(t, err)
		require.Equal(t, &LayerVersionDataSourceOutput{LayerArn: aws.ToString(responseARN)}, out)
	}
}

func TestLayerLookupFailures(t *testing.T) {
	missing := &types.ResourceNotFoundException{Message: aws.String("gone")}
	for _, tc := range []struct {
		name   string
		fake   layerLookupFake
		direct bool
		text   string
	}{
		{"nil-list", layerLookupFake{}, false, "empty response"},
		{"empty-list", layerLookupFake{list: &lambda.ListLayerVersionsOutput{}}, false, "empty result"},
		{"list-error", layerLookupFake{listErr: missing}, false, "list layer versions"},
		{"get-error", layerLookupFake{getErr: missing}, true, "get layer version"},
		{"nil-get", layerLookupFake{}, true, "empty result"},
		{"no-content", layerLookupFake{get: &lambda.GetLayerVersionOutput{}}, true, "content"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := LayerVersionDataSource{LayerName: aws.String("name")}
			if tc.direct {
				r.VersionNumber = aws.Int64(1)
			}
			_, err := r.read(t.Context(), &tc.fake)
			require.ErrorContains(t, err, tc.text)
			if tc.fake.listErr != nil || tc.fake.getErr != nil {
				var cause *types.ResourceNotFoundException
				require.ErrorAs(t, err, &cause)
				require.Same(t, missing, cause)
			}
			if !tc.direct {
				require.Nil(t, tc.fake.gets)
			}
		})
	}
	r := LayerVersionDataSource{LayerVersionArn: aws.String("arn:aws:s3:::bucket")}
	f := &layerLookupFake{listErr: errors.New("failure")}
	_, err := r.read(t.Context(), f)
	require.ErrorContains(t, err, aws.ToString(r.LayerVersionArn))
	require.ErrorContains(t, err, "if this is a cross-account layer, the ARN must include")
	require.ErrorIs(t, err, f.listErr)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.read(ctx, f)
	require.ErrorIs(t, err, context.Canceled)
	r = LayerVersionDataSource{LayerName: aws.String("name"), VersionNumber: aws.Int64(1)}
	_, err = r.read(ctx, f)
	require.ErrorIs(t, err, context.Canceled)
}
