package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Coff0xc/sahara/internal/localproto"
)

func serveLocalProtocol(ctx context.Context, role string, args []string, out io.Writer) error {
	defaultPort := 15353
	if role == "local-postgres" {
		defaultPort = 15432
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
	listener, err := localproto.OpenPostgres(*port)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Synthetic PostgreSQL local fixture listening on", listener.Addr())
	return localproto.ServePostgres(ctx, listener)
}
