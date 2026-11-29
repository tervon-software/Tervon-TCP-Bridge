package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"strconv"
	"sync"

	bridge "tervon-tcp-bridge"
	"time"

	"tervon-tcp-bridge/tdp"
	"tervon-tcp-bridge/telemetry"

	"github.com/quic-go/quic-go"
)

const (
	tdpWindow           = 64 * 1024
	tdpHandshakeTimeout = 5 * time.Second
	tdpSessionGrace     = 20 * time.Second
)

func newTDPQUICConfig() *quic.Config {
	return &quic.Config{MaxIdleTimeout: 3 * time.Second, KeepAlivePeriod: 500 * time.Millisecond}
}

func runTDP(ctx context.Context, c config, cert tls.Certificate, ca *x509.CertPool, metrics *telemetry.Registry) error {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert},
		NextProtos: []string{tdp.PathProtocol},
	}
	if c.Mode == "tdp-client" {
		cfg.RootCAs = ca
		cfg.ServerName = c.ServerName
		return runTDPClient(ctx, c, cfg, metrics)
	}
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	cfg.ClientCAs = ca
	return runTDPServer(ctx, c, cfg, metrics)
}

func runTDPServer(ctx context.Context, c config, cfg *tls.Config, metrics *telemetry.Registry) error {
	allowed := make(map[[32]byte]bool)
	for encoded, services := range c.Authorized {
		raw, err := hex.DecodeString(encoded)
		if err != nil || len(raw) != 32 {
			return tdp.ErrRegistryConfig
		}
		for _, service := range services {
			if service == c.Service {
				allowed[[32]byte(raw)] = true
			}
		}
	}
	backend := c.Routes[c.Service][0].Address
	server := tdp.PathServer{
		Authorize: func(fingerprint [32]byte) bool { return allowed[fingerprint] },
		DialBackend: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", backend)
		},
	}
	return serveTDP(ctx, c.Listen, c.MaxStreams, cfg, metrics, server, true)
}

func runTDPWithPolicy(ctx context.Context, c config, cfg *tls.Config, metrics *telemetry.Registry, policy *bridge.RuntimePolicy) error {
	limit := c.MaxStreams
	if limit == 0 {
		limit = 128
	}
	server := tdp.PathServer{
		Authorize: policy.AllowsStatus,
		DialRoute: func(ctx context.Context, fingerprint [32]byte, port uint16) (net.Conn, error) {
			backends, ok := policy.Lookup(fingerprint, strconv.FormatUint(uint64(port), 10))
			if !ok {
				return nil, tdp.ErrPathDenied
			}
			var dialer net.Dialer
			var lastErr error
			for _, backend := range backends {
				conn, err := dialer.DialContext(ctx, "tcp", backend.Address)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
	return serveTDP(ctx, c.TDPListen, limit, cfg, metrics, server, false)
}

func serveTDP(ctx context.Context, address string, limit int, cfg *tls.Config, metrics *telemetry.Registry, server tdp.PathServer, manageReadiness bool) error {
	registry, err := tdp.NewRegistry(limit, tdpSessionGrace)
	if err != nil {
		return err
	}
	server.Registry = registry
	tcpListener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	defer tcpListener.Close()
	quicListener, err := quic.ListenAddr(tcpListener.Addr().String(), cfg, newTDPQUICConfig())
	if err != nil {
		return err
	}
	defer quicListener.Close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		_ = tcpListener.Close()
		_ = quicListener.Close()
	})
	defer stop()

	metrics.SetTDPRegistry(registry)
	if manageReadiness {
		metrics.SetReady(true)
		defer metrics.SetReady(false)
	}
	results := make(chan error, 2)
	go func() {
		results <- acceptTDP(ctx, limit, tcpListener.Accept, func(ctx context.Context, raw net.Conn) {
			defer raw.Close()
			wire := tls.Server(raw, cfg)
			handshake, done := context.WithTimeout(ctx, tdpHandshakeTimeout)
			id, attachment, err := tdp.TCPServer(server).AcceptPath(handshake, wire)
			done()
			if err == nil {
				logTDPError(ctx, "TCP", registry.ServeDuplexPath(ctx, id, attachment, wire, tdpWindow, tdpHandshakeTimeout))
			}
		})
	}()
	go func() {
		results <- acceptTDP(ctx, limit, func() (*quic.Conn, error) {
			return quicListener.Accept(ctx)
		}, func(ctx context.Context, conn *quic.Conn) {
			defer conn.CloseWithError(0, "")
			handshake, done := context.WithTimeout(ctx, tdpHandshakeTimeout)
			wire, id, attachment, err := server.AcceptQUICPath(handshake, conn)
			done()
			if err == nil {
				err = registry.ServeDuplexPath(ctx, id, attachment, wire, tdpWindow, tdpHandshakeTimeout)
				logTDPError(ctx, "QUIC", err)
				if err == nil {
					finishQUIC(ctx, conn, wire)
				}
			}
		})
	}()

	reapDone := make(chan struct{})
	go func() {
		defer close(reapDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				registry.Reap()
			}
		}
	}()
	err = <-results
	cancel()
	other := <-results
	<-reapDone
	return errors.Join(err, other)
}

