package tdp

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

// RunQUICUntilTCP runs a negotiated QUIC attachment. On transport I/O
// failure it opens a TCP path and resumes the original session. A nil
// connection and nil error indicate normal completion. The caller owns the
// QUIC connection and the returned TCP connection.
func RunQUICUntilTCP(ctx context.Context, id SessionID, stream *quic.Stream,
	local net.Conn, transfer *Transfer, resumeTimeout time.Duration,
	dial func(context.Context) (*tls.Conn, error),
) (*tls.Conn, error) {
	if resumeTimeout <= 0 || dial == nil {
		return nil, ErrRegistryConfig
	}
	err := RunDuplex(ctx, stream, local, transfer)
	if !errors.Is(err, ErrPathIO) {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cancelQUICPath(stream)

	resumeCtx, cancel := context.WithTimeout(ctx, resumeTimeout)
	defer cancel()
	conn, err := dial(resumeCtx)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrPathProtocol
	}
	if _, err := OpenTCPPath(resumeCtx, conn, &id); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}
