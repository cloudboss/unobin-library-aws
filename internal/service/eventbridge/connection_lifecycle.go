package eventbridge

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/service/eventbridge"
	"github.com/cloudboss/unobin/pkg/runtime"
)

func (r *ConnectionResource) Create(ctx context.Context,
	cfg *awsCfg) (*ConnectionResourceOutput, error) {
	client, err := newClient(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return r.createConnection(ctx, client)
}

func (r *ConnectionResource) createConnection(ctx context.Context,
	client connectionClient) (*ConnectionResourceOutput, error) {
	in, err := r.prepareConnection(r.Name)
	if err != nil {
		return nil, err
	}
	if _, err := client.CreateConnection(ctx, in); err != nil {
		return nil, fmt.Errorf("create connection %s: %w", r.Name, err)
	}
	name := aws.ToString(in.Name)
	_, err = waitConnection(ctx, client, name, "create", 20*time.Minute, realConnectionClock())
	var out *ConnectionResourceOutput
	if err == nil {
		out, err = readConnection(ctx, client, name, r.AuthParameters,
			connectionSubmittedAuth(in, r.AuthParameters))
	}
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return nil, errors.Join(err, deleteConnection(cleanupCtx, client, name))
}

func (r *ConnectionResource) Read(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg],
) (*ConnectionResourceOutput, error) {
	client, err := newConnectionPriorClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return readConnection(ctx, client, connectionName(r.Name, prior.Outputs),
		prior.Inputs.AuthParameters, connectionPriorAuth(prior.Outputs))
}

func (r *ConnectionResource) Update(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg],
) (*ConnectionResourceOutput, error) {
	client, err := newConnectionPriorClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return r.updateConnection(ctx, client, prior)
}

func (r *ConnectionResource) updateConnection(ctx context.Context, client connectionClient,
	prior runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg],
) (*ConnectionResourceOutput, error) {
	name := connectionName(r.Name, prior.Outputs)
	in, err := r.prepareConnection(name)
	if err != nil {
		return nil, err
	}
	observed := prior.Observed
	if observed == nil {
		observed = prior.Outputs
	}
	old, oldErr := prior.Inputs.prepareConnection(name)
	if oldErr == nil && reflect.DeepEqual(in, old) && !connectionNeedsUpdate(in, observed) {
		return observed, nil
	}
	if _, err := client.UpdateConnection(ctx, connectionUpdate(in)); err != nil {
		return nil, fmt.Errorf("update connection %s: %w", name, err)
	}
	if _, err := waitConnection(ctx, client, name, "update", 20*time.Minute,
		realConnectionClock()); err != nil {
		return nil, err
	}
	return readConnection(ctx, client, name, r.AuthParameters,
		connectionSubmittedAuth(in, r.AuthParameters))
}

func (r *ConnectionResource) Delete(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg],
) error {
	client, err := newConnectionPriorClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	return deleteConnection(ctx, client, connectionName(r.Name, prior.Outputs))
}

func deleteConnection(ctx context.Context, client connectionClient, name string) error {
	_, err := client.DeleteConnection(ctx, &eventbridge.DeleteConnectionInput{Name: aws.String(name)})
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("delete connection %s: %w", name, err)
	}
	_, err = waitConnection(ctx, client, name, "delete", 2*time.Minute, realConnectionClock())
	return err
}

func newConnectionPriorClient(ctx context.Context, cfg *awsCfg,
	prior runtime.Prior[ConnectionResource, *ConnectionResourceOutput, *awsCfg],
) (*eventbridge.Client, error) {
	if prior.Configuration != nil {
		cfg = prior.Configuration
		if aws.ToString(cfg.Region) != "" {
			return newClient(ctx, cfg)
		}
	}
	if prior.Outputs == nil || prior.Outputs.ConnectionArn == "" {
		return newClient(ctx, cfg)
	}
	identity, err := arn.Parse(prior.Outputs.ConnectionArn)
	if err != nil {
		return nil, fmt.Errorf("parse prior connection ARN: %w", err)
	}
	if identity.Service != "events" || identity.Region == "" {
		return nil, fmt.Errorf("prior connection ARN has no EventBridge region: %q",
			prior.Outputs.ConnectionArn)
	}
	var regional awsCfg
	if cfg != nil {
		regional = *cfg
	}
	regional.Region = aws.String(identity.Region)
	return newClient(ctx, &regional)
}

func connectionName(fallback string, prior *ConnectionResourceOutput) string {
	if prior != nil && prior.Name != "" {
		return prior.Name
	}
	return fallback
}

func connectionPriorAuth(prior *ConnectionResourceOutput) *ConnectionAuthOutput {
	if prior != nil {
		return prior.AuthParameters
	}
	return nil
}