func runTDPClient(ctx context.Context, c config, cfg *tls.Config, metrics *telemetry.Registry) error {
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	metrics.SetReady(true)
	defer metrics.SetReady(false)

	paths := tdp.ClientPaths{
		ResumeTimeout: 8 * time.Second, ProbeInterval: time.Second, ProbeTimeout: 2 * time.Second,
		DialTCP: func(ctx context.Context) (*tls.Conn, error) {
			raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.RemoteAddress)
			if err != nil {
				return nil, err
			}
			return tls.Client(raw, cfg), nil
		},
		DialQUIC: func(ctx context.Context) (*quic.Conn, error) {
			return quic.DialAddr(ctx, c.RemoteAddress, cfg, newTDPQUICConfig())
		},
	}
	return acceptTDP(ctx, c.MaxLocalConnections, listener.Accept, func(ctx context.Context, local net.Conn) {
		defer local.Close()
		handshake, done := context.WithTimeout(ctx, tdpHandshakeTimeout)
		initial, err := paths.DialQUIC(handshake)
		if err != nil {
			done()
			logTDPError(ctx, "QUIC dial", err)
			return
		}
		defer initial.CloseWithError(0, "")
		wire, id, err := tdp.OpenQUICPath(handshake, initial, nil, c.TDPRoutePort)
		done()
		if err != nil {
			logTDPError(ctx, "QUIC OPEN", err)
			return
		}
		transfer, err := tdp.NewTransfer(tdpWindow)
		if err != nil {
			logTDPError(ctx, "transfer", err)
			return
		}
		recovered, err := paths.RunClientSession(ctx, id, wire, local, transfer)
		if recovered != nil {
			// Let the server finish receiving its last FIN_ACK before teardown.
			defer recovered.CloseWithError(0, "")
			awaitQUICClose(ctx, recovered)
		} else if err == nil {
			awaitQUICClose(ctx, initial)
		}
		logTDPError(ctx, "client session", err)
	})
}

func acceptTDP[T any](ctx context.Context, limit int, accept func() (T, error), serve func(context.Context, T)) error {
	ctx, cancel := context.WithCancel(ctx)
	slots := make(chan struct{}, limit)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}
		conn, err := accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			serve(ctx, conn)
		}()
	}
}

func finishQUIC(ctx context.Context, conn *quic.Conn, stream *quic.Stream) {
	_ = stream.Close()
	awaitQUICClose(ctx, conn)
}

func awaitQUICClose(ctx context.Context, conn *quic.Conn) {
	timer := time.NewTimer(tdpHandshakeTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-conn.Context().Done():
	case <-timer.C:
	}
}

func logTDPError(ctx context.Context, stage string, err error) {
	if err != nil && ctx.Err() == nil {
		log.Printf("tdp %s: %v", stage, err)
	}
}
