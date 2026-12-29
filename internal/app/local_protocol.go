package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Coff0xc/sahara/internal/localproto"
)

var localProtocolPorts = map[string]int{
	"local-dns":      15353,
	"local-postgres": 15432,
	"local-modbus":   1502,
	"local-mqtt":     11883,
}

func serveLocalProtocol(ctx context.Context, role string, args []string, out io.Writer) error {
	defaultPort, ok := localProtocolPorts[role]
	if !ok {
		return errors.New("unknown local protocol")
	}
	flags := flag.NewFlagSet("serve "+role, flag.ContinueOnError)
	flags.SetOutput(out)
	port := flags.Int("port", defaultPort, "IPv4 loopback port")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *port < 1 || *port > 65535 || flags.NArg() != 0 {
		return errors.New("local protocol requires a port in 1-65535")
	}
	if role == "local-dns" {
		conn, err := localproto.OpenDNS(*port)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Synthetic DNS local fixture listening on", conn.LocalAddr())
		return localproto.ServeDNS(ctx, conn)
	}
	if role == "local-modbus" || role == "local-mqtt" {
		listener, err := localproto.OpenIndustrial(*port)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Synthetic", role, "read-only fixture listening on", listener.Addr())
		if role == "local-modbus" {
			return localproto.ServeModbus(ctx, listener)
		}
		return localproto.ServeMQTT(ctx, listener)
	}
	listener, err := localproto.OpenPostgres(*port)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Synthetic PostgreSQL local fixture listening on", listener.Addr())
	return localproto.ServePostgres(ctx, listener)
}
