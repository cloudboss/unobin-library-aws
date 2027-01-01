package acme

import (
	"os"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang/syntax"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

func TestIssuerTrustPolicy(t *testing.T) {
	source, err := os.ReadFile("factory.ub")
	require.NoError(t, err)
	parsed, err := syntax.ParseSource("factory.ub", source)
	require.NoError(t, err)
	require.NotNil(t, parsed.Factory)
	for _, resource := range parsed.Factory.Body.Resources {
		if resource.Name.Name != "issuer" {
			continue
		}
		for _, field := range resource.Body.Fields {
			if field.Key.Name != "assume-role-policy-document" {
				continue
			}
			policy, err := runtime.Eval(field.Value, &runtime.EvalContext{})
			require.NoError(t, err)
			require.JSONEq(t, `{
				"Version": "2012-10-17",
				"Statement": [{
					"Effect": "Allow",
					"Principal": {"Service": "acm-acme.amazonaws.com"},
					"Action": ["sts:AssumeRole", "sts:TagSession", "sts:SetSourceIdentity"],
					"Condition": {"StringLikeIfExists": {"sts:SourceIdentity": "acm-acme-*"}}
				}]
			}`, policy.(string))
			return
		}
	}
	t.Fatal("missing issuer trust policy")
}
