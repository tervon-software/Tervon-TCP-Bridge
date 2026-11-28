package tdp

import (
	"context"
	"time"

	"github.com/quic-go/quic-go"
)

// WaitQUICRecovery retries a verified QUIC dial and TDP probe at a bounded
// rate. It does not attach or replace the active TCP path. On success the
// caller owns the probed connection and may use it for RESUME.
func WaitQUICRecovery(ctx context.Context, interval, attemptTimeout time.Duration, dial func(context.Context) (*quic.Conn, error)) (*quic.Conn, error) {
	if interval <= 0 || attemptTimeout <= 0 || dial == nil {
		return nil, ErrRegistryConfig
	}
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, attemptTimeout)
		conn, err := dial(attempt)
		if err == nil {
			if conn == nil {
				cancel()
				return nil, ErrPathProtocol
			}
			err = ProbeQUICPath(attempt, conn)
		}
		cancel()
		if err == nil && ctx.Err() == nil {
			return conn, nil
		}
		if conn != nil {
			_ = conn.CloseWithError(0, "")
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, ctx.Err()
}
