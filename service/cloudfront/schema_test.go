package cloudfront

import (
	"reflect"
	"testing"

	"github.com/cloudboss/unobin/pkg/lang"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	svc "github.com/cloudboss/unobin-library-aws/internal/service/cloudfront"
	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

// TestLibraryRegistersCloudfront checks the runtime registration: each CloudFront
// construct is present in its category and dispatches to its output type.
func TestLibraryRegistersCloudfront(t *testing.T) {
	lib := Library()
	resources := map[string]reflect.Type{
		"origin-access-control":   reflect.TypeFor[*svc.OriginAccessControlResourceOutput](),
		"function":                reflect.TypeFor[*svc.FunctionResourceOutput](),
		"response-headers-policy": reflect.TypeFor[*svc.ResponseHeadersPolicyResourceOutput](),
		"distribution":            reflect.TypeFor[*svc.DistributionResourceOutput](),
	}
	for key, outputType := range resources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, lib.Resources, key)
			assert.Equal(t, outputType, lib.Resources[key].OutputType())
		})
	}

	originRequestPolicyDataOutput := reflect.TypeFor[*svc.OriginRequestPolicyDataSourceOutput]()
	dataSources := map[string]reflect.Type{
		"cache-policy":          reflect.TypeFor[*svc.CachePolicyDataSourceOutput](),
		"origin-request-policy": originRequestPolicyDataOutput,
	}
	for key, outputType := range dataSources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, lib.DataSources, key)
			assert.Equal(t, outputType, lib.DataSources[key].OutputType())
		})
	}

	actions := map[string]reflect.Type{
		"create-invalidation": reflect.TypeFor[*svc.CreateInvalidationActionOutput](),
	}
	for key, outputType := range actions {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, lib.Actions, key)
			assert.Equal(t, outputType, lib.Actions[key].OutputType())
		})
	}
}

