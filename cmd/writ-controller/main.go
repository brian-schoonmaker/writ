// Command writ-controller runs Writ on Kubernetes: it serves the policy
// bundle built from the WritPolicy named "default", and runs a gateway for
// each MCPUpstream.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"net"
	"os"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/controller"
	"github.com/brian-schoonmaker/writ/internal/httpserve"
)

func main() {
	gatewayImage := flag.String("gateway-image", "writ:dev", "image for gateway Deployments")
	bundleURL := flag.String("bundle-url", "https://writ-controller.writ-system.svc:8181", "https URL gateways fetch the policy bundle from (this controller's bundle service)")
	bundleAddr := flag.String("bundle-listen", ":8181", "serve the policy bundle here")
	probeAddr := flag.String("health-probe-listen", ":8081", "liveness/readiness probes")
	leaderElect := flag.Bool("leader-elect", false, "enable leader election (for more than one replica)")
	keepRequests := flag.Duration("keep-access-requests", 7*24*time.Hour, "delete AccessRequests this long after they were made, once nobody is waiting on them")
	opts := zap.Options{}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	log := ctrl.Log.WithName("writ-controller")
	if *keepRequests <= 0 {
		log.Error(errors.New("-keep-access-requests must be more than 0"), "bad flag")
		os.Exit(2)
	}
	host, err := controller.BundleHost(*bundleURL)
	if err != nil {
		log.Error(err, "bad -bundle-url")
		os.Exit(2)
	}

	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		panic(err)
	}
	if err := v1.AddToScheme(scheme); err != nil {
		panic(err)
	}

	ctx := ctrl.SetupSignalHandler()
	config := ctrl.GetConfigOrDie()
	// Not the manager's client: that one reads through a cache.
	direct, err := client.New(config, client.Options{Scheme: scheme})
	if err != nil {
		log.Error(err, "create client")
		os.Exit(1)
	}
	cert, trust, err := controller.EnsureCertificate(ctx, direct, host)
	if err != nil {
		log.Error(err, "certificate for the policy bundle; does the cluster have this version's writ-controller.yaml?")
		os.Exit(1)
	}
	if err := controller.PublishTrust(ctx, direct, trust); err != nil {
		log.Error(err, "publish the certificate")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: *probeAddr,
		LeaderElection:         *leaderElect,
		LeaderElectionID:       "writ-controller.writ.dev",
	})
	if err != nil {
		log.Error(err, "create manager")
		os.Exit(1)
	}

	store := &controller.BundleStore{}
	policies := &controller.PolicyReconciler{Client: mgr.GetClient(), Store: store}
	if err := policies.SetupWithManager(mgr); err != nil {
		log.Error(err, "setup WritPolicy controller")
		os.Exit(1)
	}
	upstreams := &controller.UpstreamReconciler{Client: mgr.GetClient(), Image: *gatewayImage, BundleURL: *bundleURL, Trust: trust}
	if err := upstreams.SetupWithManager(mgr); err != nil {
		log.Error(err, "setup MCPUpstream controller")
		os.Exit(1)
	}
	if err := mgr.Add(&controller.RequestCleaner{Reader: mgr.GetAPIReader(), Client: mgr.GetClient(), Keep: *keepRequests}); err != nil {
		log.Error(err, "add AccessRequest cleanup")
		os.Exit(1)
	}
	if err := mgr.Add(bundleServer{addr: *bundleAddr, store: store, cert: cert}); err != nil {
		log.Error(err, "add bundle server")
		os.Exit(1)
	}
	_ = mgr.AddHealthzCheck("healthz", healthz.Ping)
	_ = mgr.AddReadyzCheck("readyz", healthz.Ping)

	log.Info("starting", "gatewayImage", *gatewayImage, "bundleURL", *bundleURL)
	if err := mgr.Start(ctx); err != nil {
		log.Error(err, "manager stopped")
		os.Exit(1)
	}
}

// bundleServer serves the policy bundle on every replica, not just the
// leader, so gateways can poll any of them.
type bundleServer struct {
	addr  string
	store *controller.BundleStore
	cert  tls.Certificate
}

func (b bundleServer) NeedLeaderElection() bool { return false }

func (b bundleServer) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", b.addr)
	if err != nil {
		return err
	}
	// Only gateways and the approvals site connect, and they're all this version.
	ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{b.cert}, MinVersion: tls.VersionTLS13})
	return httpserve.UntilDone(ctx, ln, b.store)
}
