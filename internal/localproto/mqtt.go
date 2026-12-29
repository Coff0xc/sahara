package localproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"unicode/utf8"
)

const MQTTTopic = "demo/plant/line1/telemetry"

// ServeMQTT accepts a small, clean-session MQTT 3.1.1 subscription subset.
// There is no client publish, routing, retained state or credential handling.
func ServeMQTT(ctx context.Context, ln net.Listener) error {
	return serveIndustrial(ctx, ln, mqttSession)
}

func mqttSession(conn net.Conn) {
	var header [2]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 0x10 || header[1] < 13 || header[1] > 76 {
		return
	}
	// Read and check flags before consuming any payload. Refuse usernames,
	// passwords and wills. Only a short client ID may follow the header.
	var connect [10]byte
	if _, err := io.ReadFull(conn, connect[:]); err != nil || !bytes.Equal(connect[:8], []byte("\x00\x04MQTT\x04\x02")) {
		return
	}
	var idSize [2]byte
	if _, err := io.ReadFull(conn, idSize[:]); err != nil {
		return
	}
	n := int(binary.BigEndian.Uint16(idSize[:]))
	if n != int(header[1])-len(connect)-len(idSize) {
		return
	}
	var payload [127]byte
	if _, err := io.ReadFull(conn, payload[:n]); err != nil || !validMQTTString(payload[:n]) {
		return
	}
	if _, err := conn.Write([]byte{0x20, 2, 0, 0}); err != nil {
		return
	}
	for range maxIndustrialRequests {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return
		}
		size := int(header[1])
		// Only single-byte Remaining Length packets are supported.
		switch header[0] {
		case 0xc0:
			if size != 0 {
				return
			}
			if _, err := conn.Write([]byte{0xd0, 0}); err != nil {
				return
			}
		case 0x82:
			if size < 6 || size > len(payload) {
				return
			}
			if _, err := io.ReadFull(conn, payload[:size]); err != nil || !mqttSubscribe(conn, payload[:size]) {
				return
			}
		default:
			// DISCONNECT and unsupported packets end the session without reading a body.
			return
		}
	}
}

func validMQTTString(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsRune(data, 0)
}

func mqttSubscribe(conn net.Conn, request []byte) bool {
	// Exactly one nonempty topic filter and one requested QoS.
	if binary.BigEndian.Uint16(request) == 0 || int(binary.BigEndian.Uint16(request[2:])) != len(request)-5 || request[len(request)-1] > 2 {
		return false
	}
	filter := request[4 : len(request)-1]
	if !validMQTTString(filter) {
		return false
	}
	ack := []byte{0x90, 3, request[0], request[1], 0}
	if string(filter) != MQTTTopic {
		ack[4] = 0x80
		_, err := conn.Write(ack)
		return err == nil
	}
	// Grant QoS 0 and send one snapshot directly to this subscriber.
	body := fmt.Sprintf(`{"temp_dC":%d,"pressure_kPa":%d,"flow_dL_min":%d,"level_pct":%d}`, temperatureDeciC, pressureKPa, flowDeciLMin, levelPercent)
	size := 2 + len(MQTTTopic) + len(body)
	if size >= 128 {
		return false
	}
	reply := append(ack, 0x30, byte(size))
	reply = binary.BigEndian.AppendUint16(reply, uint16(len(MQTTTopic)))
	reply = append(reply, MQTTTopic...)
	reply = append(reply, body...)
	_, err := conn.Write(reply)
	return err == nil
}
