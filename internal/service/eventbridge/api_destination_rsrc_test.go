package eventbridge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApiDestinationPreparation(t *testing.T) {
	for _, rate := range []int{1, 300, 2147483648} {
		r := ApiDestinationResource{Name: "desired", ConnectionArn: "arn:aws:s3:::bucket",
			HttpMethod: "POST", InvocationEndpoint: "literal endpoint",
			Description: aws.String("description"), InvocationRateLimitPerSecond: rate}
		got, err := r.prepareApiDestination("saved")
		require.NoError(t, err)
		assert.Equal(t, &eventbridge.CreateApiDestinationInput{
			Name: aws.String("saved"), ConnectionArn: aws.String("arn:aws:s3:::bucket"),
			HttpMethod:         types.ApiDestinationHttpMethodPost,
			InvocationEndpoint: aws.String("literal endpoint"), Description: r.Description,
			InvocationRateLimitPerSecond: aws.Int32(int32(rate))}, got)
	}
}

func TestApiDestinationPreparationARN(t *testing.T) {
	for _, value := range []string{"", "arn:aws:s3:::bucket", "arn:aws:::partner-managed:x:y",
		"arn:aws-us-gov:any:us-gov-west-1:cw1234567890:x"} {
		r := ApiDestinationResource{ConnectionArn: value}
		got, err := r.prepareApiDestination("name")
		require.NoError(t, err)
		assert.Equal(t, &eventbridge.CreateApiDestinationInput{Name: aws.String("name"),
			ConnectionArn: aws.String(value), InvocationRateLimitPerSecond: aws.Int32(0)}, got)
	}
	for _, value := range []string{"missing", "arn:aws123:events:::x",
		"arn:aws:events:useast1::x", "arn:aws:events::123:x", "arn:aws:events:::"} {
		r := ApiDestinationResource{ConnectionArn: value}
		_, err := r.prepareApiDestination("name")
		require.ErrorContains(t, err, "connection-arn must be a valid ARN")
	}
	r := ApiDestinationResource{Description: aws.String("")}
	got, err := r.prepareApiDestination("name")
	require.NoError(t, err)
	assert.Nil(t, got.Description)
	assert.Nil(t, got.InvocationEndpoint)
}

type apiDestinationFake struct {
	calls                                    []any
	described                                *eventbridge.DescribeApiDestinationOutput
	createErr, readErr, updateErr, deleteErr error
	onRead, onDelete                         func(context.Context)
}

func (f *apiDestinationFake) CreateApiDestination(_ context.Context,
	in *eventbridge.CreateApiDestinationInput, _ ...func(*eventbridge.Options),
) (*eventbridge.CreateApiDestinationOutput, error) {
	f.calls = append(f.calls, in)
	return &eventbridge.CreateApiDestinationOutput{ApiDestinationArn: aws.String("ignored")},
		f.createErr
}

func (f *apiDestinationFake) DescribeApiDestination(ctx context.Context,
	in *eventbridge.DescribeApiDestinationInput, _ ...func(*eventbridge.Options),
) (*eventbridge.DescribeApiDestinationOutput, error) {
	f.calls = append(f.calls, in)
	if f.onRead != nil {
		f.onRead(ctx)
	}
	return f.described, f.readErr
}

func (f *apiDestinationFake) UpdateApiDestination(_ context.Context,
	in *eventbridge.UpdateApiDestinationInput, _ ...func(*eventbridge.Options),
) (*eventbridge.UpdateApiDestinationOutput, error) {
	f.calls = append(f.calls, in)
	return &eventbridge.UpdateApiDestinationOutput{}, f.updateErr
}

func (f *apiDestinationFake) DeleteApiDestination(ctx context.Context,
	in *eventbridge.DeleteApiDestinationInput, _ ...func(*eventbridge.Options),
) (*eventbridge.DeleteApiDestinationOutput, error) {
	f.calls = append(f.calls, in)
	if f.onDelete != nil {
		f.onDelete(ctx)
	}
	return &eventbridge.DeleteApiDestinationOutput{}, f.deleteErr
}

