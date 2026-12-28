package s3

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/cloudboss/unobin/pkg/runtime"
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

func TestBucketEmptyAllPaginationDecodesKeyMarker(t *testing.T) {
	var keyMarkers []string
	var versionMarkers []string
	client := s3ClientFromConfig(aws.Config{
		Region:      "us-west-2",
		Credentials: aws.AnonymousCredentials{},
		HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPost {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/xml"}},
					Body:       io.NopCloser(strings.NewReader("<DeleteResult/>")),
				}, nil
			}
			q := req.URL.Query()
			require.Equal(t, "url", q.Get("encoding-type"))
			keyMarkers = append(keyMarkers, q.Get("key-marker"))
			versionMarkers = append(versionMarkers, q.Get("version-id-marker"))
			body := "<ListVersionsResult><IsTruncated>false</IsTruncated></ListVersionsResult>"
			if len(keyMarkers) == 1 {
				body = "<ListVersionsResult><IsTruncated>true</IsTruncated>" +
					"<EncodingType>url</EncodingType>" +
					"<NextKeyMarker>logs%2Ffile%20a</NextKeyMarker>" +
					"<NextVersionIdMarker>v1</NextVersionIdMarker>" +
					"<Version><Key>logs%2Ffile%20a</Key><VersionId>v1</VersionId></Version>" +
					"</ListVersionsResult>"
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/xml"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	})

	require.NoError(t, bucketEmptyAll(t.Context(), client, "assets"))
	assert.Equal(t, []string{"", "logs/file a"}, keyMarkers)
	assert.Equal(t, []string{"", "v1"}, versionMarkers)
}

func TestBucketDeleteObjectsLockSafety(t *testing.T) {
	t.Run("policy denial does not mutate legal hold", func(t *testing.T) {
		var holdPuts []string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method {
				case http.MethodPost:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<DeleteResult><Error><Key>invoice</Key><VersionId>v1</VersionId>" +
								"<Code>AccessDenied</Code><Message>denied by policy</Message>" +
								"</Error></DeleteResult>",
						)),
					}, nil
				case http.MethodGet:
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Body: io.NopCloser(strings.NewReader(
							"<Error><Code>NoSuchObjectLockConfiguration</Code></Error>",
						)),
					}, nil
				case http.MethodPut:
					b, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					holdPuts = append(holdPuts, string(b))
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})

		err := bucketDeleteObjects(t.Context(), client, "assets", []s3types.ObjectIdentifier{
			{Key: new("invoice"), VersionId: new("v1")},
		})
		require.ErrorContains(t, err, "AccessDenied")
		assert.Empty(t, holdPuts)
	})

	t.Run("compliance retention preserves legal hold", func(t *testing.T) {
		var holdPuts []string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<DeleteResult><Error><Key>audit</Key><VersionId>v1</VersionId>" +
								"<Code>AccessDenied</Code><Message>Access Denied</Message>" +
								"</Error></DeleteResult>",
						)),
					}, nil
				case req.Method == http.MethodGet && req.URL.Query().Has("retention"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<Retention><Mode>COMPLIANCE</Mode>" +
								"<RetainUntilDate>2099-01-01T00:00:00Z</RetainUntilDate></Retention>",
						)),
					}, nil
				case req.Method == http.MethodPut:
					b, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					holdPuts = append(holdPuts, string(b))
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})

		err := bucketDeleteObjects(t.Context(), client, "assets", []s3types.ObjectIdentifier{
			{Key: new("audit"), VersionId: new("v1")},
		})
		require.ErrorContains(t, err, "compliance retention")
		assert.Empty(t, holdPuts)
	})

	t.Run("governance only skips legal hold put", func(t *testing.T) {
		var holdPuts []string
		var bypassHeader string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<DeleteResult><Error><Key>gov</Key><VersionId>v1</VersionId>" +
								"<Code>AccessDenied</Code><Message>Access Denied</Message>" +
								"</Error></DeleteResult>",
						)),
					}, nil
				case req.Method == http.MethodGet && req.URL.Query().Has("retention"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<Retention><Mode>GOVERNANCE</Mode>" +
								"<RetainUntilDate>2099-01-01T00:00:00Z</RetainUntilDate></Retention>",
						)),
					}, nil
				case req.Method == http.MethodGet && req.URL.Query().Has("legal-hold"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<LegalHold><Status>OFF</Status></LegalHold>",
						)),
					}, nil
				case req.Method == http.MethodPut:
					b, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					holdPuts = append(holdPuts, string(b))
				case req.Method == http.MethodDelete:
					bypassHeader = req.Header.Get("x-amz-bypass-governance-retention")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})

		err := bucketDeleteObjects(t.Context(), client, "assets", []s3types.ObjectIdentifier{
			{Key: new("gov"), VersionId: new("v1")},
		})
		require.NoError(t, err)
		assert.Empty(t, holdPuts)
		assert.Equal(t, "true", bypassHeader)
	})

	t.Run("restores legal hold when delete still fails", func(t *testing.T) {
		var holdStatuses []string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodPost:
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<DeleteResult><Error><Key>held</Key><VersionId>v1</VersionId>" +
								"<Code>AccessDenied</Code><Message>Access Denied</Message>" +
								"</Error></DeleteResult>",
						)),
					}, nil
				case req.Method == http.MethodGet && req.URL.Query().Has("legal-hold"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<LegalHold><Status>ON</Status></LegalHold>",
						)),
					}, nil
				case req.Method == http.MethodPut && req.URL.Query().Has("legal-hold"):
					b, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					holdStatuses = append(holdStatuses, string(b))
				case req.Method == http.MethodDelete:
					return &http.Response{
						StatusCode: http.StatusForbidden,
						Body: io.NopCloser(strings.NewReader(
							"<Error><Code>AccessDenied</Code></Error>",
						)),
					}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})

		err := bucketDeleteObjects(t.Context(), client, "assets", []s3types.ObjectIdentifier{
			{Key: new("held"), VersionId: new("v1")},
		})
		require.ErrorContains(t, err, "AccessDenied")
		require.Len(t, holdStatuses, 2)
		assert.Contains(t, holdStatuses[0], "<Status>OFF</Status>")
		assert.Contains(t, holdStatuses[1], "<Status>ON</Status>")
	})
}

