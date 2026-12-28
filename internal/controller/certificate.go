package controller

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Where the controller keeps the certificate gateways recognize it by. The
// manifests ship the Secret empty, so that the controller needs access to
// that one only: RBAC can't limit "create" to a name.
const (
	SystemNamespace   = "writ-system"
	CertificateSecret = "writ-controller-tls" //nolint:gosec // a name, not a credential
	// TrustConfigMap has the public certificate, for the approvals site.
	TrustConfigMap = "writ-controller-ca"
	// TrustKey is the certificate's key in TrustConfigMap and in each
	// gateway's ConfigMap.
	TrustKey = "ca.crt"
)

const (
	certificateLasts = 10 * 365 * 24 * time.Hour
	// renewBefore is how long before it expires a certificate is replaced, the
	// next time the controller starts.
	renewBefore = 365 * 24 * time.Hour
)

// BundleHost is the host in the URL gateways fetch the policy from. It has to
// be an HTTPS one: over plain HTTP anyone on the network path could change
// the policy.
func BundleHost(bundleURL string) (string, error) {
	u, err := url.Parse(bundleURL)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return "", fmt.Errorf("%q has to start with https://: apply the writ-controller.yaml of this version, not only its image", bundleURL)
	}
	return u.Hostname(), nil
}

// EnsureCertificate returns the certificate to serve the policy with, and the
// PEM that gateways trust. It's the one in CertificateSecret, or a new one if
// that's empty, about to expire, or for another host. Replicas that start
// together end up with the same one.
//
// c must read from the API server, not a cache: a cache would need to list
// every Secret.
func EnsureCertificate(ctx context.Context, c client.Client, host string) (tls.Certificate, string, error) {
	var cert tls.Certificate
	var trust string
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s corev1.Secret
		if err := c.Get(ctx, types.NamespacedName{Namespace: SystemNamespace, Name: CertificateSecret}, &s); err != nil {
			return err
		}
		certPEM, keyPEM := s.Data[corev1.TLSCertKey], s.Data[corev1.TLSPrivateKeyKey]
		if len(certPEM) > 0 || len(keyPEM) > 0 {
			var err error
			if cert, err = tls.X509KeyPair(certPEM, keyPEM); err != nil {
				return fmt.Errorf("empty it to get a new certificate: %w", err)
			}
			if time.Until(cert.Leaf.NotAfter) > renewBefore && cert.Leaf.VerifyHostname(host) == nil {
				trust = string(certPEM)
				return nil
			}
		}
		certPEM, keyPEM, err := newCertificate(host)
		if err != nil {
			return err
		}
		s.Data = map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM}
		if err := c.Update(ctx, &s); err != nil {
			return err
		}
		trust = string(certPEM)
		cert, err = tls.X509KeyPair(certPEM, keyPEM)
		return err
	})
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("secret %s/%s: %w", SystemNamespace, CertificateSecret, err)
	}
	return cert, trust, nil
}

// PublishTrust writes the PEM from EnsureCertificate to TrustConfigMap.
func PublishTrust(ctx context.Context, c client.Client, trust string) error {
	// Another replica may be writing it too.
	raced := func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }
	return retry.OnError(retry.DefaultRetry, raced, func() error {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: TrustConfigMap, Namespace: SystemNamespace}}
		_, err := controllerutil.CreateOrUpdate(ctx, c, cm, func() error {
			cm.Data = map[string]string{TrustKey: trust}
			return nil
		})
		return err
	})
}

// newCertificate makes a self-signed certificate for host. It can't sign
// others, so its key is good for nothing but serving as host.
func newCertificate(host string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "writ-controller"},
		NotBefore:             now.Add(-time.Hour), // clocks differ
		NotAfter:              now.Add(certificateLasts),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}
