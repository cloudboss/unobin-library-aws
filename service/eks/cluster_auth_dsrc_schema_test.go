package eks_test

import (
	"testing"

	"github.com/cloudboss/unobin/pkg/typecheck"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudboss/unobin-library-aws/internal/testutil"
)

func TestClusterAuthSchema(t *testing.T) {
	dataSource := testutil.ReadLibrarySchema(t).DataSources["cluster-auth"]
	require.NotNil(t, dataSource)
	assert.Equal(t, map[string]typecheck.Type{
		"name": typecheck.TString(), "region": typecheck.TOptional(typecheck.TString()),
	}, dataSource.Inputs)
	assert.Equal(t, map[string]typecheck.Type{"token": typecheck.TString()}, dataSource.Outputs)
	assert.Equal(t, []string{"token"}, dataSource.SensitiveOutputs)
	assert.Empty(t, dataSource.SensitiveInputs)
	assert.Empty(t, dataSource.Defaults)
}
