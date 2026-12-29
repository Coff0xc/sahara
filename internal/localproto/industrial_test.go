package localproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"
)

func industrialClient(t *testing.T, serve func(context.Context, net.Listener) error) net.Conn {
	t.Helper()
	ln, err := OpenIndustrial(0)
	if err != nil {
		t.Fatal(err)
	}
	if host, _, err := net.SplitHostPort(ln.Addr().String()); err != nil || host != "127.0.0.1" {
		ln.Close()
		t.Fatal("expected IPv4 loopback")
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Error("local service did not stop")
		}
	})
	c, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return c
}

func fixtureExchange(t *testing.T, c net.Conn, request, want []byte) {
	t.Helper()
	if _, err := c.Write(request); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("got %x, want %x, err %v", got, want, err)
	}
}

func checkFixtureClosed(t *testing.T, c net.Conn) {
	t.Helper()
	var one [1]byte
	n, err := c.Read(one[:])
	if n != 0 || err == nil {
		t.Fatal("expected closed connection")
	}
	if e, ok := err.(net.Error); ok && e.Timeout() {
		t.Fatal("session was left open")
	}
}

func TestModbusLocalRead(t *testing.T) {
	c := industrialClient(t, ServeModbus)
	request := []byte{0x32, 0x01, 0, 0, 0, 6, 1, 4, 0, 0, 0, 4}
	response := []byte{0x32, 0x01, 0, 0, 0, 11, 1, 4, 8, 0, 236, 1, 54, 1, 19, 0, 68}
	fixtureExchange(t, c, request, response)
	fixtureExchange(t, c, []byte{0x32, 2, 0, 0, 0, 6, 1, 4, 0, 1, 0, 2}, []byte{0x32, 2, 0, 0, 0, 7, 1, 4, 4, 1, 54, 1, 19})
	for _, test := range []struct{ function, first, count, exception byte }{
		{4, 3, 2, 2}, {4, 0, 0, 3}, {4, 0, 126, 3}, {6, 0, 0, 1},
	} {
		fixtureExchange(t, c, []byte{0, 3, 0, 0, 0, 6, 1, test.function, 0, test.first, 0, test.count}, []byte{0, 3, 0, 0, 0, 3, 1, test.function | 0x80, test.exception})
	}
	// Rejections do not mutate the snapshot, and a session ends at eight requests.
	fixtureExchange(t, c, request, response)
	fixtureExchange(t, c, request, response)
	checkFixtureClosed(t, c)
}

func mqttLocalClient(t *testing.T) net.Conn {
	t.Helper()
	c := industrialClient(t, ServeMQTT)
	fixtureExchange(t, c, []byte("\x10\x10\x00\x04MQTT\x04\x02\x00\x3c\x00\x04demo"), []byte{0x20, 2, 0, 0})
	return c
}

func TestMQTTLocalSubscription(t *testing.T) {
	c := mqttLocalClient(t)
	fixtureExchange(t, c, []byte{0xc0, 0}, []byte{0xd0, 0})
	// A wildcard receives a failed SUBACK and no snapshot.
	fixtureExchange(t, c, []byte{0x82, 6, 0, 1, 0, 1, '#', 0}, []byte{0x90, 3, 0, 1, 0x80})
	const topic = "demo/plant/line1/telemetry"
	request := append([]byte{0x82, byte(5 + len(topic)), 1, 2, 0, byte(len(topic))}, topic...)
	fixtureExchange(t, c, append(request, 0), []byte{0x90, 3, 1, 2, 0})
	var h [2]byte
	if _, err := io.ReadFull(c, h[:]); err != nil || h[0] != 0x30 || int(h[1]) < 2+len(topic) || h[1] >= 128 {
		t.Fatal("invalid snapshot header", h, err)
	}
	body := make([]byte, h[1])
	if _, err := io.ReadFull(c, body); err != nil || int(binary.BigEndian.Uint16(body)) != len(topic) || string(body[2:2+len(topic)]) != topic {
		t.Fatal("invalid snapshot topic", err)
	}
	var data map[string]int
	if err := json.Unmarshal(body[2+len(topic):], &data); err != nil || len(data) != 4 || data["temp_dC"] != 236 || data["pressure_kPa"] != 310 || data["flow_dL_min"] != 275 || data["level_pct"] != 68 {
		t.Fatal("invalid telemetry", data, err)
	}
	fixtureExchange(t, c, []byte{0xe0, 0}, nil)
	checkFixtureClosed(t, c)
}

func TestIndustrialSessionLimits(t *testing.T) {
	t.Run("unit", func(t *testing.T) {
		c := industrialClient(t, ServeModbus)
		fixtureExchange(t, c, []byte{0, 1, 0, 0, 0, 6, 2}, nil)
		checkFixtureClosed(t, c)
	})
	t.Run("mqtt-publish", func(t *testing.T) {
		c := mqttLocalClient(t)
		fixtureExchange(t, c, []byte{0x30, 10}, nil)
		checkFixtureClosed(t, c)
	})
	t.Run("mqtt-auth-flags", func(t *testing.T) {
		c := industrialClient(t, ServeMQTT)
		fixtureExchange(t, c, []byte("\x10\x16\x00\x04MQTT\x04\x82\x00\x3c"), nil)
		checkFixtureClosed(t, c)
	})
}