func apiDestinationDesired() ApiDestinationResource {
	return ApiDestinationResource{Name: "test", ConnectionArn: "arn:aws:s3:::bucket",
		HttpMethod: "POST", InvocationEndpoint: "endpoint", Description: aws.String("description"),
		InvocationRateLimitPerSecond: 300}
}

func apiDestinationDescribed() *eventbridge.DescribeApiDestinationOutput {
	return &eventbridge.DescribeApiDestinationOutput{
		Name: aws.String("test"), ApiDestinationArn: aws.String("remote-arn"),
		ConnectionArn: aws.String("arn:aws:s3:::bucket"), HttpMethod: types.ApiDestinationHttpMethodPost,
		InvocationEndpoint: aws.String("endpoint"), Description: aws.String("description"),
		InvocationRateLimitPerSecond: aws.Int32(300)}
}

func apiDestinationOutput() *ApiDestinationResourceOutput {
	return &ApiDestinationResourceOutput{Name: "test", ApiDestinationArn: "remote-arn",
		ConnectionArn: "arn:aws:s3:::bucket", HttpMethod: "POST", InvocationEndpoint: "endpoint",
		Description: "description", InvocationRateLimitPerSecond: 300}
}

func TestApiDestinationLifecycle(t *testing.T) {
	r := apiDestinationDesired()
	f := &apiDestinationFake{described: apiDestinationDescribed()}
	out, err := r.createApiDestination(t.Context(), f)
	require.NoError(t, err)
	assert.Equal(t, apiDestinationOutput(), out)
	in, err := r.prepareApiDestination("test")
	require.NoError(t, err)
	assert.Equal(t, []any{in, &eventbridge.DescribeApiDestinationInput{Name: aws.String("test")}},
		f.calls)
	f.calls = nil
	prior := runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{
		Inputs: r, Outputs: out}
	got, err := r.updateApiDestination(t.Context(), f, prior)
	require.NoError(t, err)
	assert.Equal(t, out, got)
	assert.Empty(t, f.calls)
	require.NoError(t, deleteApiDestination(t.Context(), f, "test"))
	assert.Equal(t, []any{&eventbridge.DeleteApiDestinationInput{Name: aws.String("test")}}, f.calls)
	f = &apiDestinationFake{described: &eventbridge.DescribeApiDestinationOutput{}}
	got, err = readApiDestination(t.Context(), f, "test")
	require.NoError(t, err)
	assert.Equal(t, &ApiDestinationResourceOutput{}, got)
}

