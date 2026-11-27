package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

type verifyCall struct {
	operation string
	input     any
}

type verifyAPI struct {
	calls  []verifyCall
	emails map[string]types.IdentityVerificationAttributes
}

func (api *verifyAPI) GetIdentityVerificationAttributes(_ context.Context,
	in *ses.GetIdentityVerificationAttributesInput, _ ...func(*ses.Options),
) (*ses.GetIdentityVerificationAttributesOutput, error) {
	api.calls = append(api.calls, verifyCall{"read", in})
	return &ses.GetIdentityVerificationAttributesOutput{VerificationAttributes: api.emails}, nil
}

func (api *verifyAPI) DeleteIdentity(_ context.Context, in *ses.DeleteIdentityInput,
	_ ...func(*ses.Options),
) (*ses.DeleteIdentityOutput, error) {
	api.calls = append(api.calls, verifyCall{"delete", in})
	delete(api.emails, *in.Identity)
	return &ses.DeleteIdentityOutput{}, nil
}

func TestVerifyScenario(t *testing.T) {
	read := verifyCall{"read", &ses.GetIdentityVerificationAttributesInput{
		Identities: []string{initialEmail, replacementEmail},
	}}
	for _, phase := range []string{"applied", "updated", "destroyed"} {
		t.Run(phase, func(t *testing.T) {
			api := &verifyAPI{emails: map[string]types.IdentityVerificationAttributes{}}
			if phase == "applied" {
				api.emails[initialEmail] = types.IdentityVerificationAttributes{VerificationStatus: "Pending"}
			}
			if phase == "updated" {
				api.emails[replacementEmail] = types.IdentityVerificationAttributes{}
			}
			err := verifyScenario(t.Context(), phase, api,
				func(config string, decision runtime.Decision, apply bool) error {
					api.calls = append(api.calls, verifyCall{"plan", []any{config, decision, apply}})
					if decision == runtime.DecisionCreate {
						api.emails[initialEmail] = types.IdentityVerificationAttributes{}
					}
					return nil
				})
			require.NoError(t, err)
			want := []verifyCall{read}
			if phase == "applied" {
				want = append(want,
					verifyCall{"plan", []any{"config.ub", runtime.DecisionNoOp, true}},
					verifyCall{"delete", &ses.DeleteIdentityInput{Identity: aws.String(initialEmail)}},
					verifyCall{"plan", []any{"config.ub", runtime.DecisionCreate, true}},
					read,
				)
			}
			if phase == "updated" {
				want = append(want,
					verifyCall{"plan", []any{"update/config.ub", runtime.DecisionNoOp, true}})
			}
			require.Equal(t, want, api.calls)
		})
	}
}

func TestVerifyRejectsUnexpectedMembership(t *testing.T) {
	for _, phase := range []string{"applied", "updated", "destroyed"} {
		api := &verifyAPI{emails: map[string]types.IdentityVerificationAttributes{
			initialEmail: {}, replacementEmail: {},
		}}
		require.Error(t, verifyScenario(t.Context(), phase, api, nil))
	}
}

func TestCheckPlan(t *testing.T) {
	for _, decision := range []runtime.Decision{runtime.DecisionNoOp, runtime.DecisionCreate} {
		for _, actual := range []runtime.Decision{runtime.DecisionNoOp, runtime.DecisionCreate} {
			path := filepath.Join(t.TempDir(), "saved.plan")
			body, err := runtime.SealPlan(&runtime.Plan{Steps: []*runtime.PlanStep{
				{Address: "resource.identity", Kind: runtime.NodeResource, Decision: actual},
			}}, encrypters.Noop{})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, body, 0o600))
			err = checkPlan(path, decision)
			if decision == actual {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		}
	}
}