func TestBucketCreateCleansUpOnFailure(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_CONFIG_FILE", "/dev/null")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/dev/null")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	for _, region := range []string{"us-east-1", "us-west-2"} {
		t.Run(region, func(t *testing.T) {
			var exists atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodHead:
					if !exists.Load() {
						w.WriteHeader(http.StatusNotFound)
					}
				case http.MethodDelete:
					exists.Store(false)
				case http.MethodPut:
					if r.URL.Query().Has("versioning") {
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, "<Error><Code>AccessDenied</Code></Error>")
						return
					}
					if exists.Load() {
						w.WriteHeader(http.StatusConflict)
						_, _ = io.WriteString(w, "<Error><Code>BucketAlreadyOwnedByYou</Code></Error>")
						return
					}
					exists.Store(true)
				}
			}))
			t.Cleanup(srv.Close)

			cfg := &awsCfg{
				Region:      new(region),
				EndpointURL: &srv.URL,
				MaxAttempts: new(int64(1)),
			}
			r := &BucketResource{
				Bucket:     "assets",
				Versioning: &BucketVersioning{Status: "Enabled"},
			}
			out, err := r.Create(t.Context(), cfg)
			require.Nil(t, out)
			require.ErrorContains(t, err, "AccessDenied")
			assert.False(t, exists.Load())

			r.Versioning = nil
			out, err = r.Create(t.Context(), cfg)
			require.NoError(t, err)
			require.NotNil(t, out)
		})
	}
}

func TestBucketCreateOwnershipAndConfig(t *testing.T) {
	t.Run("sends object ownership header on CreateBucket", func(t *testing.T) {
		var ownership string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				ownership = req.Header.Get("x-amz-object-ownership")
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})
		r := &BucketResource{
			Bucket:            "assets",
			OwnershipControls: &BucketOwnershipControls{ObjectOwnership: "BucketOwnerEnforced"},
		}
		_, err := r.create(t.Context(), client, "us-west-2")
		require.NoError(t, err)
		assert.Equal(t, "BucketOwnerEnforced", ownership)
	})

	t.Run("does not drop LocationConstraint on standard AWS MalformedXML", func(t *testing.T) {
		var attempts int
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Body: io.NopCloser(strings.NewReader(
						"<Error><Code>MalformedXML</Code><Message>bad xml</Message></Error>",
					)),
				}, nil
			}),
		})
		r := &BucketResource{Bucket: "assets"}
		_, err := r.create(t.Context(), client, "us-west-2")
		require.ErrorContains(t, err, "MalformedXML")
		assert.Equal(t, 1, attempts)
	})
}

func TestBucketReadUsesBucketRegionForARN(t *testing.T) {
	client := s3ClientFromConfig(aws.Config{
		Region:      "us-east-1",
		Credentials: aws.AnonymousCredentials{},
		HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"X-Amz-Bucket-Region": {"us-gov-west-1"}},
				Body:       http.NoBody,
			}, nil
		}),
	})
	r := &BucketResource{Bucket: "assets"}
	out, err := r.read(t.Context(), client, "us-east-1")
	require.NoError(t, err)
	assert.Equal(t, "arn:aws-us-gov:s3:::assets", out.Arn)
	assert.Equal(t, "us-gov-west-1", out.BucketRegion)
}