func TestApiDestinationUpdate(t *testing.T) {
	for _, mutate := range []func(*ApiDestinationResource){
		func(r *ApiDestinationResource) { r.ConnectionArn = "arn:aws:s3:::other" },
		func(r *ApiDestinationResource) { r.HttpMethod = "PATCH" },
		func(r *ApiDestinationResource) { r.InvocationEndpoint = "other" },
		func(r *ApiDestinationResource) { r.Description = aws.String("updated") },
		func(r *ApiDestinationResource) { r.Description = nil },
		func(r *ApiDestinationResource) { r.InvocationRateLimitPerSecond = 1 },
	} {
		r, old := apiDestinationDesired(), apiDestinationDesired()
		mutate(&r)
		r.Name = "desired"
		f := &apiDestinationFake{described: apiDestinationDescribed()}
		out, err := r.updateApiDestination(t.Context(), f,
			runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{
				Inputs: old, Outputs: apiDestinationOutput()})
		require.NoError(t, err)
		assert.Equal(t, apiDestinationOutput(), out)
		assert.Equal(t, []any{&eventbridge.UpdateApiDestinationInput{
			Name: aws.String("test"), ConnectionArn: aws.String(r.ConnectionArn),
			HttpMethod:                   types.ApiDestinationHttpMethod(r.HttpMethod),
			InvocationEndpoint:           aws.String(r.InvocationEndpoint),
			Description:                  r.Description,
			InvocationRateLimitPerSecond: aws.Int32(int32(r.InvocationRateLimitPerSecond))},
			&eventbridge.DescribeApiDestinationInput{Name: aws.String("test")}}, f.calls)
	}
	for _, mutate := range []func(*ApiDestinationResourceOutput){
		func(o *ApiDestinationResourceOutput) { o.ConnectionArn = "drift" },
		func(o *ApiDestinationResourceOutput) { o.HttpMethod = "GET" },
		func(o *ApiDestinationResourceOutput) { o.InvocationEndpoint = "drift" },
		func(o *ApiDestinationResourceOutput) { o.Description = "drift" },
		func(o *ApiDestinationResourceOutput) { o.InvocationRateLimitPerSecond = 1 },
	} {
		for _, observed := range []bool{true, false} {
			r := apiDestinationDesired()
			drift := apiDestinationOutput()
			mutate(drift)
			prior := runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{
				Inputs: r, Outputs: drift}
			if observed {
				prior.Outputs, prior.Observed = apiDestinationOutput(), drift
			}
			f := &apiDestinationFake{described: apiDestinationDescribed()}
			_, err := r.updateApiDestination(t.Context(), f, prior)
			require.NoError(t, err)
			assert.Equal(t, []any{&eventbridge.UpdateApiDestinationInput{
				Name: aws.String("test"), ConnectionArn: aws.String(r.ConnectionArn),
				HttpMethod: types.ApiDestinationHttpMethodPost, InvocationEndpoint: aws.String("endpoint"),
				Description: aws.String("description"), InvocationRateLimitPerSecond: aws.Int32(300)},
				&eventbridge.DescribeApiDestinationInput{Name: aws.String("test")}}, f.calls)
		}
	}
	r := apiDestinationDesired()
	r.Description, r.InvocationEndpoint = nil, ""
	old := apiDestinationOutput()
	old.Description, old.InvocationEndpoint = "unmanaged drift", ""
	f := &apiDestinationFake{}
	got, err := r.updateApiDestination(t.Context(), f,
		runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{
			Inputs: r, Outputs: old})
	require.NoError(t, err)
	assert.Equal(t, old, got)
	assert.Empty(t, f.calls)
}

