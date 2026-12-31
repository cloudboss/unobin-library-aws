package acm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestACMECredentials(t *testing.T) {
	const op = "GetAcmeExternalAccountBindingCredentials"
	cfg := acmeServer(t,
		acmeCall{op, bindingID, `{"KeyId":"id","MacKey":"test-mac-key"}`},
		acmeCall{op, bindingID, `{"MacKey":"test-mac-key"}`},
		acmeCall{op, bindingID, denied},
	)
	d := ACMEExternalAccountBindingCredentialsDataSource{ACMEExternalAccountBindingARN: bindingARN}
	out, err := d.Read(t.Context(), cfg)
	require.NoError(t, err)
	assert.Equal(t, "id", out.KeyID)
	assert.Equal(t, "test-mac-key", out.MACKey)
	_, err = d.Read(t.Context(), cfg)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "test-mac-key")
	_, err = d.Read(t.Context(), cfg)
	require.ErrorContains(t, err, "AccessDeniedException")
}
