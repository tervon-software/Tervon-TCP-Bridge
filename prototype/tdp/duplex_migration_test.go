package tdp

import (
	"context"
	"crypto/sha256"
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
	deadline := time.Now().Add(20 * time.Second)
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

	type digest struct {
		sum [32]byte
		err error
	}
	stopTraffic := make(chan struct{})
	var uploaded, downloaded atomic.Int64
	startTraffic := func(from, to *net.TCPConn, seed byte, delivered *atomic.Int64) (<-chan digest, <-chan digest) {
		sent, received := make(chan digest, 1), make(chan digest, 1)
		go func() {
			hash := sha256.New()
			var data [997]byte
			for {
				select {
				case <-stopTraffic:
					sent <- digest{[32]byte(hash.Sum(nil)), from.CloseWrite()}
					return
				case <-ctx.Done():
					sent <- digest{err: ctx.Err()}
					return
				default:
				}
				for i := range data {
					seed = seed*33 + byte(i) + 1
					data[i] = seed
				}
				n, err := from.Write(data[:])
				time.Sleep(time.Millisecond)
				_, _ = hash.Write(data[:n])
				if err != nil {
					sent <- digest{err: err}
					return
				}
			}
		}()
		go func() {
			hash := sha256.New()
			var data [4096]byte
			for {
				n, err := to.Read(data[:])
				_, _ = hash.Write(data[:n])
				delivered.Add(int64(n))
				if err == io.EOF {
					received <- digest{sum: [32]byte(hash.Sum(nil))}
					return
				}
				if err != nil {
					received <- digest{err: err}
					return
				}
			}
		}()
		return sent, received
	}
	upSent, upReceived := startTraffic(app, remote, 1, &uploaded)
	downSent, downReceived := startTraffic(remote, app, 2, &downloaded)
	waitForTraffic := func() {
		t.Helper()
		wantUp, wantDown := uploaded.Load()+8192, downloaded.Load()+8192
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for uploaded.Load() < wantUp || downloaded.Load() < wantDown {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitForTraffic()
	for range outages {
		link.drop.Store(true)
		select {
		case <-failedProbe:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		waitForTraffic()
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
		waitForTraffic()
	}

	close(stopTraffic)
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
	for _, direction := range [][2]<-chan digest{{upSent, upReceived}, {downSent, downReceived}} {
		sent, received := <-direction[0], <-direction[1]
		if sent.err != nil || received.err != nil || sent.sum != received.sum {
			t.Fatalf("stream digest mismatch: sent=%+v received=%+v", sent, received)
		}
	}
	if stats := registry.PathStatsSnapshot(); dials.Load() != 1 || stats.QUICToTCP != outages || stats.TCPToQUIC != outages ||
		stats.TCP.ClosedByReason[PathCloseHandoff] != outages {
		t.Fatalf("dials=%d stats=%+v", dials.Load(), stats)
	}
}