// TestCloudfrontSchemas asserts the whole derived TypeSchema for each CloudFront
// resource: input and output field types (including the nested origin, cache
// behavior, viewer certificate, and header-config blocks), the cross-field and
// enum constraints, and the optional defaults.
func TestCloudfrontSchemas(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t)

	resources := map[string]*runtime.TypeSchema{
		"origin-access-control": {
			Inputs: map[string]typecheck.Type{
				"description":                       typecheck.TOptional(typecheck.TString()),
				"name":                              typecheck.TString(),
				"origin-access-control-origin-type": typecheck.TString(),
				"signing-behavior":                  typecheck.TString(),
				"signing-protocol":                  typecheck.TString(),
			},
			Outputs: map[string]typecheck.Type{
				"etag": typecheck.TString(),
				"id":   typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "predicate",
					When: "true",
					Require: "(input.origin-access-control-origin-type == 's3' || " +
						"input.origin-access-control-origin-type == 'mediastore' || " +
						"input.origin-access-control-origin-type == 'mediapackagev2' || " +
						"input.origin-access-control-origin-type == 'lambda')",
					Message: "origin-access-control-origin-type must be one of " +
						"s3, mediastore, mediapackagev2, lambda",
				},
				{
					Kind: "predicate",
					When: "true",
					Require: "(input.signing-behavior == 'never' || " +
						"input.signing-behavior == 'always' || " +
						"input.signing-behavior == 'no-override')",
					Message: "signing-behavior must be one of never, always, no-override",
				},
				{
					Kind:    "predicate",
					When:    "true",
					Require: "(input.signing-protocol == 'sigv4')",
					Message: "signing-protocol must be sigv4",
				},
			},
		},

		"function": {
			Inputs: map[string]typecheck.Type{
				"code-content":                 typecheck.TOptional(typecheck.TString()),
				"code-path":                    typecheck.TOptional(typecheck.TString()),
				"comment":                      typecheck.TOptional(typecheck.TString()),
				"key-value-store-associations": typecheck.TOptional(typecheck.TList(typecheck.TString())),
				"name":                         typecheck.TString(),
				"publish":                      typecheck.TOptional(typecheck.TBoolean()),
				"runtime":                      typecheck.TString(),
			},
			Outputs: map[string]typecheck.Type{
				"arn":             typecheck.TString(),
				"etag":            typecheck.TString(),
				"live-stage-etag": typecheck.TString(),
				"status":          typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "predicate",
					When: "true",
					Require: "(input.runtime == 'cloudfront-js-1.0' || " +
						"input.runtime == 'cloudfront-js-2.0')",
					Message: "runtime must be one of cloudfront-js-1.0, cloudfront-js-2.0",
				},
				{
					Kind:   "exactly-one-of",
					Fields: []string{"input.code-content", "input.code-path"},
				},
			},
		},

		"response-headers-policy": {
			Inputs: map[string]typecheck.Type{
				"comment": typecheck.TOptional(typecheck.TString()),
				"cors-config": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "access-control-allow-credentials", Type: typecheck.TBoolean(), Optional: true},
					{Name: "access-control-allow-headers", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "items", Type: typecheck.TList(typecheck.TString())},
					})},
					{Name: "access-control-allow-methods", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "items", Type: typecheck.TList(typecheck.TString())},
					})},
					{Name: "access-control-allow-origins", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "items", Type: typecheck.TList(typecheck.TString())},
					})},
					{Name: "access-control-expose-headers", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "items", Type: typecheck.TList(typecheck.TString())},
					}), Optional: true},
					{Name: "access-control-max-age-sec", Type: typecheck.TInteger(), Optional: true},
					{Name: "origin-override", Type: typecheck.TBoolean(), Optional: true},
				})),
				"custom-headers-config": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "items", Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
						{Name: "header", Type: typecheck.TString()},
						{Name: "value", Type: typecheck.TString()},
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
					}))},
				})),
				"name": typecheck.TString(),
				"remove-headers-config": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "items", Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
						{Name: "header", Type: typecheck.TString()},
					}))},
				})),
				"security-headers-config": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "content-security-policy", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "content-security-policy", Type: typecheck.TString()},
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
					}), Optional: true},
					{Name: "content-type-options", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
					}), Optional: true},
					{Name: "frame-options", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "frame-option", Type: typecheck.TString()},
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
					}), Optional: true},
					{Name: "referrer-policy", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "referrer-policy", Type: typecheck.TString()},
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
					}), Optional: true},
					{Name: "strict-transport-security", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "access-control-max-age-sec", Type: typecheck.TInteger(), Optional: true},
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
						{Name: "include-subdomains", Type: typecheck.TBoolean(), Optional: true},
						{Name: "preload", Type: typecheck.TBoolean(), Optional: true},
					}), Optional: true},
					{Name: "xss-protection", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "protection", Type: typecheck.TBoolean(), Optional: true},
						{Name: "override", Type: typecheck.TBoolean(), Optional: true},
						{Name: "mode-block", Type: typecheck.TBoolean(), Optional: true},
						{Name: "report-uri", Type: typecheck.TString(), Optional: true},
					}), Optional: true},
				})),
				"server-timing-headers-config": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "enabled", Type: typecheck.TBoolean(), Optional: true},
					{Name: "sampling-rate", Type: typecheck.TNumber(), Optional: true},
				})),
			},
			Outputs: map[string]typecheck.Type{
				"etag": typecheck.TString(),
				"id":   typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "at-least-one-of",
					Fields: []string{
						"input.cors-config", "input.custom-headers-config",
						"input.remove-headers-config", "input.security-headers-config",
						"input.server-timing-headers-config",
					},
				},
				{
					Kind: "predicate",
					When: "(input.security-headers-config.frame-options != null)",
					Require: "(input.security-headers-config.frame-options.frame-option == 'DENY' || " +
						"input.security-headers-config.frame-options.frame-option == 'SAMEORIGIN')",
					Message: "security-headers-config frame-options frame-option " +
						"must be DENY or SAMEORIGIN",
				},
				{
					Kind: "predicate",
					When: "(input.security-headers-config.referrer-policy != null)",
					Require: "(input.security-headers-config.referrer-policy.referrer-policy == " +
						"'no-referrer' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'no-referrer-when-downgrade' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'origin' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'origin-when-cross-origin' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'same-origin' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'strict-origin' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'strict-origin-when-cross-origin' || " +
						"input.security-headers-config.referrer-policy.referrer-policy == " +
						"'unsafe-url')",
					Message: "security-headers-config referrer-policy referrer-policy must be " +
						"one of no-referrer, no-referrer-when-downgrade, origin, " +
						"origin-when-cross-origin, same-origin, strict-origin, " +
						"strict-origin-when-cross-origin, unsafe-url",
				},
				{
					Kind: "predicate",
					When: "(input.server-timing-headers-config.sampling-rate != null)",
					Require: "(input.server-timing-headers-config.sampling-rate == null || " +
						"input.server-timing-headers-config.sampling-rate >= 0.0) && " +
						"(input.server-timing-headers-config.sampling-rate == null || " +
						"input.server-timing-headers-config.sampling-rate <= 100.0)",
					Message: "server-timing-headers-config sampling-rate must be between 0 and 100",
				},
			},
		},

		"distribution": {
			Inputs: map[string]typecheck.Type{
				"aliases": typecheck.TOptional(typecheck.TList(typecheck.TString())),
				"cache-behaviors": typecheck.TOptional(typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
					{Name: "path-pattern", Type: typecheck.TString()},
					{Name: "target-origin-id", Type: typecheck.TString()},
					{Name: "viewer-protocol-policy", Type: typecheck.TString()},
					{Name: "cache-policy-id", Type: typecheck.TString()},
					{Name: "allowed-methods", Type: typecheck.TList(typecheck.TString())},
					{Name: "cached-methods", Type: typecheck.TList(typecheck.TString())},
					{Name: "compress", Type: typecheck.TBoolean(), Optional: true},
					{Name: "origin-request-policy-id", Type: typecheck.TString(), Optional: true},
					{Name: "response-headers-policy-id", Type: typecheck.TString(), Optional: true},
					{
						Name: "function-associations",
						Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
							{Name: "event-type", Type: typecheck.TString()},
							{Name: "function-arn", Type: typecheck.TString()},
						})),
					},
					{
						Name: "lambda-function-associations",
						Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
							{Name: "event-type", Type: typecheck.TString()},
							{Name: "lambda-arn", Type: typecheck.TString()},
							{Name: "include-body", Type: typecheck.TBoolean(), Optional: true},
						})),
					},
				}))),
				"comment": typecheck.TOptional(typecheck.TString()),
				"custom-error-responses": typecheck.TOptional(typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
					{Name: "error-code", Type: typecheck.TInteger(), Optional: true},
					{Name: "response-code", Type: typecheck.TString(), Optional: true},
					{Name: "response-page-path", Type: typecheck.TString(), Optional: true},
					{Name: "error-caching-min-ttl", Type: typecheck.TInteger(), Optional: true},
				}))),
				"default-cache-behavior": typecheck.TObject([]typecheck.ObjectField{
					{Name: "target-origin-id", Type: typecheck.TString()},
					{Name: "viewer-protocol-policy", Type: typecheck.TString()},
					{Name: "cache-policy-id", Type: typecheck.TString()},
					{Name: "allowed-methods", Type: typecheck.TList(typecheck.TString())},
					{Name: "cached-methods", Type: typecheck.TList(typecheck.TString())},
					{Name: "compress", Type: typecheck.TBoolean(), Optional: true},
					{Name: "origin-request-policy-id", Type: typecheck.TString(), Optional: true},
					{Name: "response-headers-policy-id", Type: typecheck.TString(), Optional: true},
					{
						Name: "function-associations",
						Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
							{Name: "event-type", Type: typecheck.TString()},
							{Name: "function-arn", Type: typecheck.TString()},
						})),
					},
					{
						Name: "lambda-function-associations",
						Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
							{Name: "event-type", Type: typecheck.TString()},
							{Name: "lambda-arn", Type: typecheck.TString()},
							{Name: "include-body", Type: typecheck.TBoolean(), Optional: true},
						})),
					},
				}),
				"default-root-object": typecheck.TOptional(typecheck.TString()),
				"enabled":             typecheck.TOptional(typecheck.TBoolean()),
				"http-version":        typecheck.TOptional(typecheck.TString()),
				"is-ipv6-enabled":     typecheck.TOptional(typecheck.TBoolean()),
				"logging": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "bucket", Type: typecheck.TString()},
					{Name: "prefix", Type: typecheck.TString(), Optional: true},
					{Name: "include-cookies", Type: typecheck.TBoolean(), Optional: true},
				})),
				"origins": typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
					{Name: "domain-name", Type: typecheck.TString()},
					{Name: "origin-id", Type: typecheck.TString()},
					{Name: "origin-path", Type: typecheck.TString(), Optional: true},
					{Name: "origin-access-control-id", Type: typecheck.TString(), Optional: true},
					{Name: "custom-headers", Type: typecheck.TList(typecheck.TObject([]typecheck.ObjectField{
						{Name: "header-name", Type: typecheck.TString()},
						{Name: "header-value", Type: typecheck.TString()},
					}))},
					{Name: "s3-origin-config", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "origin-access-identity", Type: typecheck.TString(), Optional: true},
					}), Optional: true},
					{Name: "custom-origin-config", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "http-port", Type: typecheck.TInteger(), Optional: true},
						{Name: "https-port", Type: typecheck.TInteger(), Optional: true},
						{Name: "origin-protocol-policy", Type: typecheck.TString(), Optional: true},
						{Name: "origin-ssl-protocols", Type: typecheck.TList(typecheck.TString())},
						{Name: "origin-read-timeout", Type: typecheck.TInteger(), Optional: true},
						{Name: "origin-keepalive-timeout", Type: typecheck.TInteger(), Optional: true},
					}), Optional: true},
				})),
				"price-class": typecheck.TOptional(typecheck.TString()),
				"restrictions": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "geo-restriction", Type: typecheck.TObject([]typecheck.ObjectField{
						{Name: "restriction-type", Type: typecheck.TString(), Optional: true},
						{Name: "locations", Type: typecheck.TList(typecheck.TString())},
					}), Optional: true},
				})),
				"tags": typecheck.TOptional(typecheck.TMap(typecheck.TString())),
				"viewer-certificate": typecheck.TOptional(typecheck.TObject([]typecheck.ObjectField{
					{Name: "cloudfront-default-certificate", Type: typecheck.TBoolean(), Optional: true},
					{Name: "acm-certificate-arn", Type: typecheck.TString(), Optional: true},
					{Name: "iam-certificate-id", Type: typecheck.TString(), Optional: true},
					{Name: "minimum-protocol-version", Type: typecheck.TString(), Optional: true},
					{Name: "ssl-support-method", Type: typecheck.TString(), Optional: true},
				})),
				"web-acl-id": typecheck.TOptional(typecheck.TString()),
			},
			Outputs: map[string]typecheck.Type{
				"arn":              typecheck.TString(),
				"caller-reference": typecheck.TString(),
				"domain-name":      typecheck.TString(),
				"etag":             typecheck.TString(),
				"hosted-zone-id":   typecheck.TString(),
				"id":               typecheck.TString(),
				"status":           typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "predicate",
					When: "(input.price-class != null)",
					Require: "(input.price-class == 'PriceClass_100' || " +
						"input.price-class == 'PriceClass_200' || " +
						"input.price-class == 'PriceClass_All')",
					Message: "price-class must be PriceClass_100, PriceClass_200, or PriceClass_All",
				},
				{
					Kind: "predicate",
					When: "(input.http-version != null)",
					Require: "(input.http-version == 'http1.1' || " +
						"input.http-version == 'http2' || " +
						"input.http-version == 'http2and3' || " +
						"input.http-version == 'http3')",
					Message: "http-version must be http1.1, http2, http2and3, or http3",
				},
				{
					Kind: "predicate",
					When: "(input.viewer-certificate != null)",
					Require: "(((input.viewer-certificate.cloudfront-default-certificate == true) && " +
						"(input.viewer-certificate.acm-certificate-arn == null) && " +
						"(input.viewer-certificate.iam-certificate-id == null)) || " +
						"((input.viewer-certificate.acm-certificate-arn != null) && " +
						"(input.viewer-certificate.iam-certificate-id == null) && " +
						"!(input.viewer-certificate.cloudfront-default-certificate == true)) || " +
						"((input.viewer-certificate.iam-certificate-id != null) && " +
						"(input.viewer-certificate.acm-certificate-arn == null) && " +
						"!(input.viewer-certificate.cloudfront-default-certificate == true)))",
					Message: "viewer-certificate must set exactly one of " +
						"cloudfront-default-certificate true, acm-certificate-arn, " +
						"or iam-certificate-id",
				},
				{
					Kind: "predicate",
					When: "(input.viewer-certificate.minimum-protocol-version != null)",
					Require: "(input.viewer-certificate.minimum-protocol-version == 'SSLv3' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1_2016' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1.1_2016' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1.2_2018' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1.2_2019' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1.2_2021' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1.3_2025' || " +
						"input.viewer-certificate.minimum-protocol-version == 'TLSv1.2_2025')",
					Message: "viewer-certificate minimum-protocol-version must be one of " +
						"SSLv3, TLSv1, TLSv1_2016, TLSv1.1_2016, TLSv1.2_2018, " +
						"TLSv1.2_2019, TLSv1.2_2021, TLSv1.3_2025, TLSv1.2_2025",
				},
				{
					Kind: "predicate",
					When: "(input.viewer-certificate.ssl-support-method != null)",
					Require: "(input.viewer-certificate.ssl-support-method == 'sni-only' || " +
						"input.viewer-certificate.ssl-support-method == 'vip' || " +
						"input.viewer-certificate.ssl-support-method == 'static-ip')",
					Message: "viewer-certificate ssl-support-method must be sni-only, vip, or static-ip",
				},
				{
					Kind: "predicate",
					When: "(input.restrictions.geo-restriction.restriction-type != null)",
					Require: "(input.restrictions.geo-restriction.restriction-type == 'none' || " +
						"input.restrictions.geo-restriction.restriction-type == 'whitelist' || " +
						"input.restrictions.geo-restriction.restriction-type == 'blacklist')",
					Message: "restrictions geo-restriction restriction-type must be " +
						"none, whitelist, or blacklist",
				},
				{
					Kind: "predicate",
					When: "true",
					Require: "(input.default-cache-behavior.viewer-protocol-policy == 'allow-all' || " +
						"input.default-cache-behavior.viewer-protocol-policy == 'https-only' || " +
						"input.default-cache-behavior.viewer-protocol-policy == 'redirect-to-https')",
					Message: "default-cache-behavior viewer-protocol-policy must be " +
						"allow-all, https-only, or redirect-to-https",
				},
				{
					Kind: "predicate",
					When: "true",
					Require: "(@each.value.viewer-protocol-policy == 'allow-all' || " +
						"@each.value.viewer-protocol-policy == 'https-only' || " +
						"@each.value.viewer-protocol-policy == 'redirect-to-https')",
					Message: "cache-behaviors viewer-protocol-policy must be " +
						"allow-all, https-only, or redirect-to-https",
					ForEach: "input.cache-behaviors ?? []",
				},
				{
					Kind: "at-most-one-of",
					Fields: []string{
						"input.origins[*].s3-origin-config",
						"input.origins[*].custom-origin-config",
					},
				},
				{
					Kind: "predicate",
					When: "(@each.value.custom-origin-config.origin-protocol-policy != null)",
					Require: "(@each.value.custom-origin-config.origin-protocol-policy == 'http-only' || " +
						"@each.value.custom-origin-config.origin-protocol-policy == 'https-only' || " +
						"@each.value.custom-origin-config.origin-protocol-policy == 'match-viewer')",
					Message: "custom-origin-config origin-protocol-policy must be " +
						"http-only, https-only, or match-viewer",
					ForEach: "input.origins",
				},
			},
		},
	}
	for key, want := range resources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, schema.Resources, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.Resources[key])
		})
	}

	nameItems := typecheck.TObject([]typecheck.ObjectField{
		{Name: "items", Type: typecheck.TList(typecheck.TString())},
	})
	cookiesConfig := typecheck.TObject([]typecheck.ObjectField{
		{Name: "cookie-behavior", Type: typecheck.TString()},
		{Name: "cookies", Type: nameItems, Optional: true},
	})
	headersConfig := typecheck.TObject([]typecheck.ObjectField{
		{Name: "header-behavior", Type: typecheck.TString()},
		{Name: "headers", Type: nameItems, Optional: true},
	})
	queryStringsConfig := typecheck.TObject([]typecheck.ObjectField{
		{Name: "query-string-behavior", Type: typecheck.TString()},
		{Name: "query-strings", Type: nameItems, Optional: true},
	})
	cachePolicyParameters := typecheck.TObject([]typecheck.ObjectField{
		{Name: "cookies-config", Type: cookiesConfig, Optional: true},
		{Name: "enable-accept-encoding-gzip", Type: typecheck.TBoolean()},
		{Name: "headers-config", Type: headersConfig, Optional: true},
		{Name: "query-strings-config", Type: queryStringsConfig, Optional: true},
		{Name: "enable-accept-encoding-brotli", Type: typecheck.TBoolean()},
	})

	dataSources := map[string]*runtime.TypeSchema{
		"cache-policy": {
			Inputs: map[string]typecheck.Type{
				"id":   typecheck.TOptional(typecheck.TString()),
				"name": typecheck.TOptional(typecheck.TString()),
			},
			Outputs: map[string]typecheck.Type{
				"arn":         typecheck.TString(),
				"comment":     typecheck.TString(),
				"default-ttl": typecheck.TInteger(),
				"etag":        typecheck.TString(),
				"id":          typecheck.TString(),
				"max-ttl":     typecheck.TInteger(),
				"min-ttl":     typecheck.TInteger(),
				"name":        typecheck.TString(),
				"parameters-in-cache-key-and-forwarded-to-origin": typecheck.TOptional(
					cachePolicyParameters),
			},
			Constraints: []lang.ConstraintSpec{
				{Kind: "exactly-one-of", Fields: []string{"input.id", "input.name"}},
			},
		},
		"origin-request-policy": {
			Inputs: map[string]typecheck.Type{
				"id":   typecheck.TOptional(typecheck.TString()),
				"name": typecheck.TOptional(typecheck.TString()),
			},
			Outputs: map[string]typecheck.Type{
				"arn":                  typecheck.TString(),
				"comment":              typecheck.TString(),
				"cookies-config":       typecheck.TOptional(cookiesConfig),
				"etag":                 typecheck.TString(),
				"headers-config":       typecheck.TOptional(headersConfig),
				"id":                   typecheck.TString(),
				"name":                 typecheck.TString(),
				"query-strings-config": typecheck.TOptional(queryStringsConfig),
			},
			Constraints: []lang.ConstraintSpec{
				{Kind: "exactly-one-of", Fields: []string{"input.id", "input.name"}},
			},
		},
	}
	for key, want := range dataSources {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, schema.DataSources, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.DataSources[key])
		})
	}

	actions := map[string]*runtime.TypeSchema{
		"create-invalidation": {
			Inputs: map[string]typecheck.Type{
				"caller-reference": typecheck.TOptional(typecheck.TString()),
				"distribution-id":  typecheck.TString(),
				"paths":            typecheck.TList(typecheck.TString()),
			},
			Outputs: map[string]typecheck.Type{
				"id":     typecheck.TString(),
				"status": typecheck.TString(),
			},
			Constraints: []lang.ConstraintSpec{
				{
					Kind: "predicate",
					When: "true",
					Require: "(@core.length(input.paths) >= 1) && " +
						"(@core.length(input.paths) <= 3000)",
					Message: "paths must contain between 1 and 3000 values",
				},
				{
					Kind:    "predicate",
					When:    "true",
					Require: "(@core.length(@each.value) >= 1)",
					Message: "paths values must not be empty",
					ForEach: "input.paths",
				},
				{
					Kind:    "predicate",
					When:    "(input.caller-reference != null)",
					Require: "(@core.length(input.caller-reference) <= 128)",
					Message: "caller-reference must contain at most 128 characters",
				},
			},
		},
	}
	for key, want := range actions {
		t.Run(key, func(t *testing.T) {
			require.Contains(t, schema.Actions, key)
			testutil.AssertTypeSchemaEqual(t, want, schema.Actions[key])
		})
	}
}
