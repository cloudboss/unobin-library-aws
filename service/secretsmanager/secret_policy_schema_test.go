package secretsmanager

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestSecretPolicyExtractedNullRules(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t).Resources["secret-policy"]
	for _, field := range []string{"secret-arn", "policy"} {
		values := map[string]any{"secret-arn": "", "policy": ""}
		values[field] = nil
		failures := testutil.CheckConstraints(t, schema, values)
		require.Contains(t, strings.Join(failures, "\n"), field+" is required")
	}
	require.Empty(t, testutil.CheckConstraints(t, schema,
		map[string]any{"secret-arn": "", "policy": ""}))
}
