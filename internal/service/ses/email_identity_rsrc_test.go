package ses

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sesapi "github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/aws/smithy-go"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

type identityCall struct {
	operation string
	input     any
}

type identityStub struct {
	calls     []identityCall
	result    *sesapi.GetIdentityVerificationAttributesOutput
	verifyErr error
	readErr   error
	deleteErr error
	cancel    context.CancelFunc
	cleanup   func(context.Context)
}

func (s *identityStub) VerifyEmailIdentity(_ context.Context,
	in *sesapi.VerifyEmailIdentityInput, _ ...func(*sesapi.Options),
) (*sesapi.VerifyEmailIdentityOutput, error) {
	s.calls = append(s.calls, identityCall{"verify", in})
	if s.cancel != nil {
		s.cancel()
	}
	return &sesapi.VerifyEmailIdentityOutput{}, s.verifyErr
}

func (s *identityStub) GetIdentityVerificationAttributes(_ context.Context,
	in *sesapi.GetIdentityVerificationAttributesInput, _ ...func(*sesapi.Options),
) (*sesapi.GetIdentityVerificationAttributesOutput, error) {
	s.calls = append(s.calls, identityCall{"read", in})
	return s.result, s.readErr
}

func (s *identityStub) DeleteIdentity(ctx context.Context,
	in *sesapi.DeleteIdentityInput, _ ...func(*sesapi.Options),
) (*sesapi.DeleteIdentityOutput, error) {
	s.calls = append(s.calls, identityCall{"delete", in})
	if s.cleanup != nil {
		s.cleanup(ctx)
	}
	return &sesapi.DeleteIdentityOutput{}, s.deleteErr
}

func TestPrepareVerify(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"a@example.test", "a@example.test"}, {"a@example.test.", "a@example.test"},
		{"a@example.test..", "a@example.test."}, {"MiXeD@Example.Test", "MiXeD@Example.Test"},
		{" x . ", " x . "}, {"unusual", "unusual"}, {"", ""}, {".", ""},
	} {
		t.Run(tc.input, func(t *testing.T) {
			r := EmailIdentityResource{Email: tc.input}
			require.Equal(t, &sesapi.VerifyEmailIdentityInput{EmailAddress: aws.String(tc.want)},
				r.prepareVerify())
		})
	}
}

func TestIdentityCreateAndReadMembership(t *testing.T) {
	identity := &EmailIdentityResourceOutput{Email: "a@example.test", Arn: "saved-arn"}
	for _, status := range []types.VerificationStatus{"", "Pending", "Failed", "Success"} {
		t.Run(string(status), func(t *testing.T) {
			client := &identityStub{result: &sesapi.GetIdentityVerificationAttributesOutput{
				VerificationAttributes: map[string]types.IdentityVerificationAttributes{
					identity.Email: {VerificationStatus: status},
				},
			}}
			r := EmailIdentityResource{Email: identity.Email + "."}
			out, err := r.create(t.Context(), client, identity)
			require.NoError(t, err)
			require.Equal(t, identity, out)
			require.Equal(t, []identityCall{
				{"verify", &sesapi.VerifyEmailIdentityInput{EmailAddress: aws.String(identity.Email)}},
				{"read", &sesapi.GetIdentityVerificationAttributesInput{
					Identities: []string{identity.Email},
				}},
			}, client.calls)
			out, err = readIdentity(t.Context(), client, identity)
			require.NoError(t, err)
			require.Equal(t, identity, out)
		})
	}
}

func TestIdentityAbsentAndCleanup(t *testing.T) {
	identity := &EmailIdentityResourceOutput{Email: "saved", Arn: "arn"}
	for _, result := range []*sesapi.GetIdentityVerificationAttributesOutput{
		nil, {}, {VerificationAttributes: map[string]types.IdentityVerificationAttributes{}},
		{VerificationAttributes: map[string]types.IdentityVerificationAttributes{"other": {}}},
	} {
		client := &identityStub{result: result}
		_, err := readIdentity(t.Context(), client, identity)
		require.ErrorIs(t, err, runtime.ErrNotFound)
		client.calls = nil
		r := EmailIdentityResource{Email: "saved"}
		_, err = r.create(t.Context(), client, identity)
		require.ErrorIs(t, err, runtime.ErrNotFound)
		require.Equal(t, []identityCall{
			{"verify", &sesapi.VerifyEmailIdentityInput{EmailAddress: aws.String("saved")}},
			{"read", &sesapi.GetIdentityVerificationAttributesInput{Identities: []string{"saved"}}},
			{"delete", &sesapi.DeleteIdentityInput{Identity: aws.String("saved")}},
		}, client.calls)
	}
}

