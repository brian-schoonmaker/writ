package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/adminapi"
)

// adminClient calls a gateway's admin API.
type adminClient struct {
	base, token string
}

// errNoSuchEndpoint means the gateway runs without the feature asked for.
var errNoSuchEndpoint = errors.New("the gateway doesn't offer this")

// defaultAdminURL is the Render gateway's admin API in docker-compose.yml.
func defaultAdminURL() string {
	if u := os.Getenv("WRIT_ADMIN_URL"); u != "" {
		return u
	}
	return "http://localhost:9791"
}

// adminFlags adds the flags every admin API command shares. Call the result
// after parsing.
func adminFlags(fs *flag.FlagSet, defaultURL, urlHelp string) func() (*adminClient, error) {
	base := fs.String("url", defaultURL, urlHelp)
	tokenFile := fs.String("admin-token-file", defaultTokenFile(), "file holding the gateway's admin token ($WRIT_ADMIN_TOKEN_FILE); $"+adminapi.TokenEnv+" takes precedence")
	return func() (*adminClient, error) {
		c := &adminClient{base: strings.TrimRight(*base, "/"), token: strings.TrimSpace(os.Getenv(adminapi.TokenEnv))}
		if c.base == "" || c.token != "" {
			return c, nil
		}
		var err error
		if c.token, err = adminapi.ReadToken(*tokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("admin token: %w", err)
		}
		// Without a token the gateway says what it needs.
		return c, nil
	}
}

// defaultTokenFile is where make start and make gateway keep the token.
func defaultTokenFile() string {
	if f := os.Getenv("WRIT_ADMIN_TOKEN_FILE"); f != "" {
		return f
	}
	return ".writ/" + adminapi.TokenFile
}

const adminURLHelp = "gateway admin API base URL ($WRIT_ADMIN_URL)"

func (c *adminClient) get(ctx context.Context, path string, q url.Values, out any) error {
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return c.do(ctx, http.MethodGet, path, nil, out)
}

func (c *adminClient) post(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPost, path, body, out)
}

func (c *adminClient) do(ctx context.Context, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, payload) //nolint:gosec // operator-supplied admin URL
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // operator-supplied admin URL
	if err != nil {
		return fmt.Errorf("admin API: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return fmt.Errorf("admin API: %w", err)
		}
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var e struct {
		Error string `json:"error"`
	}
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		msg = e.Error
	}
	if resp.StatusCode == http.StatusNotFound && e.Error == "" {
		return errNoSuchEndpoint
	}
	return fmt.Errorf("%s (%s)", msg, resp.Status)
}

// adminTokenCmd prints an admin token file. It's for images without a shell:
// kubectl exec deploy/writ-gw-render -- writ admin-token -file /data/admin-token
func adminTokenCmd(args []string) error {
	fs := flag.NewFlagSet("admin-token", flag.ExitOnError)
	path := fs.String("file", defaultTokenFile(), "the gateway's admin token file")
	_ = fs.Parse(args)
	tok, err := adminapi.ReadToken(*path)
	if err != nil {
		return err
	}
	fmt.Println(tok)
	return nil
}
