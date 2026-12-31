package acm

import (
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/config"
	svc "github.com/cloudboss/unobin-library-aws/internal/service/acm"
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
		Name:        "aws-acm",
		Description: "AWS ACM library for Unobin.",
		Compatibility: runtime.LibraryCompatibility{
			RequiredAPI:            "1.0",
			SuggestedUnobinVersion: "v0.13.0",
		},
		Configuration: config.LibraryConfiguration(),
		Resources: map[string]runtime.ResourceRegistration{
			"acme-domain-validation": makeResource[
				svc.ACMEDomainValidationResource, *svc.ACMEDomainValidationResourceOutput](),
			"acme-endpoint": makeResource[
				svc.ACMEEndpointResource, *svc.ACMEEndpointResourceOutput](),
			"acme-external-account-binding": makeResource[
				svc.ACMEExternalAccountBindingResource,
				*svc.ACMEExternalAccountBindingResourceOutput](),
			"certificate": makeResource[svc.CertificateResource, *svc.CertificateResourceOutput](),
			"certificate-validation": makeResource[
				svc.CertificateValidationResource, *svc.CertificateValidationResourceOutput](),
		},
		DataSources: map[string]runtime.DataSourceRegistration{
			"acme-external-account-binding-credentials": makeDataSource[
				svc.ACMEExternalAccountBindingCredentialsDataSource,
				*svc.ACMEExternalAccountBindingCredentialsDataSourceOutput](),
			"certificate": makeDataSource[svc.CertificateDataSource, *svc.CertificateDataSourceOutput](),
		},
	}
}
