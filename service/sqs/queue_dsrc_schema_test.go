package sqs

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestQueueLookupNativeRule(t *testing.T) {
	schema := testutil.ReadLibrarySchema(t).DataSources["queue"]
	require.Equal(t, []string{"schema: constraints[0] (predicate): queue-name is required"},
		testutil.CheckConstraints(t, schema, map[string]any{"queue-name": nil}))
	for _, name := range []string{"", " selector/unchanged ", "queue.fifo"} {
		require.Empty(t, testutil.CheckConstraints(t, schema, map[string]any{"queue-name": name}))
	}
}
