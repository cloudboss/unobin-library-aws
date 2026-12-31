package acm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	endpointARN = "arn:aws:acm:us-east-1:111122223333:acme-endpoint/abc"
	domainARN   = endpointARN + "/acme-domain-validation/def"
	bindingARN  = endpointARN + "/acme-external-account-binding/ghi"
	roleARN     = "arn:aws:iam::111122223333:role/enroll"
	missing     = `{"__type":"ResourceNotFoundException","message":"not found"}`
	denied      = `{"__type":"AccessDeniedException","message":"denied"}`
)

type acmeCall struct {
	operation string
	request   string
	response  string
}

func acmeServer(t *testing.T, calls ...acmeCall) *awsCfg {
	t.Helper()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "/dev/null")
	t.Setenv("AWS_CONFIG_FILE", "/dev/null")
	var count atomic.Int32
	t.Cleanup(func() { assert.Equal(t, len(calls), int(count.Load())) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, op, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
		i := int(count.Add(1)) - 1
		if !assert.Less(t, i, len(calls), "unexpected %s", op) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := calls[i]
		assert.Equal(t, call.operation, op)
		var input map[string]any
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&input))
		if strings.HasPrefix(op, "Create") {
			assert.NotEmpty(t, input["IdempotencyToken"])
			delete(input, "IdempotencyToken")
		}
		body, err := json.Marshal(input)
		assert.NoError(t, err)
		assert.JSONEq(t, call.request, string(body), op)
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		if strings.Contains(call.response, `"__type"`) {
			w.WriteHeader(http.StatusBadRequest)
		}
		fmt.Fprint(w, call.response)
	}))
	t.Cleanup(server.Close)
	return &awsCfg{Region: new("us-east-1"), EndpointURL: &server.URL, MaxAttempts: new(int64(1))}
}

func listTags(arn, tags string) acmeCall {
	return acmeCall{"ListTagsForResource", `{"ResourceArn":"` + arn + `"}`, `{"Tags":` + tags + `}`}
}
