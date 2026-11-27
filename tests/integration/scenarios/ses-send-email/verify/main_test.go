package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/ses"
	"github.com/aws/aws-sdk-go-v2/service/ses/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

type verificationStub struct {
	emails map[string]types.IdentityVerificationAttributes
	err    error
	calls  []*ses.GetIdentityVerificationAttributesInput
}

func (s *verificationStub) GetIdentityVerificationAttributes(_ context.Context,
	in *ses.GetIdentityVerificationAttributesInput, _ ...func(*ses.Options),
) (*ses.GetIdentityVerificationAttributesOutput, error) {
	s.calls = append(s.calls, in)
	return &ses.GetIdentityVerificationAttributesOutput{VerificationAttributes: s.emails}, s.err
}

func TestVerifyPhase(t *testing.T) {
	for _, phase := range []string{"applied", "updated", "destroyed"} {
		t.Run(phase, func(t *testing.T) {
			client := &verificationStub{emails: map[string]types.IdentityVerificationAttributes{}}
			id := ""
			if phase != "destroyed" {
				id = phase + "-id"
				for _, email := range identities {
					client.emails[email] = types.IdentityVerificationAttributes{
						VerificationStatus: types.VerificationStatusPending,
					}
				}
			}
			var calls []string
			err := verifyPhase(t.Context(), phase, client, id, "initial-id", func() (string, error) {
				calls = append(calls, "saved-skip-apply")
				return id, nil
			})
			require.NoError(t, err)
			require.Equal(t, []*ses.GetIdentityVerificationAttributesInput{
				{Identities: identities},
			}, client.calls)
			var want []string
			if phase != "destroyed" {
				want = []string{"saved-skip-apply"}
			}
			require.Equal(t, want, calls)
		})
	}
}

func TestVerifyRejectsWrongCloudStateAndAcceptance(t *testing.T) {
	managed := map[string]types.IdentityVerificationAttributes{
		identities[0]: {}, identities[1]: {},
	}
	for _, tt := range []struct {
		name, phase, id, initial, reused string
		emails                           map[string]types.IdentityVerificationAttributes
		err                              error
	}{
		{name: "missing", phase: "applied", emails: map[string]types.IdentityVerificationAttributes{}},
		{name: "extra", phase: "applied", emails: map[string]types.IdentityVerificationAttributes{
			identities[0]: {}, identities[1]: {}, "unexpected": {},
		}},
		{name: "not-destroyed", phase: "destroyed", emails: managed},
		{name: "no-id", phase: "applied", emails: managed},
		{name: "reused-update", phase: "updated", id: "same", initial: "same", emails: managed},
		{name: "no-initial", phase: "updated", id: "new", emails: managed},
		{name: "skip-resend", phase: "applied", id: "first", reused: "second", emails: managed},
		{name: "retained-action", phase: "destroyed", id: "stale"},
		{name: "api-error", phase: "applied", err: errors.New("read failed")},
		{name: "bad-phase", phase: "other"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &verificationStub{emails: tt.emails, err: tt.err}
			err := verifyPhase(t.Context(), tt.phase, client, tt.id, tt.initial,
				func() (string, error) { return tt.reused, nil })
			require.Error(t, err)
		})
	}
}

func TestCheckUnchangedPlan(t *testing.T) {
	steps := []runtime.PlanStep{
		{Address: "resource.sender", Kind: runtime.NodeResource, Decision: runtime.DecisionNoOp},
		{Address: "resource.recipient", Kind: runtime.NodeResource, Decision: runtime.DecisionNoOp},
		{Address: "action.send-email", Kind: runtime.NodeAction, Decision: runtime.DecisionSkip,
			PriorOutputs: map[string]any{"message-id": "accepted"}},
	}
	require.NoError(t, checkPlan(&runtime.PlanFile{Steps: steps}, "accepted"))
	require.Error(t, checkPlan(&runtime.PlanFile{Steps: steps}, "different"))
	steps[2].Decision = runtime.DecisionRerun
	require.Error(t, checkPlan(&runtime.PlanFile{Steps: steps}, "accepted"))
	require.Error(t, checkPlan(&runtime.PlanFile{Steps: steps[:2]}, "accepted"))
}
