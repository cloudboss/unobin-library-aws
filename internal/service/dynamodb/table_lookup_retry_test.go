package dynamodb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	db "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/require"
)

const readQuota = "Requested MaxReadRequestUnits for OnDemandThroughput for table exceeds " +
	"TableMaxReadCapacityUnits"
const writeQuota = "Requested MaxWriteRequestUnits for OnDemandThroughput for table exceeds " +
	"TableMaxWriteCapacityUnits"

func TestTableLookupRetryClassifications(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{
		{"Subscriber limit exceeded:", true},
		{"prefix Subscriber limit exceeded: suffix", true},
		{readQuota, false}, {writeQuota, false},
		{"prefix " + readQuota + " suffix", false},
		{"prefix " + writeQuota + " suffix", false},
		{readQuota + " Subscriber limit exceeded:", false},
		{"Subscriber limit exceeded: " + writeQuota, false},
		{"subscriber limit exceeded:", false}, {"other", false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			base := aws.NopRetryer{}
			r := tableLookupRetryer{Retryer: base}
			typed := &types.LimitExceededException{Message: aws.String(tc.message)}
			require.Equal(t, tc.want, r.IsErrorRetryable(typed))
			require.Equal(t, tc.want, r.IsErrorRetryable(fmt.Errorf("wrapped: %w", typed)))
		})
	}
	for _, err := range []error{
		&smithy.GenericAPIError{Code: "LimitExceededException", Message: "Subscriber limit exceeded:"},
		&types.ResourceNotFoundException{Message: aws.String("Subscriber limit exceeded:")},
	} {
		r := tableLookupRetryer{Retryer: aws.NopRetryer{}}
		require.False(t, r.IsErrorRetryable(err))
	}
	base := retry.NewStandard()
	r := tableLookupRetryer{Retryer: base}
	for _, err := range []error{
		&types.LimitExceededException{Message: aws.String("ordinary")},
		&smithy.GenericAPIError{Code: "ThrottlingException", Message: "busy"},
	} {
		require.Equal(t, base.IsErrorRetryable(err), r.IsErrorRetryable(err))
	}
}

func lookupCredentials(t *testing.T) {
	t.Helper()
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_SESSION_TOKEN", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
}

func TestTableLookupHTTPRetryBudget(t *testing.T) {
	lookupCredentials(t)
	for _, tc := range []struct {
		message, code string
		attempts      int
	}{
		{"Subscriber limit exceeded: busy", "LimitExceededException", 2},
		{readQuota, "LimitExceededException", 1},
		{writeQuota, "LimitExceededException", 1},
		{"prefix " + readQuota + " suffix", "LimitExceededException", 1},
		{"prefix " + writeQuota + " suffix", "LimitExceededException", 1},
		{"Subscriber limit exceeded: " + readQuota, "LimitExceededException", 1},
		{"subscriber limit exceeded: busy", "LimitExceededException", 2},
		{"Subscriber limit exceeded: busy", "ResourceNotFoundException", 1},
	} {
		t.Run(tc.message+tc.code, func(t *testing.T) {
			calls := []string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Header.Get("X-Amz-Target"))
				w.Header().Set("Content-Type", "application/x-amz-json-1.0")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"__type": tc.code, "message": tc.message,
				})
			}))
			defer server.Close()
			client, err := newClient(t.Context(), &awsCfg{
				Region: aws.String("us-east-1"), EndpointURL: aws.String(server.URL),
				MaxAttempts: aws.Int64(2),
			}, func(options *db.Options) {
				options.Retryer = tableLookupRetryer{Retryer: options.Retryer}
			})
			require.NoError(t, err)
			// CreateBackup models LimitExceededException; the four reads return a generic error.
			_, err = client.CreateBackup(t.Context(), &db.CreateBackupInput{
				TableName: aws.String("selector"), BackupName: aws.String("backup"),
			})
			require.Error(t, err)
			var apiErr smithy.APIError
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, tc.code, apiErr.ErrorCode())
			require.Equal(t, tc.message, apiErr.ErrorMessage())
			want := []string{}
			for range tc.attempts {
				want = append(want, "DynamoDB_20120810.CreateBackup")
			}
			require.Equal(t, want, calls)
		})
	}
}

func TestTableLookupHTTPGenericLimitDelegates(t *testing.T) {
	lookupCredentials(t)
	calls := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Header.Get("X-Amz-Target"))
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"__type": "LimitExceededException", "message": readQuota,
		})
	}))
	defer server.Close()
	_, err := (&TableDataSource{Name: "selector"}).Read(t.Context(), &awsCfg{
		Region: aws.String("us-east-1"), EndpointURL: aws.String(server.URL), MaxAttempts: aws.Int64(2),
	})
	var generic *smithy.GenericAPIError
	require.ErrorAs(t, err, &generic)
	require.Equal(t, readQuota, generic.Message)
	require.Equal(t, []string{
		"DynamoDB_20120810.DescribeTable", "DynamoDB_20120810.DescribeTable",
	}, calls)
}

func TestTableLookupHTTPCancellation(t *testing.T) {
	lookupCredentials(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Header.Get("X-Amz-Target"))
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"__type":"LimitExceededException",` +
			`"message":"Subscriber limit exceeded: busy"}`))
		cancel()
	}))
	defer server.Close()
	_, err := (&TableDataSource{Name: "selector"}).Read(ctx, &awsCfg{
		Region: aws.String("us-east-1"), EndpointURL: aws.String(server.URL), MaxAttempts: aws.Int64(5),
	})
	require.True(t, errors.Is(err, context.Canceled), "%v", err)
	require.Equal(t, []string{"DynamoDB_20120810.DescribeTable"}, calls)
}