func TestBucketVersioningLockAndMFA(t *testing.T) {
	t.Run("removing versioning on locked bucket does not suspend", func(t *testing.T) {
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
		desired := &BucketResource{Bucket: "assets", ObjectLockEnabled: new(true)}
		prior := *desired
		prior.Versioning = &BucketVersioning{Status: "Enabled"}
		require.NoError(t, desired.reconcile(t.Context(), client, &prior))
		assert.Empty(t, body)
	})

	t.Run("mfa-delete without mfa fails before request", func(t *testing.T) {
		var sent bool
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				sent = true
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})
		v := &BucketVersioning{Status: "Enabled", MfaDelete: new("Enabled")}
		err := reconcileVersioning(t.Context(), client, "assets", v, nil)
		require.ErrorContains(t, err, "mfa")
		assert.False(t, sent)
	})

	t.Run("mfa-delete with mfa sends header", func(t *testing.T) {
		var header string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-west-2",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				header = req.Header.Get("x-amz-mfa")
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})
		v := &BucketVersioning{
			Status:    "Enabled",
			MfaDelete: new("Enabled"),
			Mfa:       new("arn:aws:iam::123456789012:mfa/root 123456"),
		}
		require.NoError(t, reconcileVersioning(t.Context(), client, "assets", v, nil))
		assert.Equal(t, "arn:aws:iam::123456789012:mfa/root 123456", header)
	})
}

func TestBucketLifecycleWholeBucketFilter(t *testing.T) {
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
	cfg := &BucketLifecycle{Rules: []BucketLifecycleRule{{
		ID:         "expire",
		Status:     "Enabled",
		Expiration: &BucketLifecycleExpiration{Days: new(int64(30))},
	}}}
	require.NoError(t, reconcileLifecycle(t.Context(), client, "assets", cfg, nil))
	assert.Contains(t, body, "<Filter></Filter>")
}

func TestBucketLoggingEmptyFormatRejected(t *testing.T) {
	var sent bool
	client := s3ClientFromConfig(aws.Config{
		Region:      "us-west-2",
		Credentials: aws.AnonymousCredentials{},
		HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
			sent = true
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}),
	})
	logging := &BucketLogging{
		TargetBucket: "logs",
		TargetObjectKeyFormat: &BucketLoggingTargetObjectKeyFormat{
			SimplePrefix: new(false),
		},
	}
	err := reconcileLogging(t.Context(), client, "assets", logging, nil)
	require.ErrorContains(t, err, "simple-prefix")
	assert.False(t, sent)
}

func TestBucketInt32Bounds(t *testing.T) {
	overflow := int64(1<<32 + 1)
	zero := int64(0)
	neg := int64(-1)
	cases := map[string]BucketResource{
		"lifecycle expiration overflow": {
			Lifecycle: &BucketLifecycle{Rules: []BucketLifecycleRule{{
				ID: "r", Status: "Enabled",
				Expiration: &BucketLifecycleExpiration{Days: &overflow},
			}}},
		},
		"lifecycle expiration zero": {
			Lifecycle: &BucketLifecycle{Rules: []BucketLifecycleRule{{
				ID: "r", Status: "Enabled",
				Expiration: &BucketLifecycleExpiration{Days: &zero},
			}}},
		},
		"lifecycle transition overflow": {
			Lifecycle: &BucketLifecycle{Rules: []BucketLifecycleRule{{
				ID: "r", Status: "Enabled",
				Transitions: &[]BucketLifecycleTransition{{
					StorageClass: "GLACIER", Days: &overflow,
				}},
			}}},
		},
		"lifecycle noncurrent expiration overflow": {
			Lifecycle: &BucketLifecycle{Rules: []BucketLifecycleRule{{
				ID: "r", Status: "Enabled",
				NoncurrentVersionExpiration: &BucketLifecycleNCExpiration{
					NoncurrentDays: &overflow,
				},
			}}},
		},
		"lifecycle noncurrent transition overflow": {
			Lifecycle: &BucketLifecycle{Rules: []BucketLifecycleRule{{
				ID: "r", Status: "Enabled",
				NoncurrentVersionTransitions: &[]BucketLifecycleNCTransition{{
					StorageClass: "GLACIER", NoncurrentDays: &overflow,
				}},
			}}},
		},
		"lifecycle abort upload overflow": {
			Lifecycle: &BucketLifecycle{Rules: []BucketLifecycleRule{{
				ID: "r", Status: "Enabled",
				AbortIncompleteMultipartUpload: &BucketLifecycleAbortUpload{
					DaysAfterInitiation: &overflow,
				},
			}}},
		},
		"object lock days overflow": {
			ObjectLockEnabled: new(true),
			ObjectLock: &BucketObjectLock{
				Rule: BucketObjectLockRule{
					DefaultRetention: BucketObjectLockDefaultRetention{
						Mode: "COMPLIANCE", Days: &overflow,
					},
				},
			},
		},
		"object lock years overflow": {
			ObjectLockEnabled: new(true),
			ObjectLock: &BucketObjectLock{
				Rule: BucketObjectLockRule{
					DefaultRetention: BucketObjectLockDefaultRetention{
						Mode: "COMPLIANCE", Years: &overflow,
					},
				},
			},
		},
		"cors max-age negative": {
			Cors: &BucketCors{Rules: []BucketCorsRule{{
				AllowedMethods: []string{"GET"},
				AllowedOrigins: []string{"*"},
				MaxAgeSeconds:  &neg,
			}}},
		},
	}

	for name, r := range cases {
		t.Run(name, func(t *testing.T) {
			var sent bool
			client := s3ClientFromConfig(aws.Config{
				Region:      "us-west-2",
				Credentials: aws.AnonymousCredentials{},
				HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
					sent = true
					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}),
			})
			r.Bucket = "assets"
			err := r.reconcile(t.Context(), client, nil)
			require.Error(t, err)
			assert.False(t, sent)
		})
	}
}

