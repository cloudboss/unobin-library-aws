package ecr

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/cloudboss/unobin/pkg/constraint"
	"github.com/cloudboss/unobin/pkg/runtime"
)

type RegistryScanningConfigurationResource struct {
	ScanType string                  `ub:"scan-type"`
	Rules    *[]RegistryScanningRule `ub:"rules"`
}

type RegistryScanningRule struct {
	ScanFrequency     string                     `ub:"scan-frequency"`
	RepositoryFilters []ScanningRepositoryFilter `ub:"repository-filters"`
}

type ScanningRepositoryFilter struct {
	Filter     string `ub:"filter"`
	FilterType string `ub:"filter-type"`
}

type RegistryScanningConfiguration struct {
	ScanType string                 `ub:"scan-type"`
	Rules    []RegistryScanningRule `ub:"rules"`
}

type RegistryScanningConfigurationResourceOutput struct {
	RegistryID            string                         `ub:"registry-id"`
	Region                string                         `ub:"region"`
	ScanningConfiguration *RegistryScanningConfiguration `ub:"scanning-configuration"`
}

type scanningPrior = runtime.Prior[
	RegistryScanningConfigurationResource, *RegistryScanningConfigurationResourceOutput, *awsCfg,
]
type scanningClient interface {
	PutRegistryScanningConfiguration(context.Context, *ecr.PutRegistryScanningConfigurationInput,
		...func(*ecr.Options)) (*ecr.PutRegistryScanningConfigurationOutput, error)
	GetRegistryScanningConfiguration(context.Context, *ecr.GetRegistryScanningConfigurationInput,
		...func(*ecr.Options)) (*ecr.GetRegistryScanningConfigurationOutput, error)
}

func (r RegistryScanningConfigurationResource) Constraints() []constraint.Constraint {
	return []constraint.Constraint{
		constraint.Must(constraint.OneOf(r.ScanType, "BASIC", "ENHANCED")).
			Message("scan-type must be BASIC or ENHANCED"),
		constraint.Must(constraint.MaxItems(r.Rules, 100)).
			Message("rules must contain at most 100 entries"),
		constraint.ForEach(r.Rules, func(rule RegistryScanningRule) []constraint.Constraint {
			return []constraint.Constraint{
				constraint.Must(constraint.OneOf(rule.ScanFrequency,
					"SCAN_ON_PUSH", "CONTINUOUS_SCAN", "MANUAL")).
					Message("scan-frequency must be SCAN_ON_PUSH, CONTINUOUS_SCAN or MANUAL"),
				constraint.Must(constraint.NotEquals(rule.RepositoryFilters, nil)).
					Message("repository-filters is required"),
				constraint.Must(constraint.MinItems(rule.RepositoryFilters, 1)).
					Message("repository-filters must contain at least one entry"),
				constraint.ForEach(rule.RepositoryFilters,
					func(filter ScanningRepositoryFilter) []constraint.Constraint {
						return []constraint.Constraint{
							constraint.Must(constraint.NotEquals(filter.Filter, nil)).Message("filter is required"),
							constraint.Must(constraint.MinItems(filter.Filter, 1)).
								Message("filter must contain 1-256 characters"),
							constraint.Must(constraint.MaxItems(filter.Filter, 256)).
								Message("filter must contain 1-256 characters"),
							constraint.Must(constraint.IsMatch(filter.Filter,
								"^[0-9a-z*](?:[0-9a-z_./*-]?[0-9a-z*]+)*$")).
								Message("filter must match repository wildcard syntax"),
							constraint.Must(constraint.OneOf(filter.FilterType, "WILDCARD")).
								Message("filter-type must be WILDCARD"),
						}
					}),
			}
		}),
	}
}

func (*RegistryScanningConfigurationResource) ResourceDefinition() runtime.ResourceDefinition[
	RegistryScanningConfigurationResource, *RegistryScanningConfigurationResourceOutput, *awsCfg,
] {
	return runtime.ResourceDefinition[
		RegistryScanningConfigurationResource, *RegistryScanningConfigurationResourceOutput, *awsCfg,
	]{
		SchemaVersion: 1,
		Equality: []runtime.InputEqualityRule[RegistryScanningConfigurationResource]{
			runtime.EqualBy(runtime.InputField(func(r *RegistryScanningConfigurationResource,
			) **[]RegistryScanningRule {
				return &r.Rules
			}), scanningRulesEqual),
		},
		Replace: runtime.Replacement[
			RegistryScanningConfigurationResource, *RegistryScanningConfigurationResourceOutput, *awsCfg,
		]{ConfigurationFields: []runtime.AnyConfigurationField[*awsCfg]{
			runtime.ConfigurationField(func(cfg *awsCfg) **string { return &cfg.Region }),
		}},
		StableID: func(_ RegistryScanningConfigurationResource,
			out *RegistryScanningConfigurationResourceOutput,
		) (string, error) {
			if err := checkScanningIdentity(out); err != nil {
				return "", err
			}
			return out.RegistryID + "@" + out.Region, nil
		},
	}
}

