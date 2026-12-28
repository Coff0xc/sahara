package localproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

const CatalogQuery = "SELECT service, status FROM demo_inventory"

func OpenPostgres(port int) (net.Listener, error) {
	return net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
}

func ServePostgres(ctx context.Context, ln net.Listener) error {
	return ServeObservedPostgres(ctx, ln, func(bool) {})
}

// Only completed simple query responses are counted. Startup fields and
// query text are never passed to the observer.
func ServeObservedPostgres(ctx context.Context, ln net.Listener, observe func(bool)) error {
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	defer ln.Close()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		// One short-lived local session at a time. No authentication requests,
		// persistent client data, statement execution, or external connection.
		servePostgresSession(ctx, conn, observe)
	}
}

func servePostgresSession(ctx context.Context, conn net.Conn, observe func(bool)) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	peer, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || !peer.IP.IsLoopback() {
		return
	}
	startup, err := pgReadPayload(conn, 2048)
	if err != nil || len(startup) < 4 || binary.BigEndian.Uint32(startup[:4]) != 196608 {
		return
	}
	// Only protocol 3.0 with a fixed local synthetic account is accepted.
	// Do not interpret settings or retain startup values.
	parts := bytes.Split(startup[4:], []byte{0})
	if len(parts) < 4 || len(parts)%2 != 0 || len(parts[len(parts)-1]) != 0 || len(parts[len(parts)-2]) != 0 {
		return
	}
	userOK, databaseOK := false, false
	for i := 0; i < len(parts)-2; i += 2 {
		switch string(parts[i]) {
		case "user":
			userOK = bytes.Equal(parts[i+1], []byte("demo"))
		case "database":
			databaseOK = bytes.Equal(parts[i+1], []byte("demo"))
		case "application_name", "client_encoding", "DateStyle", "extra_float_digits":
			// Normal client defaults are ignored.
		default:
			return
		}
	}
	if !userOK || !databaseOK {
		return
	}
	if !pgWrite(conn, 'R', []byte{0, 0, 0, 0}) ||
		!pgWrite(conn, 'S', []byte("server_version\x0016.0\x00")) ||
		!pgWrite(conn, 'S', []byte("client_encoding\x00UTF8\x00")) ||
		!pgWrite(conn, 'S', []byte("standard_conforming_strings\x00on\x00")) ||
		!pgWrite(conn, 'S', []byte("TimeZone\x00UTC\x00")) || !pgReady(conn) {
		return
	}
	for range 8 {
		var kind [1]byte
		if _, err := io.ReadFull(conn, kind[:]); err != nil || kind[0] == 'X' {
			return
		}
		// No password, prepared statement, replication or COPY message is read.
		if kind[0] != 'Q' {
			return
		}
		payload, err := pgReadPayload(conn, 512)
		if err != nil || len(payload) == 0 || payload[len(payload)-1] != 0 {
			return
		}
		query := strings.TrimSpace(string(payload[:len(payload)-1]))
		allowed := strings.EqualFold(strings.TrimSuffix(query, ";"), CatalogQuery)
		if allowed {
			if !pgCatalog(conn) {
				return
			}
		} else if !pgWrite(conn, 'E', []byte("SERROR\x00C0A000\x00MOnly the documented synthetic catalog query is supported\x00\x00")) {
			return
		}
		if !pgReady(conn) {
			return
		}
		observe(allowed)
	}
}

func pgReadPayload(r io.Reader, limit int) ([]byte, error) {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return nil, err
	}
	if size < 4 || size > uint32(limit+4) {
		return nil, errors.New("local fixture message size exceeded")
	}
	payload := make([]byte, size-4)
	_, err := io.ReadFull(r, payload)
	return payload, err
}

func pgWrite(w io.Writer, kind byte, payload []byte) bool {
	frame := make([]byte, 5, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:], uint32(4+len(payload)))
	frame = append(frame, payload...)
	n, err := w.Write(frame)
	return err == nil && n == len(frame)
}

func pgReady(w io.Writer) bool { return pgWrite(w, 'Z', []byte{'I'}) }

func pgCatalog(w io.Writer) bool {
	rowDescription := []byte{0, 2}
	for _, name := range []string{"service", "status"} {
		rowDescription = append(rowDescription, []byte(name+"\x00")...)
		// No table origin; both values are text (oid 25), variable width.
		rowDescription = append(rowDescription, 0, 0, 0, 0, 0, 0, 0, 0, 0, 25, 255, 255, 255, 255, 255, 255, 0, 0)
	}
	if !pgWrite(w, 'T', rowDescription) {
		return false
	}
	for _, row := range [][2]string{{"inventory", "ready"}, {"maintenance", "scheduled"}} {
		data := []byte{0, 2}
		for _, value := range row {
			data = binary.BigEndian.AppendUint32(data, uint32(len(value)))
			data = append(data, value...)
		}
		if !pgWrite(w, 'D', data) {
			return false
		}
	}
	return pgWrite(w, 'C', []byte("SELECT 2\x00"))
}
