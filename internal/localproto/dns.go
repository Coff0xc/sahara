// Package localproto contains bounded, loopback-only protocol fixtures for
// normal client regression. The fixtures have no node or evidence access.
package localproto

import (
	"context"
	"errors"
	"net"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

const DNSName = "inventory.sahara.test."

func OpenDNS(port int) (net.PacketConn, error) {
	return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
}

func ServeDNS(ctx context.Context, conn net.PacketConn) error {
	return ServeObservedDNS(ctx, conn, func(bool) {})
}

// The callback sees only whether a well-formed local request was answered.
func ServeObservedDNS(ctx context.Context, conn net.PacketConn, observe func(bool)) error {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	defer conn.Close()
	buf := make([]byte, 1232)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		peer, ok := addr.(*net.UDPAddr)
		if !ok || !peer.IP.IsLoopback() {
			continue
		}
		if reply := dnsReply(buf[:n]); reply != nil {
			_, err := conn.WriteTo(reply, addr)
			observe(err == nil)
		} else {
			observe(false)
		}
	}
}

func dnsReply(body []byte) []byte {
	var request dnsmessage.Message
	if request.Unpack(body) != nil || request.Response || request.OpCode != 0 || len(request.Questions) != 1 || len(request.Answers) != 0 || len(request.Authorities) != 0 {
		return nil
	}
	question := request.Questions[0]
	reply := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: request.ID, Response: true, Authoritative: true, RecursionDesired: request.RecursionDesired},
		Questions: []dnsmessage.Question{question},
	}
	if question.Class != dnsmessage.ClassINET || !strings.EqualFold(question.Name.String(), DNSName) {
		reply.RCode = dnsmessage.RCodeNameError
	} else if question.Type == dnsmessage.TypeA {
		reply.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
			Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 10}},
		}}
	}
	packed, err := reply.Pack()
	if err != nil {
		return nil
	}
	return packed
}
