package secretsmanager

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestSecretRotationExtractedRules(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t).Resources["secret-rotation"]
	require.NotNil(t, schema)
	for _, field := range []string{"secret-id", "rotation-rules"} {
		values := map[string]any{"secret-id": "", "rotation-rules": map[string]any{
			"automatically-after-days": int64(1)}}
		values[field] = nil
		failures := testutil.CheckConstraints(t, schema, values)
		require.Contains(t, strings.Join(failures, "\n"), field+" is required")
	}
	require.Empty(t, testutil.CheckConstraints(t, schema,
		map[string]any{"secret-id": "", "rotation-rules": map[string]any{
			"automatically-after-days": int64(1)}}))
}
