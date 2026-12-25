package adminapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

// TokenEnv holds the admin token for `writ serve` and the CLI, in place of
// a token file.
const TokenEnv = "WRIT_ADMIN_TOKEN" //nolint:gosec // a variable name

// TokenFile is the file name `writ serve` keeps its admin token under.
const TokenFile = "admin-token"

const minTokenLen = 20

// ReadToken reads an admin token file.
func ReadToken(path string) (string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // operator-supplied path
	if err != nil {
		return "", err
	}
	return checkToken(strings.TrimSpace(string(b)), path)
}

func checkToken(tok, source string) (string, error) {
	if len(tok) < minTokenLen {
		return "", fmt.Errorf("the admin token in %s is too short (want at least %d characters)", source, minTokenLen)
	}
	return tok, nil
}

// ServerToken is the token a gateway's admin API demands: $WRIT_ADMIN_TOKEN,
// or the one in path, created (0600) if it doesn't exist.
//
// The variable is removed from the environment, so that an upstream started
// as a child process (-upstream-cmd) doesn't inherit it.
func ServerToken(path string) (string, error) {
	if tok := strings.TrimSpace(os.Getenv(TokenEnv)); tok != "" {
		if err := os.Unsetenv(TokenEnv); err != nil {
			return "", err
		}
		return checkToken(tok, "$"+TokenEnv)
	}
	if path == "" {
		return "", errors.New("the admin API needs a token: set $" + TokenEnv + " or pass -admin-token-file")
	}
	tok, err := ReadToken(path)
	if !errors.Is(err, os.ErrNotExist) {
		return tok, err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	tok = base64.RawURLEncoding.EncodeToString(b)
	// O_EXCL: never write through a file or link someone else put there.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // operator-supplied path
	if err != nil {
		return "", fmt.Errorf("create admin token: %w", err)
	}
	if _, err := f.WriteString(tok + "\n"); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("create admin token: %w", err)
	}
	return tok, f.Close()
}
