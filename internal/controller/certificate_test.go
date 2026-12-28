package controller_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/controller"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

const bundleHost = "writ-controller.writ-system.svc"

// certificateSecret is the Secret as the manifests ship it, plus data.
func certificateSecret(data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: controller.CertificateSecret, Namespace: controller.SystemNamespace}, Data: data}
}

func stored(t *testing.T, c client.Client) map[string][]byte {
	t.Helper()
	var s corev1.Secret
	if err := c.Get(t.Context(), types.NamespacedName{Namespace: controller.SystemNamespace, Name: controller.CertificateSecret}, &s); err != nil {
		t.Fatal(err)
	}
	return s.Data
}

func ensure(t *testing.T, c client.Client, host string) (tls.Certificate, string) {
	t.Helper()
	cert, trust, err := controller.EnsureCertificate(t.Context(), c, host)
	if err != nil {
		t.Fatal(err)
	}
	return cert, trust
}

func TestBundleHost(t *testing.T) {
	if host, err := controller.BundleHost("https://" + bundleHost + ":8181"); err != nil || host != bundleHost {
		t.Errorf("%q %v", host, err)
	}
	for _, bad := range []string{"http://" + bundleHost + ":8181", bundleHost + ":8181", "https://", ""} {
		if _, err := controller.BundleHost(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestCertificateSurvivesRestarts(t *testing.T) {
	c := newClient(t, certificateSecret(nil))
	cert, first := ensure(t, c, bundleHost)
	if cert.Leaf.IsCA || cert.Leaf.VerifyHostname(bundleHost) != nil {
		t.Errorf("certificate: CA %v, names %v", cert.Leaf.IsCA, cert.Leaf.DNSNames)
	}
	if strings.Contains(first, "PRIVATE KEY") {
		t.Error("what gateways get has the private key")
	}
	if _, again := ensure(t, c, bundleHost); again != first {
		t.Error("a restart made a new certificate, which restarts every gateway")
	}
	if _, other := ensure(t, c, "10.0.0.1"); other == first {
		t.Error("the certificate is for another host")
	}
}

func TestCertificateIsRenewed(t *testing.T) {
	for left, renewed := range map[time.Duration]bool{-time.Hour: true, 30 * 24 * time.Hour: true, 2 * 365 * 24 * time.Hour: false} {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{bundleHost},
			NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().Add(left)}
		der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		old := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		_, trust := ensure(t, newClient(t, certificateSecret(map[string][]byte{
			"tls.crt": old, "tls.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		})), bundleHost)
		if (trust != string(old)) != renewed {
			t.Errorf("%v left: renewed %v, want %v", left, !renewed, renewed)
		}
	}
}

// What it can't use, it reports. It doesn't overwrite it.
func TestUnusableCertificateSecret(t *testing.T) {
	c := newClient(t, certificateSecret(map[string][]byte{"tls.crt": []byte("something else")}))
	if _, _, err := controller.EnsureCertificate(t.Context(), c, bundleHost); err == nil {
		t.Error("no error")
	}
	if got := string(stored(t, c)["tls.crt"]); got != "something else" {
		t.Errorf("it was replaced: %q", got)
	}
	if _, _, err := controller.EnsureCertificate(t.Context(), newClient(t), bundleHost); err == nil || !strings.Contains(err.Error(), "writ-system/writ-controller-tls") {
		t.Errorf("no Secret: %v", err)
	}
}

// Two replicas that both find the Secret empty have to agree: gateways trust
// one certificate.
func TestReplicasShareACertificate(t *testing.T) {
	var other string
	raced := false
	c := interceptor.NewClient(newClient(t, certificateSecret(nil)).(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if !raced {
				raced = true
				_, other = ensure(t, c, bundleHost)
			}
			return c.Update(ctx, obj, opts...)
		},
	})
	if _, trust := ensure(t, c, bundleHost); !raced || trust != other {
		t.Errorf("raced %v; the replicas have different certificates", raced)
	}
}

func TestPublishTrust(t *testing.T) {
	c := newClient(t, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: controller.TrustConfigMap, Namespace: controller.SystemNamespace}})
	for _, trust := range []string{"first", "second"} {
		if err := controller.PublishTrust(t.Context(), c, trust); err != nil {
			t.Fatal(err)
		}
		var cm corev1.ConfigMap
		if err := c.Get(t.Context(), types.NamespacedName{Namespace: "writ-system", Name: "writ-controller-ca"}, &cm); err != nil || cm.Data["ca.crt"] != trust {
			t.Errorf("%v %v, want %s", err, cm.Data, trust)
		}
	}
}

// A gateway takes its policy from the controller, and not from a server that
// only claims to be it.
func TestGatewaysRefuseAnotherServersPolicy(t *testing.T) {
	tarball, revision, err := controller.BuildBundle(v1.WritPolicySpec{})
	if err != nil {
		t.Fatal(err)
	}
	store := &controller.BundleStore{}
	store.Set(tarball, revision)
	var requests atomic.Int32
	serve := func(cert tls.Certificate) string {
		ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			store.ServeHTTP(w, r)
		}))
		ts.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
		ts.StartTLS()
		t.Cleanup(ts.Close)
		return ts.URL
	}
	cert, trust := ensure(t, newClient(t, certificateSecret(nil)), "127.0.0.1")
	impostor, _ := ensure(t, newClient(t, certificateSecret(nil)), "127.0.0.1")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), []byte(trust), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(url string, wait time.Duration) error {
		ctx, cancel := context.WithTimeout(t.Context(), wait)
		defer cancel()
		opa, err := policy.NewOPA(ctx, []byte(strings.Replace(controller.OPAConfig(url), "/etc/writ", dir, 1)), "test")
		if err == nil {
			opa.Close(t.Context())
		}
		return err
	}
	if err := load(serve(cert), 15*time.Second); err != nil {
		t.Errorf("the controller's own policy: %v", err)
	}
	requests.Store(0)
	if err := load(serve(impostor), 3*time.Second); err == nil || requests.Load() != 0 {
		t.Errorf("a server with another certificate: error %v, %d requests", err, requests.Load())
	}
}
