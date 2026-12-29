package localproto

import (
	"context"
	"encoding/binary"
	"io"
	"net"
)

// ServeModbus supports only input register reads on synthetic unit 1.
func ServeModbus(ctx context.Context, ln net.Listener) error {
	return serveIndustrial(ctx, ln, modbusSession)
}

func modbusSession(conn net.Conn) {
	var header [7]byte
	var pdu [253]byte
	for range maxIndustrialRequests {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return
		}
		// The MBAP length includes the unit identifier already in the header.
		size := int(binary.BigEndian.Uint16(header[4:6])) - 1
		if binary.BigEndian.Uint16(header[2:4]) != 0 || header[6] != 1 || size < 1 || size > len(pdu) {
			return
		}
		if _, err := io.ReadFull(conn, pdu[:size]); err != nil || pdu[0] == 0 || pdu[0] >= 128 {
			return
		}
		reply := modbusInputResponse(pdu[:size])
		binary.BigEndian.PutUint16(header[4:6], uint16(len(reply)+1))
		if _, err := conn.Write(append(header[:], reply...)); err != nil {
			return
		}
	}
}

func modbusInputResponse(pdu []byte) []byte {
	// All writes and other unsupported functions return Illegal Function.
	if pdu[0] != 4 {
		return []byte{pdu[0] | 0x80, 1}
	}
	if len(pdu) != 5 {
		return []byte{0x84, 3}
	}
	first := int(binary.BigEndian.Uint16(pdu[1:3]))
	count := int(binary.BigEndian.Uint16(pdu[3:]))
	if count < 1 || count > 125 {
		return []byte{0x84, 3}
	}
	values := [...]uint16{temperatureDeciC, pressureKPa, flowDeciLMin, levelPercent}
	if first+count > len(values) {
		return []byte{0x84, 2}
	}
	reply := []byte{4, byte(2 * count)}
	for _, v := range values[first : first+count] {
		reply = binary.BigEndian.AppendUint16(reply, v)
	}
	return reply
}
