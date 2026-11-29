package tdp

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

// RunTCPUntilQUIC runs the current TCP attachment while probing for QUIC.
// On confirmed release it resumes the same session over the probed connection.
// A nil connection and nil error mean the TCP transfer completed normally.
// On success the caller owns the returned QUIC connection and stream.
func RunTCPUntilQUIC(ctx context.Context, id SessionID, tcp DuplexWire,
	local net.Conn, transfer *Transfer, interval, attemptTimeout time.Duration,
	dial func(context.Context) (*quic.Conn, error),
) (*quic.Conn, *quic.Stream, error) {
	if interval <= 0 || attemptTimeout <= 0 || dial == nil {
		return nil, nil, ErrRegistryConfig
	}

	probeCtx, stopProbe := context.WithCancel(ctx)
	defer stopProbe()
	release := make(chan struct{})
	probed := make(chan *quic.Conn, 1)
	go func() {
		conn, err := WaitQUICRecovery(probeCtx, interval, attemptTimeout, dial)
		probed <- conn
		if err == nil {
			close(release)
		}
	}()

	err := RunDuplexWithRelease(ctx, tcp, local, transfer, release)
	stopProbe()
	conn := <-probed
	if !errors.Is(err, ErrPathReleased) {
		if conn != nil {
			_ = conn.CloseWithError(0, "")
		}
		return nil, nil, err
	}

	resumeCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	stream, _, err := OpenQUICPath(resumeCtx, conn, &id)
	if err != nil {
		_ = conn.CloseWithError(0, "")
		return nil, nil, err
	}
	return conn, stream, nil
}