func TestIdentityErrorsAndDetachedCleanup(t *testing.T) {
	first, cleanup := errors.New("read failed"), errors.New("cleanup failed")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &identityStub{readErr: first, deleteErr: cleanup, cancel: cancel,
		cleanup: func(ctx context.Context) {
			require.NoError(t, ctx.Err())
			deadline, ok := ctx.Deadline()
			require.True(t, ok)
			require.WithinDuration(t, time.Now().Add(2*time.Minute), deadline, time.Second)
		},
	}
	r := EmailIdentityResource{Email: "saved."}
	identity := &EmailIdentityResourceOutput{Email: "saved", Arn: "arn"}
	_, err := r.create(ctx, client, identity)
	require.ErrorIs(t, err, first)
	require.ErrorIs(t, err, cleanup)
	client = &identityStub{verifyErr: first}
	_, err = r.create(t.Context(), client, identity)
	require.ErrorIs(t, err, first)
	require.Equal(t, []identityCall{
		{"verify", &sesapi.VerifyEmailIdentityInput{EmailAddress: aws.String("saved")}},
	}, client.calls)
	for _, failure := range []error{
		first, context.Canceled, &smithy.GenericAPIError{Code: "AccessDenied"},
		&smithy.GenericAPIError{Code: "Throttling"},
	} {
		client = &identityStub{deleteErr: failure}
		err = deleteIdentity(t.Context(), client, "saved")
		require.ErrorIs(t, err, failure)
		require.Equal(t, []identityCall{
			{"delete", &sesapi.DeleteIdentityInput{Identity: aws.String("saved")}},
		}, client.calls)
	}
}

func TestSavedIdentityLocation(t *testing.T) {
	for _, saved := range []*EmailIdentityResourceOutput{
		nil, {}, {Email: "saved", Arn: "bad"},
		{Email: "saved", Arn: "arn:aws:ses:us-east-1:123456789012:identity/other"},
		{Email: "saved", Arn: "arn:aws:sns:us-east-1:123456789012:identity/saved"},
		{Email: "saved", Arn: "arn:aws:ses::123456789012:identity/saved"},
	} {
		_, err := savedIdentityLocation(saved)
		require.Error(t, err)
	}
	location, err := savedIdentityLocation(&EmailIdentityResourceOutput{
		Email: "", Arn: "arn:aws:ses:us-east-1:123456789012:identity/",
	})
	require.NoError(t, err)
	require.Equal(t, "us-east-1", location.Region)
}

func TestIdentityAccountFromCredentials(t *testing.T) {
	loaded := aws.Config{Credentials: aws.CredentialsProviderFunc(func(context.Context,
	) (aws.Credentials, error) {
		return aws.Credentials{AccountID: "123456789012"}, nil
	})}
	account, err := identityAccount(t.Context(), nil, loaded)
	require.NoError(t, err)
	require.Equal(t, "123456789012", account)
}

func TestIdentityUpdateObservation(t *testing.T) {
	r := &EmailIdentityResource{Email: "desired"}
	saved := &EmailIdentityResourceOutput{Email: "saved", Arn: "saved-arn"}
	observed := &EmailIdentityResourceOutput{Email: "observed", Arn: "observed-arn"}
	for _, current := range []*EmailIdentityResourceOutput{nil, observed} {
		out, err := r.Update(t.Context(), nil, emailIdentityPrior{Outputs: saved, Observed: current})
		require.NoError(t, err)
		if current == nil {
			require.Equal(t, saved, out)
		} else {
			require.Equal(t, observed, out)
		}
	}
}