func TestApiDestinationErrorsAndCleanup(t *testing.T) {
	failure, cleanup := errors.New("failure"), errors.New("cleanup")
	for _, readErr := range []error{nil, &types.ResourceNotFoundException{}, failure,
		context.Canceled} {
		for _, cleanupErr := range []error{nil, cleanup, &types.ResourceNotFoundException{}} {
			ctx, cancel := context.WithCancel(t.Context())
			f := &apiDestinationFake{readErr: readErr, deleteErr: cleanupErr,
				onRead: func(context.Context) { cancel() },
				onDelete: func(ctx context.Context) {
					assert.NoError(t, ctx.Err())
					deadline, ok := ctx.Deadline()
					assert.True(t, ok)
					assert.WithinDuration(t, time.Now().Add(2*time.Minute), deadline, time.Second)
				}}
			r := apiDestinationDesired()
			got, err := r.createApiDestination(ctx, f)
			cancel()
			assert.Nil(t, got)
			if readErr == nil || isNotFound(readErr) {
				require.ErrorIs(t, err, runtime.ErrNotFound)
			} else {
				require.ErrorIs(t, err, readErr)
				require.ErrorContains(t, err, "describe API destination test")
			}
			if cleanupErr == cleanup {
				require.ErrorIs(t, err, cleanup)
			}
			in, prepareErr := r.prepareApiDestination("test")
			require.NoError(t, prepareErr)
			assert.Equal(t, []any{in,
				&eventbridge.DescribeApiDestinationInput{Name: aws.String("test")},
				&eventbridge.DeleteApiDestinationInput{Name: aws.String("test")}}, f.calls)
		}
	}
	for _, failure := range []error{errors.New("failure"), context.Canceled} {
		r := apiDestinationDesired()
		in, err := r.prepareApiDestination("test")
		require.NoError(t, err)
		f := &apiDestinationFake{createErr: failure}
		_, err = r.createApiDestination(t.Context(), f)
		require.ErrorIs(t, err, failure)
		assert.Equal(t, []any{in}, f.calls)
		f = &apiDestinationFake{updateErr: failure}
		_, err = r.updateApiDestination(t.Context(), f,
			runtime.Prior[ApiDestinationResource, *ApiDestinationResourceOutput, *awsCfg]{})
		require.ErrorIs(t, err, failure)
		assert.Equal(t, []any{&eventbridge.UpdateApiDestinationInput{
			Name: in.Name, ConnectionArn: in.ConnectionArn, HttpMethod: in.HttpMethod,
			InvocationEndpoint: in.InvocationEndpoint, Description: in.Description,
			InvocationRateLimitPerSecond: in.InvocationRateLimitPerSecond}}, f.calls)
	}
	for _, err := range []error{nil, &types.ResourceNotFoundException{}, failure, context.Canceled} {
		f := &apiDestinationFake{readErr: err, deleteErr: err}
		_, got := readApiDestination(t.Context(), f, "saved")
		if err == nil || isNotFound(err) {
			require.ErrorIs(t, got, runtime.ErrNotFound)
		} else {
			require.ErrorIs(t, got, err)
		}
		got = deleteApiDestination(t.Context(), f, "saved")
		if err == nil || isNotFound(err) {
			require.NoError(t, got)
		} else {
			require.ErrorIs(t, got, err)
			require.ErrorContains(t, got, "delete API destination saved")
		}
		assert.Equal(t, []any{&eventbridge.DescribeApiDestinationInput{Name: aws.String("saved")},
			&eventbridge.DeleteApiDestinationInput{Name: aws.String("saved")}}, f.calls)
	}
}

func TestApiDestinationSDK(t *testing.T) {
	for _, tt := range []struct {
		name, code, message string
		attempts            int
		cancel              bool
		empty               bool
	}{
		{"empty endpoint", "", "", 0, false, true},
		{"transient", "InternalException", "retry", 2, false, false},
		{"quota", "LimitExceededException",
			"The requested resource exceeds the maximum number allowed", 1, false, false},
		{"other limit", "LimitExceededException", "Rate exceeded", 2, false, false},
		{"cancelled", "InternalException", "retry", 1, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Header.Get("X-Amz-Target"))
				w.Header().Set("Content-Type", "application/x-amz-json-1.1")
				if len(calls) == 1 {
					if tt.cancel {
						cancel()
					}
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"__type":%q,"message":%q}`, tt.code, tt.message)
					return
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()
			client := newClientFromConfig(aws.Config{
				Region: "us-east-1", BaseEndpoint: aws.String(server.URL),
				Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
					return aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}, nil
				}),
				Retryer: func() aws.Retryer { return eventbridgeStubRetryer{retryable: true} },
			})
			r := apiDestinationDesired()
			if tt.empty {
				r.InvocationEndpoint = ""
			}
			in, err := r.prepareApiDestination("test")
			require.NoError(t, err)
			_, err = client.CreateApiDestination(ctx, in)
			if tt.attempts == 2 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			if tt.empty {
				require.ErrorContains(t, err, "InvocationEndpoint")
			}
			if tt.cancel {
				require.ErrorIs(t, err, context.Canceled)
			}
			var want []string
			for range tt.attempts {
				want = append(want, "AWSEvents.CreateApiDestination")
			}
			assert.Equal(t, want, calls)
		})
	}
}