func (r *RegistryScanningConfigurationResource) Create(ctx context.Context, cfg *awsCfg,
) (*RegistryScanningConfigurationResourceOutput, error) {
	client, identity, err := newReplicationClient(ctx, cfg, nil)
	if err != nil {
		return nil, err
	}
	return r.createScanning(ctx, client, scanningIdentityFromReplication(identity))
}

func (r *RegistryScanningConfigurationResource) Read(ctx context.Context, cfg *awsCfg,
	prior scanningPrior,
) (*RegistryScanningConfigurationResourceOutput, error) {
	client, identity, err := priorScanningClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return readScanning(ctx, client, identity)
}

func (r *RegistryScanningConfigurationResource) Update(ctx context.Context, cfg *awsCfg,
	prior scanningPrior,
) (*RegistryScanningConfigurationResourceOutput, error) {
	client, identity, err := priorScanningClient(ctx, cfg, prior)
	if err != nil {
		return nil, err
	}
	return r.updateScanning(ctx, client, identity, prior)
}

func (*RegistryScanningConfigurationResource) Delete(ctx context.Context, cfg *awsCfg,
	prior scanningPrior,
) error {
	client, _, err := priorScanningClient(ctx, cfg, prior)
	if err != nil {
		return err
	}
	reset := RegistryScanningConfigurationResource{ScanType: "BASIC"}
	if _, err := client.PutRegistryScanningConfiguration(ctx, prepareScanningPut(reset)); err != nil {
		return fmt.Errorf("reset registry scanning configuration: %w", err)
	}
	return nil
}

func prepareScanningPut(r RegistryScanningConfigurationResource,
) *ecr.PutRegistryScanningConfigurationInput {
	in := &ecr.PutRegistryScanningConfigurationInput{
		ScanType: types.ScanType(r.ScanType), Rules: []types.RegistryScanningRule{},
	}
	if r.Rules == nil {
		return in
	}
	in.Rules = make([]types.RegistryScanningRule, len(*r.Rules))
	for i, rule := range *r.Rules {
		converted := &in.Rules[i]
		converted.ScanFrequency = types.ScanFrequency(rule.ScanFrequency)
		converted.RepositoryFilters = make([]types.ScanningRepositoryFilter, len(rule.RepositoryFilters))
		for j, filter := range rule.RepositoryFilters {
			converted.RepositoryFilters[j] = types.ScanningRepositoryFilter{
				Filter:     aws.String(filter.Filter),
				FilterType: types.ScanningRepositoryFilterType(filter.FilterType),
			}
		}
	}
	return in
}

func scanningRulesEqual(a, b *[]RegistryScanningRule) bool {
	left := RegistryScanningConfigurationResource{Rules: a}
	right := RegistryScanningConfigurationResource{Rules: b}
	return reflect.DeepEqual(prepareScanningPut(left), prepareScanningPut(right))
}

