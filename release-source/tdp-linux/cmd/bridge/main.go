// Command bridge provides an experimental, explicitly configured TCP bridge.
// Do not expose it to untrusted networks before the release security review.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"reflect"
	"syscall"
	"time"

	bridge "tervon-tcp-bridge"
	"tervon-tcp-bridge/jitter"
	"tervon-tcp-bridge/padding"
	"tervon-tcp-bridge/tdp"
	"tervon-tcp-bridge/telemetry"
)

var buildVersion = "dev"
var buildCommit = "unknown"

type config struct {
	TDPListen           string                      `json:"tdp_listen"`
	TDPRoutePort        uint16                      `json:"tdp_route_port"`
	RemoteAddress       string                      `json:"remote_address"`
	Mode                string                      `json:"mode"`
	Listen              string                      `json:"listen"`
	RemoteURL           string                      `json:"remote_url"`
	Service             string                      `json:"service"`
	CertFile            string                      `json:"cert_file"`
	KeyFile             string                      `json:"key_file"`
	CAFile              string                      `json:"ca_file"`
	ServerName          string                      `json:"server_name"`
	Routes              map[string][]bridge.Backend `json:"routes"`
	Authorized          map[string][]string         `json:"authorized"`
	MaxStreams          int                         `json:"max_streams"`
	MaxLocalConnections int                         `json:"max_local_connections"`
	MetricsListen       string                      `json:"metrics_listen"`
	PaddingEnabled      bool                        `json:"padding_enabled"`
	PaddingRateEnabled  bool                        `json:"padding_rate_enabled"`
	JitterEnabled       bool                        `json:"jitter_enabled"`
}

func load(path string) (config, error) {
	var c config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		if err == nil {
			return c, fmt.Errorf("multiple JSON documents")
		}
		return c, err
	}
	if c.PaddingEnabled {
		if err := padding.DefaultPolicy().Validate(); err != nil {
			return c, err
		}
	}
	if c.PaddingRateEnabled {
		if !c.PaddingEnabled {
			return c, fmt.Errorf("padding_rate_enabled requires padding_enabled")
		}
		if err := padding.DefaultRatePolicy().Validate(); err != nil {
			return c, err
		}
	}
	if c.JitterEnabled {
		if !c.PaddingRateEnabled {
			return c, fmt.Errorf("jitter_enabled requires padding_rate_enabled")
		}
		if err := jitter.DefaultPolicy().Validate(); err != nil {
			return c, err
		}
	}
	if c.TDPListen != "" {
		if _, port, err := net.SplitHostPort(c.TDPListen); c.Mode != "server" || err != nil || port == "" || c.TDPListen == c.Listen || c.TDPListen == c.MetricsListen {
			return c, fmt.Errorf("invalid additional TDP listener")
		}
	}
	if c.TDPRoutePort != 0 && c.Mode != "tdp-client" {
		return c, fmt.Errorf("tdp_route_port requires tdp-client")
	}
	if c.MetricsListen != "" {
		host, _, e := net.SplitHostPort(c.MetricsListen)
		if e != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
			return c, fmt.Errorf("metrics_listen must be a literal loopback IP:port")
		}
		if c.MetricsListen == c.Listen {
			return c, fmt.Errorf("metrics and bridge listeners must differ")
		}
	}
	if c.Listen == "" || c.CertFile == "" || c.KeyFile == "" || c.CAFile == "" {
		return c, fmt.Errorf("listen, cert_file, key_file and ca_file are required")
	}
	if c.Mode == "server" {
		if c.MaxStreams < 0 || c.Routes == nil || len(c.Authorized) == 0 {
			return c, fmt.Errorf("server requires nonnegative max_streams (0 means no session quota), routes and authorized fingerprints")
		}
		for service, backends := range c.Routes {
			if service == "" || len(backends) == 0 {
				return c, fmt.Errorf("service routes must be nonempty")
			}
			for _, backend := range backends {
				if backend.Address == "" {
					return c, fmt.Errorf("backend address must be nonempty")
				}
				if _, _, err := net.SplitHostPort(backend.Address); err != nil {
					return c, fmt.Errorf("invalid backend address for service %q: %w", service, err)
				}
			}
		}
		for fingerprint, services := range c.Authorized {
			raw, err := hex.DecodeString(fingerprint)
			if err != nil || len(raw) != sha256.Size || (len(services) == 0) != (len(c.Routes) == 0) {
				return c, fmt.Errorf("invalid authorized certificate fingerprint or empty service list")
			}
			for _, service := range services {
				if _, ok := c.Routes[service]; !ok {
					return c, fmt.Errorf("authorized service has no configured route: %q", service)
				}
			}
		}
	} else if c.Mode == "tdp-server" {
		if c.MaxStreams <= 0 || len(c.Routes) != 1 || len(c.Routes[c.Service]) != 1 || len(c.Authorized) == 0 {
			return c, fmt.Errorf("tdp-server requires a positive stream limit, one route with one backend, and an ACL")
		}
		if _, _, err := net.SplitHostPort(c.Routes[c.Service][0].Address); err != nil {
			return c, fmt.Errorf("invalid tdp-server backend address")
		}
		for fingerprint, services := range c.Authorized {
			raw, err := hex.DecodeString(fingerprint)
			if err != nil || len(raw) != sha256.Size || len(services) != 1 || services[0] != c.Service {
				return c, fmt.Errorf("invalid tdp-server ACL entry")
			}
		}
	} else if c.Mode == "tdp-client" {
		host, port, err := net.SplitHostPort(c.RemoteAddress)
		if err != nil || host == "" || port == "" || c.ServerName == "" || c.MaxLocalConnections <= 0 {
			return c, fmt.Errorf("tdp-client requires remote_address (host:port), server_name and positive max_local_connections")
		}
	} else if c.Mode == "client" {
		if c.MaxLocalConnections < 0 || c.RemoteURL == "" || c.Service == "" || c.ServerName == "" {
			return c, fmt.Errorf("client requires nonnegative max_local_connections (0 means no session quota), remote_url, service and server_name")
		}
		u, err := url.Parse(c.RemoteURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Path != "/v1/stream" && u.Path != "/v2/stream") || u.RawPath != "" || u.Opaque != "" {
			return c, fmt.Errorf("remote_url must be an HTTPS /v1/stream or /v2/stream endpoint")
		}
		if c.PaddingEnabled && u.Path != "/v2/stream" {
			return c, fmt.Errorf("padding_enabled requires /v2/stream")
		}
	} else {
		return c, fmt.Errorf("mode must be server, client, tdp-server or tdp-client")
	}
	return c, nil
}

