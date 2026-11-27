package ses

import (
	"github.com/cloudboss/unobin/pkg/awscfg"
	"github.com/cloudboss/unobin/pkg/runtime"

	"github.com/cloudboss/unobin-library-aws/config"
	svc "github.com/cloudboss/unobin-library-aws/internal/service/ses"
)

func Library() *runtime.Library {
	return &runtime.Library{
		Name: "aws-ses", Description: "AWS SES library for Unobin.",
		Compatibility: runtime.LibraryCompatibility{
			RequiredAPI: "1.1", SuggestedUnobinVersion: "v0.13.0",
		},
		Configuration: config.LibraryConfiguration(),
		Actions: map[string]runtime.ActionRegistration{
			"send-email": runtime.MakeAction[
				svc.SendEmailAction, *svc.SendEmailActionOutput, *awscfg.Configuration,
			](),
		},
		Resources: map[string]runtime.ResourceRegistration{
			"email-identity": runtime.MakeResource[
				svc.EmailIdentityResource, *svc.EmailIdentityResourceOutput, *awscfg.Configuration,
			]((&svc.EmailIdentityResource{}).ResourceDefinition()),
		},
	}
}
