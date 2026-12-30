package sourcecontext

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// BundleFormat keeps the v1 entries and adds an offline Tor bulk text snapshot
// and anonymous, per-event VPN receipts under the same mandatory file pin.
const BundleFormat = "sahara-source-indicators-v2"

type sourceBundle struct {
	exits    map[netip.Addr]bool
	site     string
	receipts map[string]vpnReceipt // event UUID, never indexed by egress
}

type vpnReceipt struct {
	session, source, gateway string
	from, until              int64
}

var siteBinding = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}(/[a-z][a-z0-9_-]{0,62}){3}$")

func anonymousRef(s string) bool {
	if len(s) != 32 || s == strings.Repeat("0", 32) {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}

func canonicalID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

func parseBundle(header map[string]json.RawMessage, published, expires int64) (*sourceBundle, error) {
	var bulk *string
	if json.Unmarshal(header["tor_bulk"], &bulk) != nil || bulk == nil || expires-published > 86400 {
		return nil, ErrIndicatorFormat
	}
	out := &sourceBundle{exits: map[netip.Addr]bool{}, receipts: map[string]vpnReceipt{}}
	// Accept LF and CRLF. No URLs, ranges, DNS names or network fallback.
	scan := bufio.NewScanner(strings.NewReader(*bulk))
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ip, ok := publicAddress(line)
		if !ok || ip.String() != line || len(out.exits) >= maxIndicators && !out.exits[ip] {
			return nil, ErrIndicatorFormat
		}
		out.exits[ip] = true
	}
	if scan.Err() != nil || (*bulk != "" && len(out.exits) == 0) {
		return nil, ErrIndicatorFormat
	}

	d := json.NewDecoder(bytes.NewReader(header["vpn"]))
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return nil, ErrIndicatorFormat
	}
	used := map[string]bool{}
	for d.More() {
		var row map[string]string
		if len(out.receipts) >= maxIndicators || d.Decode(&row) != nil || len(row) != 8 {
			return nil, ErrIndicatorFormat
		}
		site, session, event := row["site"], row["session_id"], row["event_id"]
		source, gateway, receipt := row["source_ref"], row["gateway_ref"], row["receipt_ref"]
		from, until := stamp(row["valid_from"]), stamp(row["valid_until"])
		_, duplicate := out.receipts[event]
		if !siteBinding.MatchString(site) || out.site != "" && site != out.site ||
			!canonicalID(session) || !canonicalID(event) || !anonymousRef(source) || !anonymousRef(gateway) || !anonymousRef(receipt) ||
			duplicate || used[receipt] || from == 0 || from > published || until <= from || until-from > 86400 {
			return nil, ErrIndicatorFormat
		}
		used[receipt] = true
		out.site = site
		// Only the gateway's short provenance tag survives. Never retain the receipt reference.
		sum := sha256.Sum256([]byte(site + "/" + gateway))
		out.receipts[event] = vpnReceipt{session, source, hex.EncodeToString(sum[:6]), from, until}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') {
		return nil, ErrIndicatorFormat
	}
	return out, nil
}
