package s3

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateBucketNamespace(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bucket    string
		namespace *string
		header    []string
	}{
		{"omitted", "assets", nil, nil},
		{"global", "assets", new("global"), []string{"global"}},
		{"account-regional", "assets-111122223333-us-west-2-an",
			new("account-regional"), []string{"account-regional"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const region = "us-west-2"
			r := BucketResource{Bucket: tc.bucket, BucketNamespace: tc.namespace}
			var request *http.Request
			client := s3ClientFromConfig(aws.Config{
				Region:      region,
				Credentials: aws.AnonymousCredentials{},
				HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
					request = req
					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}),
			})
			_, err := r.create(t.Context(), client, region)
			require.NoError(t, err)
			require.NotNil(t, request)
			assert.Equal(t, tc.bucket+".s3."+region+".amazonaws.com", request.URL.Host)
			assert.Equal(t, tc.header, request.Header.Values("X-Amz-Bucket-Namespace"))
		})
	}
}

// TestBucketDomainNames checks that a bucket's global and regional domain names
// carry the DNS suffix the S3 endpoint resolver reports for the region's
// partition, so they follow the bucket into the China and GovCloud partitions
// rather than assuming amazonaws.com. The suffix is the resolver's, not a table
// the library keeps, so a new partition arrives with an SDK update.
func TestBucketDomainNames(t *testing.T) {
	cases := []struct {
		region   string
		domain   string
		regional string
	}{
		{"us-east-1", "b.s3.amazonaws.com", "b.s3.us-east-1.amazonaws.com"},
		{"us-east-2", "b.s3.amazonaws.com", "b.s3.us-east-2.amazonaws.com"},
		{"us-west-2", "b.s3.amazonaws.com", "b.s3.us-west-2.amazonaws.com"},
		{"eu-central-1", "b.s3.amazonaws.com", "b.s3.eu-central-1.amazonaws.com"},
		{"ap-southeast-2", "b.s3.amazonaws.com", "b.s3.ap-southeast-2.amazonaws.com"},
		{"cn-north-1", "b.s3.amazonaws.com.cn", "b.s3.cn-north-1.amazonaws.com.cn"},
		{"cn-northwest-1", "b.s3.amazonaws.com.cn", "b.s3.cn-northwest-1.amazonaws.com.cn"},
		{"us-gov-west-1", "b.s3.amazonaws.com", "b.s3.us-gov-west-1.amazonaws.com"},
		{"us-gov-east-1", "b.s3.amazonaws.com", "b.s3.us-gov-east-1.amazonaws.com"},
	}
	for _, c := range cases {
		t.Run(c.region, func(t *testing.T) {
			domain, regional, err := bucketDomainNames(context.Background(), "b", c.region)
			require.NoError(t, err)
			assert.Equal(t, c.domain, domain)
			assert.Equal(t, c.regional, regional)
		})
	}
}

func TestReconcileObjectLockInPlace(t *testing.T) {
	t.Run("enable on existing bucket", func(t *testing.T) {
		var calls []string
		var bodies []string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				calls = append(calls, req.Method+" "+req.URL.RawQuery)
				b, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				bodies = append(bodies, string(b))
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})
		prior := &BucketResource{Bucket: "assets"}
		desired := &BucketResource{Bucket: "assets", ObjectLockEnabled: new(true)}
		require.NoError(t, desired.reconcile(t.Context(), client, prior))
		require.Equal(t, []string{"PUT versioning=", "PUT object-lock="}, calls)
		assert.Contains(t, bodies[0], "<Status>Enabled</Status>")
		assert.Contains(t, bodies[1], "<ObjectLockEnabled>Enabled</ObjectLockEnabled>")
		assert.NotContains(t, bodies[1], "<Rule>")
	})

	t.Run("remove default retention rule", func(t *testing.T) {
		var body string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				b, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				body = string(b)
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})
		prior := &BucketResource{
			Bucket:            "assets",
			ObjectLockEnabled: new(true),
			ObjectLock: &BucketObjectLock{
				Rule: BucketObjectLockRule{
					DefaultRetention: BucketObjectLockDefaultRetention{
						Mode: "GOVERNANCE",
						Days: new(int64(7)),
					},
				},
			},
		}
		desired := &BucketResource{Bucket: "assets", ObjectLockEnabled: new(true)}
		require.NoError(t, desired.reconcile(t.Context(), client, prior))
		assert.Contains(t, body, "<ObjectLockEnabled>Enabled</ObjectLockEnabled>")
		assert.NotContains(t, body, "<Rule>")
	})
}

func TestBucketObjectLockDisabling(t *testing.T) {
	cases := []struct {
		name    string
		prior   *bool
		desired *bool
		replace bool
	}{
		{"nil to false", nil, new(false), false},
		{"false to nil", new(false), nil, false},
		{"nil to true", nil, new(true), false},
		{"false to true", new(false), new(true), false},
		{"true to true", new(true), new(true), false},
		{"true to false", new(true), new(false), true},
		{"true to nil", new(true), nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.replace, bucketObjectLockDisabling(tc.prior, tc.desired))
		})
	}
}
