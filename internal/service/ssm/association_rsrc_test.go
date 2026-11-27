package ssm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

func TestAssociationPrepareRequest(t *testing.T) {
	r := AssociationResource{Name: "document", CalendarNames: &[]string{"", "b", "b", "a"},
		Targets:         &[]AssociationTarget{{Key: "tag:k", Values: []string{""}}},
		Parameters:      &map[string]string{"empty": "", "comma": "a,b"},
		OutputLocation:  &AssociationOutputLocation{S3BucketName: "bucket"},
		DocumentVersion: aws.String("$LATEST"), ApplyOnlyAtCronInterval: aws.Bool(false)}
	require.Equal(t, &ssm.CreateAssociationInput{Name: aws.String("document"),
		CalendarNames: []string{"a", "b"}, DocumentVersion: aws.String("$LATEST"),
		Targets:    []ssmtypes.Target{{Key: aws.String("tag:k"), Values: []string{}}},
		Parameters: map[string][]string{"empty": {""}, "comma": {"a,b"}},
		OutputLocation: &ssmtypes.InstanceAssociationOutputLocation{
			S3Location: &ssmtypes.S3OutputLocation{OutputS3BucketName: aws.String("bucket"),
				OutputS3KeyPrefix: aws.String("")}},
	}, r.prepareRequest())
}

type associationStub struct {
	associationService
	create   func(context.Context) (*ssm.CreateAssociationOutput, error)
	describe func(context.Context) (*ssm.DescribeAssociationOutput, error)
	delete   func(context.Context, *ssm.DeleteAssociationInput) error
}

func (s associationStub) CreateAssociation(ctx context.Context, _ *ssm.CreateAssociationInput,
	_ ...func(*ssm.Options),
) (*ssm.CreateAssociationOutput, error) {
	return s.create(ctx)
}

func (s associationStub) DescribeAssociation(ctx context.Context, _ *ssm.DescribeAssociationInput,
	_ ...func(*ssm.Options),
) (*ssm.DescribeAssociationOutput, error) {
	return s.describe(ctx)
}

func (s associationStub) DeleteAssociation(ctx context.Context, in *ssm.DeleteAssociationInput,
	_ ...func(*ssm.Options),
) (*ssm.DeleteAssociationOutput, error) {
	return nil, s.delete(ctx, in)
}

func TestAssociationMalformedAbsence(t *testing.T) {
	for _, result := range []*ssm.DescribeAssociationOutput{nil, {},
		{AssociationDescription: &ssmtypes.AssociationDescription{}}} {
		c := associationClient{ssm: associationStub{describe: func(context.Context) (
			*ssm.DescribeAssociationOutput, error,
		) {
			return result, nil
		}}}
		_, err := c.describe(t.Context(), "saved-id")
		require.ErrorIs(t, err, runtime.ErrNotFound)
	}
}

func TestAssociationAcceptedCreateCleanupContext(t *testing.T) {
	for _, cleanupFails := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(t.Context())
		original, cleanupErr := errors.New("original failure"), errors.New("cleanup failure")
		var deleted []string
		client := &associationClient{ssm: associationStub{
			create: func(context.Context) (*ssm.CreateAssociationOutput, error) {
				description := &ssmtypes.AssociationDescription{AssociationId: aws.String("captured-id")}
				return &ssm.CreateAssociationOutput{AssociationDescription: description}, nil
			},
			describe: func(context.Context) (*ssm.DescribeAssociationOutput, error) {
				cancel(original)
				return nil, original
			},
			delete: func(ctx context.Context, in *ssm.DeleteAssociationInput) error {
				require.NoError(t, ctx.Err())
				require.Nil(t, context.Cause(ctx))
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				require.InDelta(t, 120, time.Until(deadline).Seconds(), 0.1)
				deleted = append(deleted, aws.ToString(in.AssociationId))
				if cleanupFails {
					return cleanupErr
				}
				return nil
			},
		}}
		r := AssociationResource{Name: "document"}
		out, err := r.create(ctx, client, r.prepareRequest())
		require.Nil(t, out)
		require.ErrorIs(t, err, original)
		if cleanupFails {
			require.ErrorIs(t, err, cleanupErr)
		}
		require.Equal(t, []string{"captured-id"}, deleted)
		cancel(nil)
	}
}

func TestAssociationWaitSuccess(t *testing.T) {
	err := waitAssociation(t.Context(), time.Second,
		associationClock{now: time.Now},
		func(context.Context) (*ssmtypes.AssociationDescription, error) {
			return &ssmtypes.AssociationDescription{
				Overview: &ssmtypes.AssociationOverview{Status: aws.String("Success")}}, nil
		})
	require.NoError(t, err)
}
