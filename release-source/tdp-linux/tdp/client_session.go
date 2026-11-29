package tdp

import (
	"context"
	"crypto/tls"
	"net"
	"time"

	"github.com/quic-go/quic-go"
)

// ClientPaths supplies transport dialing and timing for a logical session.
type ClientPaths struct {
	DialTCP       func(context.Context) (*tls.Conn, error)
	DialQUIC      func(context.Context) (*quic.Conn, error)
	ResumeTimeout time.Duration
	ProbeInterval time.Duration
	ProbeTimeout  time.Duration
}

// RunClientSession runs an already negotiated QUIC stream and alternating
// TCP/QUIC paths until the session completes or a transition fails. The caller
// retains ownership of initial and local. A non-nil returned connection is
// the final recovered QUIC connection, which the caller closes after its
// peer has completed. Failed and superseded recovered connections are closed.
func (p ClientPaths) RunClientSession(ctx context.Context, id SessionID, initial *quic.Stream,
	local net.Conn, transfer *Transfer,
) (*quic.Conn, error) {
	if p.DialTCP == nil || p.DialQUIC == nil || p.ResumeTimeout <= 0 ||
		p.ProbeInterval <= 0 || p.ProbeTimeout <= 0 {
		return nil, ErrRegistryConfig
	}
	stream := initial
	var recovered *quic.Conn
	for {
		tcp, err := RunQUICUntilTCP(ctx, id, stream, local, transfer, p.ResumeTimeout, p.DialTCP)
		if err == nil && tcp == nil {
			return recovered, nil
		}
		if recovered != nil {
			_ = recovered.CloseWithError(0, "")
		}
		if err != nil {
			return nil, err
		}
		var next *quic.Conn
		next, stream, err = RunTCPUntilQUIC(ctx, id, tcp, local, transfer,
			p.ProbeInterval, p.ProbeTimeout, p.DialQUIC)
		_ = tcp.Close()
		if err != nil || next == nil {
			return nil, err
		}
		recovered = next
	}
}
