package codebuild

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/codebuild"
	"github.com/aws/aws-sdk-go-v2/service/codebuild/types"
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type webhookClient interface {
	CreateWebhook(context.Context, *sdk.CreateWebhookInput,
		...func(*sdk.Options)) (*sdk.CreateWebhookOutput, error)
	BatchGetProjects(context.Context, *sdk.BatchGetProjectsInput,
		...func(*sdk.Options)) (*sdk.BatchGetProjectsOutput, error)
	UpdateWebhook(context.Context, *sdk.UpdateWebhookInput,
		...func(*sdk.Options)) (*sdk.UpdateWebhookOutput, error)
	DeleteWebhook(context.Context, *sdk.DeleteWebhookInput,
		...func(*sdk.Options)) (*sdk.DeleteWebhookOutput, error)
}

func webhookIdentity(out *WebhookResourceOutput) (string, error) {
	if out == nil || out.ProjectName == "" {
		return "", errors.New("webhook has no persisted project name")
	}
	return out.ProjectName, nil
}

func (r *WebhookResource) Create(ctx context.Context, cfg *awscfg.Configuration,
) (*WebhookResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createWebhook(ctx, client)
}

func (r WebhookResource) createWebhook(ctx context.Context, client webhookClient,
) (_ *WebhookResourceOutput, err error) {
	response, err := client.CreateWebhook(ctx, r.prepareWebhook(nil))
	if err != nil {
		return nil, fmt.Errorf("creating CodeBuild Webhook (%s): %w", r.ProjectName, err)
	}
	saved := &WebhookResourceOutput{
		ProjectName: r.ProjectName, ManualCreation: value(r.ManualCreation),
	}
	defer func() {
		if err == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if cleanupErr := deleteWebhook(cleanup, client, saved); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("compensating delete webhook: %w", cleanupErr))
		}
	}()
	if response == nil || response.Webhook == nil {
		return nil, errors.New("create webhook returned no webhook")
	}
	saved.Secret = aws.ToString(response.Webhook.Secret)
	return readWebhook(ctx, client, saved, true)
}

func (r *WebhookResource) Read(ctx context.Context, cfg *awscfg.Configuration,
	prior runtime.Prior[WebhookResource, *WebhookResourceOutput, *awscfg.Configuration],
) (*WebhookResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return readWebhook(ctx, client, prior.Outputs, false)
}

func readWebhook(ctx context.Context, client webhookClient, saved *WebhookResourceOutput,
	created bool,
) (*WebhookResourceOutput, error) {
	name, err := webhookIdentity(saved)
	if err != nil {
		return nil, err
	}
	response, err := client.BatchGetProjects(ctx, &sdk.BatchGetProjectsInput{Names: []string{name}})
	if err != nil {
		return nil, fmt.Errorf("reading CodeBuild Webhook (%s): %w", name, err)
	}
	if response != nil && len(response.Projects) > 1 {
		if !created {
			return nil, runtime.ErrNotFound
		}
		return nil, fmt.Errorf("reading CodeBuild Webhook (%s): too many results: wanted 1, got %d",
			name, len(response.Projects))
	}
	if response == nil || len(response.Projects) == 0 || response.Projects[0].Webhook == nil {
		if created {
			return nil, fmt.Errorf("reading CodeBuild Webhook (%s): empty result", name)
		}
		return nil, runtime.ErrNotFound
	}
	return webhookOutput(response.Projects[0].Webhook, saved), nil
}

func (r *WebhookResource) Update(ctx context.Context, cfg *awscfg.Configuration,
	prior runtime.Prior[WebhookResource, *WebhookResourceOutput, *awscfg.Configuration],
) (*WebhookResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.updateWebhook(ctx, client, prior)
}

func (r WebhookResource) updateWebhook(ctx context.Context, client webhookClient,
	prior runtime.Prior[WebhookResource, *WebhookResourceOutput, *awscfg.Configuration],
) (*WebhookResourceOutput, error) {
	name, err := webhookIdentity(prior.Outputs)
	if err != nil {
		return nil, err
	}
	current := prior.Observed
	if current == nil {
		current = prior.Outputs
	}
	if r.webhookChanged(prior.Inputs, current) {
		prepared := r.prepareWebhook(current)
		in := &sdk.UpdateWebhookInput{
			ProjectName: aws.String(name), BuildType: prepared.BuildType,
			FilterGroups: prepared.FilterGroups, PullRequestBuildPolicy: prepared.PullRequestBuildPolicy,
		}
		if len(in.FilterGroups) == 0 {
			in.BranchFilter = aws.String(value(r.BranchFilter))
		}
		if _, err := client.UpdateWebhook(ctx, in); err != nil {
			return nil, fmt.Errorf("updating CodeBuild Webhook (%s): %w", name, err)
		}
	}
	return readWebhook(ctx, client, prior.Outputs, false)
}

func (r *WebhookResource) Delete(ctx context.Context, cfg *awscfg.Configuration,
	prior runtime.Prior[WebhookResource, *WebhookResourceOutput, *awscfg.Configuration],
) error {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return err
	}
	return deleteWebhook(ctx, client, prior.Outputs)
}

func deleteWebhook(ctx context.Context, client webhookClient, saved *WebhookResourceOutput,
) error {
	name, err := webhookIdentity(saved)
	if err != nil {
		return err
	}
	_, err = client.DeleteWebhook(ctx, &sdk.DeleteWebhookInput{ProjectName: aws.String(name)})
	var absent *types.ResourceNotFoundException
	if err != nil && !errors.As(err, &absent) {
		return fmt.Errorf("deleting CodeBuild Webhook (%s): %w", name, err)
	}
	return nil
}
