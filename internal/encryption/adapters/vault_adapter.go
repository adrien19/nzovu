package adapters

import (
	"errors"
	"fmt"
	"os"

	vaultapi "github.com/hashicorp/vault/api"
)

type VaultAdapter struct {
	authMethod    string
	vaultEndpoint string
	secretPath    string
}

func NewVaultAdapter() *VaultAdapter {
	return &VaultAdapter{
		authMethod:    os.Getenv("VAULT_AUTH_METHOD"),
		vaultEndpoint: os.Getenv("VAULT_ENDPOINT"),
		secretPath:    os.Getenv("VAULT_SECRET_PATH"),
	}
}

func (v *VaultAdapter) FetchKeys() (*KeySet, error) {
	config := vaultapi.DefaultConfig()
	if config.Error != nil {
		return nil, fmt.Errorf("read Vault client configuration: %w", config.Error)
	}
	// Leave the client default (VAULT_ADDR) in place unless VAULT_ENDPOINT is set.
	if v.vaultEndpoint != "" {
		config.Address = v.vaultEndpoint
	}

	client, err := vaultapi.NewClient(config)
	if err != nil {
		return nil, err
	}

	switch v.authMethod {
	case "TOKEN":
		token := os.Getenv("VAULT_TOKEN")
		if token == "" {
			return nil, errors.New("VAULT_TOKEN is required for Vault TOKEN authentication")
		}
		client.SetToken(token)
	case "APPROLE":
		roleID := os.Getenv("VAULT_APPROLE_ROLE_ID")
		secretID := os.Getenv("VAULT_APPROLE_SECRET_ID")
		// Use AppRole to log in
		data := map[string]interface{}{
			"role_id":   roleID,
			"secret_id": secretID,
		}
		resp, err := client.Logical().Write("auth/approle/login", data)
		if err != nil {
			return nil, fmt.Errorf("vault AppRole login: %w", err)
		}
		if resp == nil || resp.Auth == nil || resp.Auth.ClientToken == "" {
			return nil, errors.New("vault AppRole login returned no client token")
		}
		client.SetToken(resp.Auth.ClientToken)
	default:
		return nil, errors.New("unsupported auth method")
	}

	// Fetch the key from Vault
	secret, err := client.Logical().Read(v.secretPath)
	if err != nil {
		return nil, err
	}

	if secret == nil || secret.Data == nil {
		return nil, errors.New("no secret data returned")
	}

	return vaultKeySet(secret.Data)
}

func vaultKeySet(data map[string]interface{}) (*KeySet, error) {
	if nested, ok := data["data"].(map[string]interface{}); ok {
		data = nested
	}

	key, ok := data["key"].(string)
	if !ok {
		return nil, errors.New("encryption key is not present or not a string")
	}

	keySet := &KeySet{CurrentKey: []byte(key)}
	previousKeys, exists := data["previous_keys"]
	if !exists {
		return keySet, nil
	}

	switch values := previousKeys.(type) {
	case []interface{}:
		for _, value := range values {
			previousKey, ok := value.(string)
			if !ok {
				return nil, errors.New("previous encryption key is not a string")
			}
			keySet.HistoricalKeys = append(keySet.HistoricalKeys, []byte(previousKey))
		}
	case []string:
		for _, previousKey := range values {
			keySet.HistoricalKeys = append(keySet.HistoricalKeys, []byte(previousKey))
		}
	default:
		return nil, errors.New("previous encryption keys are not an array")
	}

	return keySet, nil
}

// Environment Variables:

// VAULT_ENDPOINT: The endpoint where Vault is running; defaults to VAULT_ADDR.
// VAULT_AUTH_METHOD: The authentication method ("TOKEN" or "APPROLE").
// VAULT_TOKEN: If using token authentication, this is the token.
// VAULT_APPROLE_ROLE_ID and VAULT_APPROLE_SECRET_ID: If using AppRole authentication, these are the role ID and secret ID respectively.
// VAULT_SECRET_PATH: The path in Vault where the encryption key is stored.
