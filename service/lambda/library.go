package lambda

import (
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/config"
	svc "github.com/cloudboss/unobin-library-aws/internal/service/lambda"
)

type resourcePtr[T, Out any] interface {
	*T
	runtime.TypedResource[T, Out, *awscfg.Configuration]
	ResourceDefinition() runtime.ResourceDefinition[T, Out, *awscfg.Configuration]
}

type actionPtr[T, Out any] interface {
	*T
	runtime.TypedAction[Out, *awscfg.Configuration]
}

func makeResource[T, Out any, PT resourcePtr[T, Out]]() runtime.ResourceRegistration {
	return runtime.MakeResource[T, Out, *awscfg.Configuration, PT](PT(new(T)).ResourceDefinition())
}

func makeAction[T, Out any, PT actionPtr[T, Out]]() runtime.ActionRegistration {
	return runtime.MakeAction[T, Out, *awscfg.Configuration, PT]()
}

type dataSourcePtr[T, Out any] interface {
	*T
	runtime.TypedDataSource[Out, *awscfg.Configuration]
}

func makeDataSource[T, Out any, PT dataSourcePtr[T, Out]]() runtime.DataSourceRegistration {
	return runtime.MakeDataSource[T, Out, *awscfg.Configuration, PT]()
}

func Library() *runtime.Library {
	return &runtime.Library{
		Name:        "aws-lambda",
		Description: "AWS Lambda library for Unobin.",
		Compatibility: runtime.LibraryCompatibility{
			RequiredAPI:            "1.1",
			SuggestedUnobinVersion: "v0.13.0",
		},
		Configuration: config.LibraryConfiguration(),
		Resources: map[string]runtime.ResourceRegistration{
			"function":   makeResource[svc.FunctionResource, *svc.FunctionResourceOutput](),
			"alias":      makeResource[svc.AliasResource, *svc.AliasResourceOutput](),
			"permission": makeResource[svc.PermissionResource, *svc.PermissionResourceOutput](),
			"event-source-mapping": makeResource[
				svc.EventSourceMappingResource,
				*svc.EventSourceMappingResourceOutput](),
			"function-event-invoke-config": makeResource[
				svc.FunctionEventInvokeConfigResource,
				*svc.FunctionEventInvokeConfigResourceOutput](),
			"provisioned-concurrency-config": makeResource[
				svc.ProvisionedConcurrencyConfigResource,
				*svc.ProvisionedConcurrencyConfigResourceOutput](),
			"layer-version": makeResource[
				svc.LayerVersionResource, *svc.LayerVersionResourceOutput](),
			"function-url": makeResource[svc.FunctionUrlResource, *svc.FunctionUrlResourceOutput](),
		},
		DataSources: map[string]runtime.DataSourceRegistration{
			"function": makeDataSource[svc.FunctionDataSource, *svc.FunctionDataSourceOutput](),
			"layer-version": makeDataSource[
				svc.LayerVersionDataSource, *svc.LayerVersionDataSourceOutput](),
		},
		Actions: map[string]runtime.ActionRegistration{
			"invoke": makeAction[svc.InvokeAction, *svc.InvokeActionOutput](),
		},
	}
}