func TestBucketManagedConfigDrift(t *testing.T) {
	t.Run("read observes public access block present and missing", func(t *testing.T) {
		var present atomic.Bool
		present.Store(true)
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-east-1",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodHead {
					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}
				if req.URL.Query().Has("publicAccessBlock") {
					if !present.Load() {
						return &http.Response{
							StatusCode: http.StatusNotFound,
							Body: io.NopCloser(strings.NewReader(
								"<Error><Code>NoSuchPublicAccessBlockConfiguration</Code></Error>",
							)),
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(
							"<PublicAccessBlockConfiguration>" +
								"<BlockPublicAcls>true</BlockPublicAcls>" +
								"<BlockPublicPolicy>true</BlockPublicPolicy>" +
								"<IgnorePublicAcls>true</IgnorePublicAcls>" +
								"<RestrictPublicBuckets>true</RestrictPublicBuckets>" +
								"</PublicAccessBlockConfiguration>",
						)),
					}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})

		r := &BucketResource{
			Bucket: "assets",
			PublicAccessBlock: &BucketPublicAccessBlock{
				BlockPublicAcls:       new(true),
				BlockPublicPolicy:     new(true),
				IgnorePublicAcls:      new(true),
				RestrictPublicBuckets: new(true),
			},
		}
		out1, err := r.read(t.Context(), client, "us-east-1")
		require.NoError(t, err)
		assert.Equal(t, &BucketObservedPublicAccessBlock{
			BlockPublicAcls:       true,
			BlockPublicPolicy:     true,
			IgnorePublicAcls:      true,
			RestrictPublicBuckets: true,
		}, out1.ObservedPublicAccessBlock)

		present.Store(false)
		out2, err := r.read(t.Context(), client, "us-east-1")
		require.NoError(t, err)
		assert.Nil(t, out2.ObservedPublicAccessBlock)
	})

	t.Run("reconcile repairs drifted public access block and versioning", func(t *testing.T) {
		var calls []string
		client := s3ClientFromConfig(aws.Config{
			Region:      "us-east-1",
			Credentials: aws.AnonymousCredentials{},
			HTTPClient: smithyhttp.ClientDoFunc(func(req *http.Request) (*http.Response, error) {
				calls = append(calls, req.Method+" "+req.URL.RawQuery)
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		})
		r := &BucketResource{
			Bucket:     "assets",
			Versioning: &BucketVersioning{Status: "Enabled"},
			PublicAccessBlock: &BucketPublicAccessBlock{
				BlockPublicAcls:       new(true),
				BlockPublicPolicy:     new(true),
				IgnorePublicAcls:      new(true),
				RestrictPublicBuckets: new(true),
			},
		}
		prior := *r
		observed := &BucketResourceOutput{
			ObservedVersioning: &BucketObservedVersioning{Status: "Suspended"},
		}
		require.NoError(t, r.reconcileObserved(t.Context(), client, &prior, observed))
		assert.Equal(t, []string{"PUT versioning=", "PUT publicAccessBlock="}, calls)
	})
}

func TestBucketMigrate(t *testing.T) {
	r := &BucketResource{}
	state := runtime.MigrationState{
		Inputs: map[string]any{"bucket": "assets"},
		Outputs: map[string]any{
			"arn":                         "arn:aws:s3:::assets",
			"bucket-region":               "us-east-1",
			"bucket-domain-name":          "assets.s3.amazonaws.com",
			"bucket-regional-domain-name": "assets.s3.us-east-1.amazonaws.com",
		},
	}
	got, err := r.Migrate(1, state)
	require.NoError(t, err)
	assert.Equal(t, state, got)

	_, err = r.Migrate(99, state)
	require.ErrorContains(t, err, "unsupported bucket schema version 99")
}
