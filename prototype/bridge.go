package bridge

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"tervon-tcp-bridge/telemetry"
)

// Backend addresses come from trusted server configuration, never from clients.
type Backend struct{ Name, Address string }

// Server serves authenticated HTTP/2 TCP byte streams.
// Routes and AuthorizedServices are immutable while requests are being handled.
type Server struct {
	Metrics            *telemetry.Registry
	Routes             map[string][]Backend
	AuthorizedServices map[[32]byte]map[string]bool
	DialTimeout        time.Duration
	// MaxConcurrent caps admitted stream handlers; zero means no cap (experimental only).
	MaxConcurrent int
	admissionOnce sync.Once
	admission     chan struct{}
	mu            sync.Mutex
	next          map[string]int
}

func (s *Server) pick(ctx context.Context, service string) (net.Conn, error) {
	s.mu.Lock()
	list := s.Routes[service]
	if len(list) == 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("unknown service")
	}
	if s.next == nil {
		s.next = make(map[string]int)
	}
	start := s.next[service] % len(list)
	s.next[service] = (start + 1) % len(list)
	s.mu.Unlock()

	timeout := s.DialTimeout
	if timeout <= 0 {
		timeout = 750 * time.Millisecond
	}
	var last error
	for i := range list {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := list[(start+i)%len(list)]
		c, err := (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", b.Address)
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, fmt.Errorf("backends unavailable: %w", last)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/stream" {
		http.NotFound(w, r)
		return
	}
	if r.ProtoMajor != 2 || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "authenticated HTTP/2 required", http.StatusUnauthorized)
		return
	}
	service := r.Header.Get("Tervon-Service")
	fingerprint := sha256.Sum256(r.TLS.PeerCertificates[0].Raw)
	if !s.AuthorizedServices[fingerprint][service] {
		if s.Metrics != nil {
			s.Metrics.Error(telemetry.ReasonAuth)
		}
		http.Error(w, "service not authorized", http.StatusForbidden)
		return
	}
	if s.MaxConcurrent > 0 {
		s.admissionOnce.Do(func() { s.admission = make(chan struct{}, s.MaxConcurrent) })
		select {
		case s.admission <- struct{}{}:
			defer func() { <-s.admission }()
		default:
			if s.Metrics != nil {
				s.Metrics.Reject()
			}
			http.Error(w, "stream capacity reached", http.StatusServiceUnavailable)
			return
		}
	}
	dialStarted := time.Now()
	c, err := s.pick(r.Context(), service)
	if s.Metrics != nil {
		s.Metrics.BackendDial(err == nil)
		s.Metrics.ObserveConnectLatency(time.Since(dialStarted))
	}
	if err != nil {
		if s.Metrics != nil {
			s.Metrics.Error(telemetry.ReasonBackend)
		}
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	defer c.Close()
	if s.Metrics != nil {
		s.Metrics.ObserveTLS(r.TLS)
		done := s.Metrics.Begin()
		defer done()
	}
	// A canceled HTTP/2 stream must also interrupt a blocked backend read.
	stopBackend := context.AfterFunc(r.Context(), func() {
		_ = c.Close()
		_ = r.Body.Close()
	})
	defer stopBackend()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.EnableFullDuplex()
	_ = rc.Flush()

	done := make(chan struct{})
	go func() {
		defer close(done)
		if s.Metrics != nil {
			_, _ = io.Copy(telemetry.CountingWriter{Writer: c, Add: s.Metrics.AddUpload}, r.Body)
		} else {
			_, _ = io.Copy(c, r.Body)
		}
		if tcp, ok := c.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	if s.Metrics != nil {
		_, _ = io.Copy(telemetry.CountingWriter{Writer: flushWriter{w: w, rc: rc}, Add: s.Metrics.AddDownload}, c)
	} else {
		_, _ = io.Copy(flushWriter{w: w, rc: rc}, c)
	}
	_ = rc.Flush()
	// Stop the upload after backend EOF, including when the client never
	// sends its request EOF. This bounds handler wait, not goroutine lifetime.
	_ = r.Body.Close()
	_ = c.Close()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		// Outstanding request-body reads still require a cancellation audit.
	}
}

// Client forwards an accepted TCP stream to a remote HTTPS bridge.
type Client struct {
	Metrics      *telemetry.Registry
	HTTP         *http.Client
	URL, Service string
	// ShutdownTimeout bounds listener shutdown when a handler fails to exit.
	// Zero uses 5 seconds; negative disables the deadline.
	ShutdownTimeout time.Duration
	// MaxLocalConnections caps accepted local TCP sessions. Zero disables the
	// cap for experiments; production configurations should set a positive value.
	MaxLocalConnections int
}

