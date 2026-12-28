// Package k8sapi is a minimal Kubernetes API client for the gateway, which
// needs only a few calls (service account issuer discovery) and so
// avoids linking client-go. In a pod it authenticates with the projected
// ServiceAccount token, re-read on every request because the kubelet rotates
// it.
package k8sapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const saDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// Client talks to one API server.
type Client struct {
	// Base is the API server URL, e.g. https://kubernetes.default.svc.
	Base string
	// TokenFile is read before each request; empty sends no token.
	TokenFile string
	// Namespace is the pod's namespace (from the ServiceAccount mount).
	Namespace string
	HTTP      *http.Client
}

// InCluster returns a client for the API server the pod runs in.
func InCluster() (*Client, error) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("not running in a Kubernetes pod (KUBERNETES_SERVICE_HOST is unset)")
	}
	ca, err := os.ReadFile(saDir + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("read cluster CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("cluster CA is not valid PEM")
	}
	ns, err := os.ReadFile(saDir + "/namespace")
	if err != nil {
		return nil, fmt.Errorf("read namespace: %w", err)
	}
	return &Client{
		Base:      "https://" + net.JoinHostPort(host, port),
		TokenFile: saDir + "/token",
		Namespace: strings.TrimSpace(string(ns)),
		HTTP: &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		}},
	}, nil
}

// maxResponse bounds a response. A page of the largest objects the API server
// stores (1.5 MB each) fits, if it has no more than PageSize of them.
const maxResponse = 32 << 20

// PageSize is how many objects to ask for at a time.
const PageSize = 20

// StatusError is a non-2xx response.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string { return fmt.Sprintf("kubernetes API: %d %s", e.Code, e.Message) }

// Do sends a request with a JSON body (if in is non-nil) and decodes a JSON
// response into out (if non-nil). contentType defaults to application/json.
func (c *Client) Do(ctx context.Context, method, path, contentType string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Base, "/")+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		if contentType == "" {
			contentType = "application/json"
		}
		req.Header.Set("Content-Type", contentType)
	}
	// The API server serves /openid/v1/jwks only as application/jwk-set+json.
	req.Header.Set("Accept", "application/json, application/jwk-set+json")
	if c.TokenFile != "" {
		tok, err := os.ReadFile(c.TokenFile)
		if err != nil {
			return fmt.Errorf("read service account token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req) //nolint:gosec // the API server URL comes from the pod's environment
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return fmt.Errorf("kubernetes API: read response: %w", err)
	}
	if len(b) > maxResponse {
		return fmt.Errorf("kubernetes API: the response is over %d MB", maxResponse>>20)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var st struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &st)
		if st.Message == "" {
			st.Message = strings.TrimSpace(string(b))
		}
		return &StatusError{Code: resp.StatusCode, Message: st.Message}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}
