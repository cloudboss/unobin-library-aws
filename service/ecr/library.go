package ecr

import (
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/config"
	svc "github.com/cloudboss/unobin-library-aws/internal/service/ecr"
)

type resourcePtr[T, Out any] interface {
	*T
	runtime.TypedResource[T, Out, *awscfg.Configuration]
	ResourceDefinition() runtime.ResourceDefinition[T, Out, *awscfg.Configuration]
}

type dataSourcePtr[T, Out any] interface {
	*T
	runtime.TypedDataSource[Out, *awscfg.Configuration]
}

func makeResource[T, Out any, PT resourcePtr[T, Out]]() runtime.ResourceRegistration {
	return runtime.MakeResource[T, Out, *awscfg.Configuration, PT](PT(new(T)).ResourceDefinition())
}

func makeDataSource[T, Out any, PT dataSourcePtr[T, Out]]() runtime.DataSourceRegistration {
	return runtime.MakeDataSource[T, Out, *awscfg.Configuration, PT]()
}

func Library() *runtime.Library {
	return &runtime.Library{
		Name:        "aws-ecr",
		Description: "AWS ECR library for Unobin.",
		Compatibility: runtime.LibraryCompatibility{
			RequiredAPI:            "1.1",
			SuggestedUnobinVersion: "v0.13.0",
		},
		Configuration: config.LibraryConfiguration(),
		Resources: map[string]runtime.ResourceRegistration{
			"pull-through-cache-rule": makeResource[
				svc.PullThroughCacheRuleResource, *svc.PullThroughCacheRuleResourceOutput,
			](),
			"repository": makeResource[svc.RepositoryResource, *svc.RepositoryResourceOutput](),
			"registry-scanning-configuration": makeResource[
				svc.RegistryScanningConfigurationResource, *svc.RegistryScanningConfigurationResourceOutput,
			](),
			"replication-configuration": makeResource[
				svc.ReplicationConfigurationResource, *svc.ReplicationConfigurationResourceOutput,
			](),
		},
		DataSources: map[string]runtime.DataSourceRegistration{
			"image":      makeDataSource[svc.ImageDataSource, *svc.ImageDataSourceOutput](),
			"repository": makeDataSource[svc.RepositoryDataSource, *svc.RepositoryDataSourceOutput](),
		},
	}
}
