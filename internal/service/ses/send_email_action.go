package ses

import (
	"context"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/constraint"

	"github.com/cloudboss/unobin-library-aws/internal/partition"
)

// SendEmailAction asks SES to send one message. Success means SES accepted the message;
// it does not confirm delivery. The shared AWS configuration controls credentials, endpoints,
// and SDK retries. There is no action retry loop or verification lookup.
//
// Unchanged inputs normally reuse the previous output. An unchanged explicit @trigger can
// also reuse it; @trigger: 'always' sends on each apply. Planning and destruction never send.
type SendEmailAction struct {
	// Source and Subject are required. Content and address strings pass through unchanged.
	Source  string `ub:"source"`
	Subject string `ub:"subject"`
	// TextBody and HtmlBody are optional, but at least one must be non-null. Empty bodies count.
	TextBody         *string   `ub:"text-body"`
	HtmlBody         *string   `ub:"html-body"`
	ToAddresses      *[]string `ub:"to-addresses"`
	CcAddresses      *[]string `ub:"cc-addresses"`
	BccAddresses     *[]string `ub:"bcc-addresses"`
	ReplyToAddresses *[]string `ub:"reply-to-addresses"`
	ReturnPath       *string   `ub:"return-path"`
	// Region overrides the configured region within its partition. Empty uses configuration.
	Region *string `ub:"region"`
}

// SendEmailActionOutput identifies the message SES accepted for sending.
type SendEmailActionOutput struct {
	MessageId string `ub:"message-id"`
}

type sendEmailClient interface {
	SendEmail(context.Context, *ses.SendEmailInput, ...func(*ses.Options)) (
		*ses.SendEmailOutput, error,
	)
}

func (r SendEmailAction) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.Expr(
			"input.source != null", constraint.Bind("source", r.Source),
		)).Message("source is required"),
		constraint.Must(constraint.Expr(
			"input.subject != null", constraint.Bind("subject", r.Subject),
		)).Message("subject is required"),
		constraint.AtLeastOneOf(r.TextBody, r.HtmlBody).
			Message("text-body or html-body must be specified"),
	}
}

func (r *SendEmailAction) Run(ctx context.Context, cfg *awsCfg) (*SendEmailActionOutput, error) {
	loaded, err := awscfg.Load(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("load AWS configuration for SES SendEmail: %w", err)
	}
	if region := aws.ToString(r.Region); region != "" {
		configured := partition.Of(loaded.Region)
		if selected := partition.Of(region); selected != configured {
			return nil, fmt.Errorf("region %q belongs to partition %q, expected %q",
				region, selected, configured)
		}
		loaded.Region = region
	}
	return r.run(ctx, ses.NewFromConfig(loaded))
}

func (r *SendEmailAction) run(ctx context.Context, client sendEmailClient) (
	*SendEmailActionOutput, error,
) {
	result, err := client.SendEmail(ctx, r.prepareRequest())
	if err != nil {
		return nil, fmt.Errorf("send SES email from %q: %w", r.Source, err)
	}
	return &SendEmailActionOutput{MessageId: aws.ToString(result.MessageId)}, nil
}

func (r *SendEmailAction) prepareRequest() *ses.SendEmailInput {
	request := &ses.SendEmailInput{
		Source: aws.String(r.Source), Destination: &types.Destination{}, ReturnPath: r.ReturnPath,
		Message: &types.Message{
			Subject: &types.Content{Data: aws.String(r.Subject)}, Body: &types.Body{},
		},
	}
	if r.TextBody != nil {
		request.Message.Body.Text = &types.Content{Data: r.TextBody}
	}
	if r.HtmlBody != nil {
		request.Message.Body.Html = &types.Content{Data: r.HtmlBody}
	}
	if r.ToAddresses != nil {
		request.Destination.ToAddresses = *r.ToAddresses
	}
	if r.CcAddresses != nil {
		request.Destination.CcAddresses = *r.CcAddresses
	}
	if r.BccAddresses != nil {
		request.Destination.BccAddresses = *r.BccAddresses
	}
	if r.ReplyToAddresses != nil {
		request.ReplyToAddresses = *r.ReplyToAddresses
	}
	return request
}
