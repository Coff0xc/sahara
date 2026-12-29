package localproto

import (
	"context"
	"errors"
	"net"
	"time"
)

// Both protocols expose the same fixed synthetic measurement.
const (
	temperatureDeciC      = 236
	pressureKPa           = 310
	flowDeciLMin          = 275
	levelPercent          = 68
	maxIndustrialRequests = 8
)

func OpenIndustrial(port int) (net.Listener, error) {
	return net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
}

// Bound both connection churn and work per connection. One session at a time
// and an absolute deadline also bound partial requests and slow clients.
func serveIndustrial(ctx context.Context, ln net.Listener, serve func(net.Conn)) error {
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		return errors.New("industrial fixture requires 127.0.0.1")
	}
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		runIndustrialSession(ctx, conn, serve)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func runIndustrialSession(ctx context.Context, conn net.Conn, serve func(net.Conn)) {
	defer conn.Close()
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || !peer.IP.IsLoopback() || conn.SetDeadline(time.Now().Add(5*time.Second)) != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	serve(conn)
}
