package tdp

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
)

func TestDuplexReturnsToQUICAfterRepeatedUDPLoss(t *testing.T) {
	deadline := time.Now().Add(10 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	app, local := duplexTCPPair(t, deadline)
	backend, remote := duplexTCPPair(t, deadline)
	serverTLS, clientTLS, fingerprint := testPathTLS(t)
	registry, err := NewRegistry(1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	const window = 257
	transfer, err := NewTransfer(window)
	if err != nil {
		t.Fatal(err)
	}
	var dials atomic.Int32
	server := PathServer{
		Registry:  registry,
		Authorize: func(peer [32]byte) bool { return peer == fingerprint },
		DialBackend: func(context.Context) (net.Conn, error) {
			dials.Add(1)
			return backend, nil
		},
	}

	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	link := &testUDPLink{PacketConn: socket}
	quicConfig := &quic.Config{
		MaxIdleTimeout:  500 * time.Millisecond,
		KeepAlivePeriod: 100 * time.Millisecond,
	}
	listener, err := quic.Listen(link, serverTLS, quicConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	const outages = 2
	quicResults := make(chan error, outages+1)
	go func() {
		for range outages + 1 {
			conn, err := listener.Accept(ctx)
			if err != nil {
				quicResults <- err
				return
			}
			t.Cleanup(func() { _ = conn.CloseWithError(0, "") })
			go func() {
				stream, id, path, err := server.AcceptQUICPath(ctx, conn)
				if err == nil {
					err = registry.ServeDuplexPath(ctx, id, path, stream, window, time.Second)
				}
				quicResults <- err
			}()
		}
	}()
	tcpListener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tcpListener.Close()
	tcpResults := make(chan error, outages)
	go func() {
		for range outages {
			conn, err := tcpListener.AcceptTCP()
			if err != nil {
				tcpResults <- err
				return
			}
			go func() {
				defer conn.Close()
				wire := tls.Server(conn, serverTLS)
				id, path, err := TCPServer(server).AcceptPath(ctx, wire)
				if err == nil {
					err = registry.ServeDuplexPath(ctx, id, path, wire, window, time.Second)
				}
				tcpResults <- err
			}()
		}
	}()
	quicConn, err := quic.DialAddr(ctx, listener.Addr().String(), clientTLS, quicConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer quicConn.CloseWithError(0, "")
	stream, id, err := OpenQUICPath(ctx, quicConn, nil)
	if err != nil {
		t.Fatal(err)
	}
	type clientResult struct {
		conn *quic.Conn
		err  error
	}
	clientDone := make(chan clientResult, 1)
	failedProbe := make(chan struct{}, 1)
	var attempts atomic.Int32
	paths := ClientPaths{
		ResumeTimeout: 2 * time.Second,
		ProbeInterval: time.Millisecond,
		ProbeTimeout:  time.Second,
		DialTCP: func(attempt context.Context) (*tls.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(attempt, "tcp4", tcpListener.Addr().String())
			if err != nil {
				return nil, err
			}
			return tls.Client(conn, clientTLS), nil
		},
		DialQUIC: func(attempt context.Context) (*quic.Conn, error) {
			attempts.Add(1)
			if link.drop.Load() {
				select {
				case failedProbe <- struct{}{}:
				default:
				}
				return nil, io.ErrClosedPipe
			}
			return quic.DialAddr(attempt, listener.Addr().String(), clientTLS, quicConfig)
		},
	}
	go func() {
		conn, err := paths.RunClientSession(ctx, id, stream, local, transfer)
		clientDone <- clientResult{conn, err}
	}()

	exchange := func(prefix string) {
		t.Helper()
		for _, direction := range []struct {
			from, to net.Conn
			payload  []byte
		}{
			{app, remote, bytes.Repeat([]byte(prefix+" upload"), 250)},
			{remote, app, bytes.Repeat([]byte(prefix+" download"), 250)},
		} {
			if _, err := io.Copy(direction.from, bytes.NewReader(direction.payload)); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, len(direction.payload))
			if _, err := io.ReadFull(direction.to, got); err != nil || !bytes.Equal(got, direction.payload) {
				t.Fatalf("%s: data mismatch, err=%v", prefix, err)
			}
		}
	}
	exchange("initial QUIC")
	for range outages {
		link.drop.Store(true)
		select {
		case <-failedProbe:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		exchange("TCP during UDP outage")
		link.drop.Store(false)
		var idle *quic.IdleTimeoutError
		if err := <-quicResults; !errors.Is(err, ErrPathIO) || !errors.As(err, &idle) {
			t.Fatalf("expected QUIC idle timeout: %v", err)
		}
		if err := <-tcpResults; err != nil {
			t.Fatal(err)
		}
		select {
		case <-failedProbe:
		default:
		}
		exchange("recovered QUIC")
	}

	for _, conn := range []*net.TCPConn{app, remote} {
		if err := conn.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	result := <-clientDone
	if result.conn != nil {
		defer result.conn.CloseWithError(0, "")
	}
	if result.err != nil || result.conn == nil {
		t.Fatalf("client session: %v", result.err)
	}
	if err := <-quicResults; err != nil {
		t.Fatal(err)
	}
	if attempts.Load() < 2*outages {
		t.Fatal("recovery did not retry the failed dial")
	}
	for _, conn := range []*net.TCPConn{app, remote} {
		if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatalf("expected EOF without trailing bytes: %v", err)
		}
	}
	if stats := registry.PathStatsSnapshot(); dials.Load() != 1 || stats.QUICToTCP != outages || stats.TCPToQUIC != outages ||
		stats.TCP.ClosedByReason[PathCloseHandoff] != outages {
		t.Fatalf("dials=%d stats=%+v", dials.Load(), stats)
	}
}