func (r RegistryScanningConfigurationResource) createScanning(ctx context.Context,
	client scanningClient, identity *RegistryScanningConfigurationResourceOutput,
) (*RegistryScanningConfigurationResourceOutput, error) {
	snapshot, err := client.GetRegistryScanningConfiguration(ctx,
		&ecr.GetRegistryScanningConfigurationInput{})
	if err != nil {
		return nil, fmt.Errorf("snapshot registry scanning configuration: %w", err)
	}
	if snapshot == nil || snapshot.ScanningConfiguration == nil {
		return nil, errors.New("snapshot registry scanning configuration is missing")
	}
	restore := &ecr.PutRegistryScanningConfigurationInput{
		ScanType: snapshot.ScanningConfiguration.ScanType, Rules: snapshot.ScanningConfiguration.Rules,
	}
	if restore.Rules == nil {
		restore.Rules = []types.RegistryScanningRule{}
	}
	if _, err := client.PutRegistryScanningConfiguration(ctx, prepareScanningPut(r)); err != nil {
		return nil, fmt.Errorf("put registry scanning configuration: %w", err)
	}
	out, err := readScanning(ctx, client, identity)
	if err == nil {
		return out, nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	_, cleanupErr := client.PutRegistryScanningConfiguration(cleanupCtx, restore)
	if cleanupErr != nil {
		err = errors.Join(err, fmt.Errorf("restore registry scanning configuration: %w", cleanupErr))
	}
	return nil, err
}

func (r RegistryScanningConfigurationResource) updateScanning(ctx context.Context,
	client scanningClient, identity *RegistryScanningConfigurationResourceOutput, prior scanningPrior,
) (*RegistryScanningConfigurationResourceOutput, error) {
	current := prior.Observed
	if current == nil {
		current = prior.Outputs
	}
	if err := checkScanningIdentity(current); err != nil {
		return nil, err
	}
	if current.RegistryID != identity.RegistryID || current.Region != identity.Region {
		return nil, errors.New("registry scanning configuration observation differs from saved identity")
	}
	if current.ScanningConfiguration == nil {
		return nil, errors.New("observed registry scanning configuration is missing")
	}
	actual := RegistryScanningConfigurationResource{
		ScanType: current.ScanningConfiguration.ScanType, Rules: &current.ScanningConfiguration.Rules,
	}
	if reflect.DeepEqual(prepareScanningPut(r), prepareScanningPut(actual)) {
		return current, nil
	}
	if _, err := client.PutRegistryScanningConfiguration(ctx, prepareScanningPut(r)); err != nil {
		return nil, fmt.Errorf("put registry scanning configuration: %w", err)
	}
	return readScanning(ctx, client, identity)
}

func readScanning(ctx context.Context, client scanningClient,
	identity *RegistryScanningConfigurationResourceOutput,
) (*RegistryScanningConfigurationResourceOutput, error) {
	result, err := client.GetRegistryScanningConfiguration(ctx,
		&ecr.GetRegistryScanningConfigurationInput{})
	if err != nil {
		return nil, fmt.Errorf("get registry scanning configuration: %w", err)
	}
	if result == nil {
		return nil, runtime.ErrNotFound
	}
	if result.ScanningConfiguration == nil {
		return nil, errors.New("registry scanning configuration is missing from response")
	}
	if aws.ToString(result.RegistryId) != identity.RegistryID {
		return nil, errors.New("registry scanning configuration account differs from saved identity")
	}
	configuration := &RegistryScanningConfiguration{
		ScanType: string(result.ScanningConfiguration.ScanType),
		Rules:    make([]RegistryScanningRule, len(result.ScanningConfiguration.Rules)),
	}
	for i, rule := range result.ScanningConfiguration.Rules {
		converted := &configuration.Rules[i]
		converted.ScanFrequency = string(rule.ScanFrequency)
		converted.RepositoryFilters = make([]ScanningRepositoryFilter, len(rule.RepositoryFilters))
		for j, filter := range rule.RepositoryFilters {
			converted.RepositoryFilters[j] = ScanningRepositoryFilter{
				Filter: aws.ToString(filter.Filter), FilterType: string(filter.FilterType),
			}
		}
	}
	return &RegistryScanningConfigurationResourceOutput{
		RegistryID: identity.RegistryID, Region: identity.Region, ScanningConfiguration: configuration,
	}, nil
}

func checkScanningIdentity(out *RegistryScanningConfigurationResourceOutput) error {
	if out == nil || out.RegistryID == "" || out.Region == "" {
		return errors.New("registry scanning configuration identity requires registry-id and region")
	}
	return nil
}

func scanningIdentityFromReplication(out *ReplicationConfigurationResourceOutput,
) *RegistryScanningConfigurationResourceOutput {
	return &RegistryScanningConfigurationResourceOutput{RegistryID: out.RegistryID, Region: out.Region}
}

func priorScanningClient(ctx context.Context, cfg *awsCfg, prior scanningPrior,
) (*ecr.Client, *RegistryScanningConfigurationResourceOutput, error) {
	if err := checkScanningIdentity(prior.Outputs); err != nil {
		return nil, nil, err
	}
	client, identity, err := priorReplicationClient(ctx, cfg, replicationPrior{
		Configuration: prior.Configuration,
		Outputs: &ReplicationConfigurationResourceOutput{
			RegistryID: prior.Outputs.RegistryID, Region: prior.Outputs.Region,
		},
	})
	if err != nil {
		return nil, nil, err
	}
	return client, scanningIdentityFromReplication(identity), nil
}