// NewClient initializes a Tervon client with optional DPI desynchronization
func NewClient(tlsConfig *tls.Config, url, service string, desync ...DPIEngineConfig) *Client {
	var cfg DPIEngineConfig
	if len(desync) > 0 {
		cfg = desync[0]
	}

	// Значения по умолчанию, если техника не указана или пустая
	if cfg.Technique == "" {
		cfg.Technique = TechFakeTTL
	}

	tr := &http.Transport{
		TLSClientConfig:     tlsConfig,
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 32,
	}

	// Если десинхронизация не отключена явно ("none", "off", "disabled")
	if cfg.Technique != "none" && cfg.Technique != "off" && cfg.Technique != "disabled" {
		if cfg.FakeSNI == "" {
			cfg.FakeSNI = "gosuslugi.ru"
		}
		if cfg.FakeTTL <= 0 {
			cfg.FakeTTL = 4
		}
		if cfg.SplitPos <= 0 {
			cfg.SplitPos = 2
		}
		if cfg.DelayBetweenMs <= 0 {
			cfg.DelayBetweenMs = 5
		}

		dialer := &DPIAwareDialer{
			BaseDialer:     &net.Dialer{Timeout: 10 * time.Second},
			DesyncConfig:   cfg,
			Desynchronizer: NewDesynchronizer(cfg),
		}
		tr.DialContext = dialer.DialContext
	}

	return &Client{HTTP: &http.Client{Transport: tr}, URL: url, Service: service}
}

func (cl *Client) Handle(c net.Conn) error {
	return cl.HandleContext(context.Background(), c)
}

// HandleContext cancels HTTP forwarding and unblocks local reads on shutdown.
func (cl *Client) HandleContext(parent context.Context, c net.Conn) error {
	if cl.Metrics != nil {
		done := cl.Metrics.Begin()
		defer done()
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cl.URL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Tervon-Service", cl.Service)
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = -1
	upload := make(chan error, 1)
	go func() {
		var e error
		if cl.Metrics != nil {
			_, e = io.Copy(telemetry.CountingWriter{Writer: writer, Add: cl.Metrics.AddUpload}, c)
		} else {
			_, e = io.Copy(writer, c)
		}
		_ = writer.CloseWithError(e)
		upload <- e
	}()
	resp, err := cl.HTTP.Do(req)
	if err != nil {
		_ = reader.CloseWithError(err)
		_ = writer.CloseWithError(err)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = reader.Close()
		_ = writer.Close()
		if cl.Metrics != nil {
			cl.Metrics.Error(telemetry.ReasonHTTP)
		}
		return fmt.Errorf("remote status %d", resp.StatusCode)
	}
	if cl.Metrics != nil {
		_, err = io.Copy(telemetry.CountingWriter{Writer: c, Add: cl.Metrics.AddDownload}, resp.Body)
	} else {
		_, err = io.Copy(c, resp.Body)
	}
	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.CloseWrite()
	}
	// A remote EOF can arrive while the local peer is still uploading.
	// Interrupt that read rather than leaving a session goroutine behind.
	_ = c.Close()
	_ = reader.Close()
	_ = writer.Close()
	select {
	case e := <-upload:
		if e != nil && err == nil {
			err = e
		}
	case <-time.After(500 * time.Millisecond):
	}
	return err
}

func (cl *Client) ListenAndServe(ctx context.Context, listen string) error {
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	if cl.Metrics != nil {
		cl.Metrics.SetReady(true)
		defer cl.Metrics.SetReady(false)
	}
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	var sem chan struct{}
	if cl.MaxLocalConnections > 0 {
		sem = make(chan struct{}, cl.MaxLocalConnections)
	}
	var wg sync.WaitGroup
	defer func() {
		wait := make(chan struct{})
		go func() {
			wg.Wait()
			close(wait)
		}()
		timeout := cl.ShutdownTimeout
		if timeout == 0 {
			timeout = 5 * time.Second
		}
		if timeout > 0 {
			select {
			case <-wait:
			case <-time.After(timeout):
			}
		} else {
			<-wait
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if sem != nil {
			select {
			case sem <- struct{}{}:
			default:
				_ = c.Close()
				if cl.Metrics != nil {
					cl.Metrics.Reject()
				}
				continue
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if sem != nil {
				defer func() { <-sem }()
			}
			_ = cl.HandleContext(ctx, c)
		}()
	}
}

type flushWriter struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err == nil {
		_ = f.rc.Flush()
	}
	return n, err
}
