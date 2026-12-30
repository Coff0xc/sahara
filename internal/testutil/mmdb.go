package testutil

import (
	"bytes"
	"encoding/binary"
	"time"
)

// SyntheticMMDB creates a minimal IPv4 MMDB containing one synthetic /24.
// It is for local test fixtures only and contains no real geographic data.
func SyntheticMMDB(kind, org string, build time.Time, prefix [3]byte) []byte {
	var buf bytes.Buffer
	write := func(v ...byte) { buf.Write(v) }
	text := func(v string) {
		if len(v) < 29 {
			write(0x40 + byte(len(v)))
		} else {
			write(0x5d, byte(len(v)-29))
		}
		buf.WriteString(v)
	}
	const nodes = 24
	for i := 0; i < nodes; i++ {
		child := [2]byte{nodes, nodes}
		next := byte(i + 1)
		if i == nodes-1 {
			next = nodes + 16
		}
		child[(prefix[i/8]>>(7-i%8))&1] = next
		write(0, 0, child[0], 0, 0, child[1])
	}
	buf.Write(make([]byte, 16))
	write(0xe3)
	if kind == "Country" {
		text("country")
		write(0xe1)
		text("iso_code")
		text("ZZ")
		text("city")
		text("fixture-city")
	} else {
		text("autonomous_system_number")
		write(0xc2, 0xfb, 0xf0)
		text("autonomous_system_organization")
		text(org)
	}
	text("other")
	text("must-not-leak")
	write(0xab, 0xcd, 0xef)
	buf.WriteString("MaxMind.com")
	write(0xe9)
	text("binary_format_major_version")
	write(0xa1, 2)
	text("binary_format_minor_version")
	write(0xa0)
	text("ip_version")
	write(0xa1, 4)
	text("node_count")
	write(0xc1, nodes)
	text("record_size")
	write(0xa1, 24)
	text("database_type")
	text("GeoLite2-" + kind)
	text("description")
	write(0xe1)
	text("en")
	text("Synthetic TEST-NET")
	text("languages")
	write(1, 4)
	text("en")
	text("build_epoch")
	write(4, 2)
	buf.Write(binary.BigEndian.AppendUint32(nil, uint32(build.Unix())))
	return buf.Bytes()
}
