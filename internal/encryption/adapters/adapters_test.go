package adapters

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalAdapterFetchKeys(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "abcdef0123456789")
	t.Setenv("ENCRYPTION_PREVIOUS_KEYS", `["0123456789abcdef","0123456789abcdefghijklmn"]`)

	keySet, err := NewLocalAdapter().FetchKeys()
	require.NoError(t, err)
	assert.Equal(t, []byte("abcdef0123456789"), keySet.CurrentKey)
	assert.Equal(t, [][]byte{
		[]byte("0123456789abcdef"),
		[]byte("0123456789abcdefghijklmn"),
	}, keySet.HistoricalKeys)
}

func TestLocalAdapterFetchKeysRejectsInvalidHistory(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "abcdef0123456789")
	t.Setenv("ENCRYPTION_PREVIOUS_KEYS", "not-json")

	_, err := NewLocalAdapter().FetchKeys()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse ENCRYPTION_PREVIOUS_KEYS")
}

func TestVaultKeySetSupportsKV2History(t *testing.T) {
	keySet, err := vaultKeySet(map[string]interface{}{
		"data": map[string]interface{}{
			"key":           "abcdef0123456789",
			"previous_keys": []interface{}{"0123456789abcdef"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, []byte("abcdef0123456789"), keySet.CurrentKey)
	assert.Equal(t, [][]byte{[]byte("0123456789abcdef")}, keySet.HistoricalKeys)
}

func TestVaultKeySetRejectsNonStringHistory(t *testing.T) {
	_, err := vaultKeySet(map[string]interface{}{
		"key":           "abcdef0123456789",
		"previous_keys": []interface{}{42},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "previous encryption key is not a string")
}

func newFakeVault(t *testing.T, loginBody string, loginStatus int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/approle/login":
			w.WriteHeader(loginStatus)
			_, _ = w.Write([]byte(loginBody))
		case "/v1/secret/data/nzovu":
			if r.Header.Get("X-Vault-Token") != "issued-token" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"data":{"key":"0123456789abcdef0123456789abcdef"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func setVaultAppRoleEnv(t *testing.T, endpoint string) {
	t.Helper()
	t.Setenv("VAULT_ADDR", "")
	t.Setenv("VAULT_TOKEN", "")
	t.Setenv("VAULT_ENDPOINT", endpoint)
	t.Setenv("VAULT_AUTH_METHOD", "APPROLE")
	t.Setenv("VAULT_APPROLE_ROLE_ID", "role")
	t.Setenv("VAULT_APPROLE_SECRET_ID", "secret")
	t.Setenv("VAULT_SECRET_PATH", "secret/data/nzovu")
}

func TestVaultAdapterAppRoleLogin(t *testing.T) {
	server := newFakeVault(t, `{"auth":{"client_token":"issued-token"}}`, http.StatusOK)
	setVaultAppRoleEnv(t, server.URL)

	keySet, err := NewVaultAdapter().FetchKeys()
	require.NoError(t, err)
	assert.Equal(t, []byte("0123456789abcdef0123456789abcdef"), keySet.CurrentKey)
}

func TestVaultAdapterRejectsLoginWithoutToken(t *testing.T) {
	for _, tt := range []struct {
		name   string
		body   string
		status int
	}{
		{name: "missing auth block", body: `{"data":{}}`, status: http.StatusOK},
		{name: "empty client token", body: `{"auth":{"client_token":""}}`, status: http.StatusOK},
		{name: "empty response", body: "", status: http.StatusNoContent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeVault(t, tt.body, tt.status)
			setVaultAppRoleEnv(t, server.URL)

			_, err := NewVaultAdapter().FetchKeys()
			require.ErrorContains(t, err, "returned no client token")
		})
	}
}

func TestVaultAdapterRequiresToken(t *testing.T) {
	server := newFakeVault(t, "", http.StatusOK)
	setVaultAppRoleEnv(t, server.URL)
	t.Setenv("VAULT_AUTH_METHOD", "TOKEN")

	_, err := NewVaultAdapter().FetchKeys()
	require.ErrorContains(t, err, "VAULT_TOKEN is required")
}

func TestVaultAdapterFallsBackToVaultAddr(t *testing.T) {
	server := newFakeVault(t, `{"auth":{"client_token":"issued-token"}}`, http.StatusOK)
	setVaultAppRoleEnv(t, "")
	t.Setenv("VAULT_ADDR", server.URL)

	keySet, err := NewVaultAdapter().FetchKeys()
	require.NoError(t, err)
	assert.NotEmpty(t, keySet.CurrentKey)
}