func main() {
	path := flag.String("config", "", "JSON configuration file")
	flag.Parse()
	if *path == "" {
		log.Fatal("-config is required")
	}
	c, err := load(*path)
	if err != nil {
		log.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		log.Fatal(err)
	}
	caBytes, err := os.ReadFile(c.CAFile)
	if err != nil {
		log.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		log.Fatal("invalid CA PEM")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	metrics := telemetry.New()
	metrics.SetPaddingConfigured(c.PaddingEnabled)
	metrics.SetPaddingRateConfigured(c.PaddingRateEnabled)
	metrics.SetJitterConfigured(c.JitterEnabled)
	metrics.BuildVersion = buildVersion
	metrics.BuildCommit = buildCommit
	if c.Mode == "server" || c.Mode == "tdp-server" {
		metrics.SetMaxSessions(c.MaxStreams)
	} else {
		metrics.SetMaxSessions(c.MaxLocalConnections)
	}
	if c.MetricsListen != "" {
		metricsSrv, metricsLn, e := metrics.LocalServer(c.MetricsListen)
		if e != nil {
			log.Fatal(e)
		}
		defer metricsLn.Close()
		go func() {
			if e := metricsSrv.Serve(metricsLn); e != nil && !errors.Is(e, http.ErrServerClosed) {
				log.Printf("metrics server stopped: %v", e)
			}
		}()
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if e := metricsSrv.Shutdown(shutdownCtx); e != nil {
				_ = metricsSrv.Close()
			}
		}()
	}
	defer stop()
	if c.Mode == "tdp-client" || c.Mode == "tdp-server" {
		if err := runTDP(ctx, c, cert, pool, metrics); err != nil {
			log.Fatal(err)
		}
		return
	}
	if c.Mode == "client" {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool, ServerName: c.ServerName, Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2"}}
		cl := bridge.NewClient(tlsCfg, c.RemoteURL, c.Service)
		cl.MaxLocalConnections = c.MaxLocalConnections
		cl.Metrics = metrics
		if c.PaddingEnabled {
			p := padding.DefaultPolicy()
			cl.PaddingPolicy = &p
		}
		if c.PaddingRateEnabled {
			p := padding.DefaultRatePolicy()
			cl.RatePaddingPolicy = &p
		}
		if c.JitterEnabled {
			p := jitter.DefaultPolicy()
			cl.JitterPolicy = &p
		}
		if err := cl.ListenAndServe(ctx, c.Listen); err != nil {
			log.Fatal(err)
		}
		return
	}
	authorized := make(map[[32]byte]map[string]bool)
	for raw, services := range c.Authorized {
		b, err := hex.DecodeString(raw)
		if err != nil || len(b) != sha256.Size {
			log.Fatalf("invalid certificate SHA256 fingerprint: %q", raw)
		}
		var id [32]byte
		copy(id[:], b)
		authorized[id] = make(map[string]bool)
		for _, service := range services {
			authorized[id][service] = true
		}
	}
	policy, err := bridge.NewRuntimePolicy(c.Routes, c.Authorized)
	if err != nil {
		log.Fatal("invalid initial RuntimePolicy")
	}
	handler := &bridge.Server{Routes: c.Routes, AuthorizedServices: authorized, MaxConcurrent: c.MaxStreams, Metrics: metrics, PolicyLookup: policy.Lookup}
	// SIGHUP updates routes and ACL as one generation for NEW streams.
	// An established TCP stream retains its already dialed backend.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				fresh, e := load(*path)
				if e != nil {
					log.Print("M6_POLICY_RELOAD=FAIL invalid config")
					continue
				}
				oldStatic, newStatic := c, fresh
				oldStatic.Authorized, newStatic.Authorized = nil, nil
				oldStatic.Routes, newStatic.Routes = nil, nil
				if !reflect.DeepEqual(oldStatic, newStatic) {
					log.Print("M6_POLICY_RELOAD=FAIL non-policy configuration changed")
					continue
				}
				digest, e := policy.Replace(fresh.Routes, fresh.Authorized)
				if e != nil {
					log.Print("M6_POLICY_RELOAD=FAIL invalid routes or ACL")
					continue
				}
				log.Printf("M6_POLICY_RELOAD=PASS digest=%s", digest)
			}
		}
	}()
	if c.PaddingEnabled {
		p := padding.DefaultPolicy()
		handler.PaddingPolicy = &p
	}
	if c.PaddingRateEnabled {
		p := padding.DefaultRatePolicy()
		handler.RatePaddingPolicy = &p
	}
	if c.JitterEnabled {
		p := jitter.DefaultPolicy()
		handler.JitterPolicy = &p
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, NextProtos: []string{"h2"}}
	mux := http.NewServeMux()
	mux.Handle("/v2/status", bridgeStatusHandler(policy.AllowsStatus, metrics.ServerStatus))
	mux.Handle("/", handler)
	srv := newBridgeHTTPServer(c.Listen, mux, tlsCfg)
	errs := make(chan error, 2)
	if c.TDPListen != "" {
		tdpTLS := tlsCfg.Clone()
		tdpTLS.NextProtos = []string{tdp.PathProtocol}
		go func() { errs <- runTDPWithPolicy(ctx, c, tdpTLS, metrics, policy) }()
	}
	ln, err := net.Listen("tcp", c.Listen)
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	metrics.SetReady(true)
	defer metrics.SetReady(false)
	go func() { errs <- srv.ServeTLS(ln, "", "") }()
	select {
	case err := <-errs:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			log.Fatalf("server graceful shutdown incomplete: %v", err)
		}
	}
}

// newBridgeHTTPServer limits header parsing and idle HTTPS/2 resources.
// Do not set ReadTimeout/WriteTimeout on a TCP bridge: VPN byte streams are
// intentionally long-lived and use request contexts for cancellation.
func newBridgeHTTPServer(addr string, handler http.Handler, tlsCfg *tls.Config) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
}
