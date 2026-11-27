package ses

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/stretchr/testify/require"
)

type sendEmailStub struct {
	call func(context.Context, *ses.SendEmailInput) (*ses.SendEmailOutput, error)
}

func TestSendEmailRequestPresenceAndBytes(t *testing.T) {
	for _, addresses := range []*[]string{nil, {}, {"z", "", "z", "a"}} {
		for _, body := range []string{"text", "html", "both"} {
			for _, path := range []*string{nil, aws.String(""), aws.String("  bounce  ")} {
				r := &SendEmailAction{Source: "", Subject: "  雪\r\n&+=  ",
					ToAddresses: addresses, CcAddresses: addresses, BccAddresses: addresses,
					ReplyToAddresses: addresses, ReturnPath: path}
				want := &ses.SendEmailInput{Source: aws.String(""), ReturnPath: path,
					Destination: &types.Destination{},
					Message: &types.Message{Subject: &types.Content{Data: aws.String(r.Subject)},
						Body: &types.Body{}}}
				if body != "html" {
					r.TextBody = aws.String("")
					want.Message.Body.Text = &types.Content{Data: aws.String("")}
				}
				if body != "text" {
					r.HtmlBody = aws.String(" <p>雪 &\r\n</p> ")
					want.Message.Body.Html = &types.Content{Data: aws.String(*r.HtmlBody)}
				}
				if addresses != nil {
					want.Destination.ToAddresses = *addresses
					want.Destination.CcAddresses = *addresses
					want.Destination.BccAddresses = *addresses
					want.ReplyToAddresses = *addresses
				}
				require.Equal(t, want, r.prepareRequest())
			}
		}
	}
}

func TestSendEmailNilIdentifierAndRemoteErrors(t *testing.T) {
	r := &SendEmailAction{Source: "malformed sender", Subject: "", TextBody: aws.String("")}
	out, err := r.run(t.Context(), sendEmailStub{func(context.Context, *ses.SendEmailInput) (
		*ses.SendEmailOutput, error,
	) {
		return &ses.SendEmailOutput{}, nil
	}})
	require.NoError(t, err)
	require.Equal(t, &SendEmailActionOutput{MessageId: ""}, out)
	rejected := &types.MessageRejected{Message: aws.String("remote policy")}
	for _, cause := range []error{rejected, context.Canceled} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		calls := 0
		out, err := r.run(ctx, sendEmailStub{func(got context.Context, in *ses.SendEmailInput) (
			*ses.SendEmailOutput, error,
		) {
			calls++
			require.Same(t, ctx, got)
			require.ErrorIs(t, got.Err(), context.Canceled)
			require.Equal(t, r.prepareRequest(), in)
			return nil, cause
		}})
		require.Nil(t, out)
		require.ErrorIs(t, err, cause)
		require.ErrorContains(t, err, "send SES email")
		require.ErrorContains(t, err, r.Source)
		require.Equal(t, 1, calls)
		if cause == rejected {
			var typed *types.MessageRejected
			require.True(t, errors.As(err, &typed))
			require.Same(t, rejected, typed)
		}
	}
}

func (s sendEmailStub) SendEmail(ctx context.Context, in *ses.SendEmailInput,
	_ ...func(*ses.Options),
) (*ses.SendEmailOutput, error) {
	return s.call(ctx, in)
}

func TestSendEmailRequestAndResult(t *testing.T) {
	r := &SendEmailAction{Source: "sender", Subject: "subject", TextBody: aws.String("")}
	want := &ses.SendEmailInput{Source: aws.String("sender"), Destination: &types.Destination{},
		Message: &types.Message{Subject: &types.Content{Data: aws.String("subject")},
			Body: &types.Body{Text: &types.Content{Data: aws.String("")}}}}
	require.Equal(t, want, r.prepareRequest())
	calls := 0
	out, err := r.run(t.Context(), sendEmailStub{func(ctx context.Context, in *ses.SendEmailInput) (
		*ses.SendEmailOutput, error,
	) {
		calls++
		require.Equal(t, t.Context(), ctx)
		require.Equal(t, want, in)
		return &ses.SendEmailOutput{MessageId: aws.String("accepted-id")}, nil
	}})
	require.NoError(t, err)
	require.Equal(t, &SendEmailActionOutput{MessageId: "accepted-id"}, out)
	require.Equal(t, 1, calls)
}
