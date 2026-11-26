package dynamodb

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type tableLookupRetryer struct {
	aws.Retryer
}

func (r tableLookupRetryer) IsErrorRetryable(err error) bool {
	var limit *types.LimitExceededException
	if errors.As(err, &limit) {
		message := limit.ErrorMessage()
		if strings.Contains(message,
			"Requested MaxReadRequestUnits for OnDemandThroughput for table exceeds "+
				"TableMaxReadCapacityUnits") || strings.Contains(message,
			"Requested MaxWriteRequestUnits for OnDemandThroughput for table exceeds "+
				"TableMaxWriteCapacityUnits") {
			return false
		}
		if strings.Contains(message, "Subscriber limit exceeded:") {
			return true
		}
	}
	return r.Retryer.IsErrorRetryable(err)
}

func (r tableLookupRetryer) GetAttemptToken(ctx context.Context) (func(error) error, error) {
	if retryer, ok := r.Retryer.(aws.RetryerV2); ok {
		return retryer.GetAttemptToken(ctx)
	}
	return r.GetInitialToken(), nil
}
