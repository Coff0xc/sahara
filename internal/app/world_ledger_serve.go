package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/Coff0xc/sahara/internal/world"
)

func runWorldLedgerServe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return serveWorldDomain(ctx, args, stdout, stderr, "world ledger", "local_synthetic_purchase", func(ctx context.Context, dir, bind string) (*world.LedgerHTTPServer, func() error, error) {
		ledger, err := world.OpenLedger(ctx, dir)
		if err != nil {
			return nil, nil, err
		}
		server, err := world.ListenLedgerHTTP(ledger, bind)
		if err != nil {
			_ = ledger.Close()
			return nil, nil, err
		}
		return server, ledger.Close, nil
	})
}

func serveWorldDomain(ctx context.Context, args []string, stdout, stderr io.Writer, name, mode string, open func(context.Context, string, string) (*world.LedgerHTTPServer, func() error, error)) error {
	flags := flag.NewFlagSet(name+" serve", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("state-dir", "", "private state directory of an existing synthetic world")
	bind := flags.String("bind", "", "literal loopback address and port, 127.0.0.1:PORT or [::1]:PORT")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *dir == "" || *bind == "" {
		return errors.New(name + " serve requires --state-dir and an explicit loopback --bind")
	}
	server, closeLedger, err := open(ctx, *dir, *bind)
	if err != nil {
		return err
	}
	defer closeLedger()
	defer server.Close()
	ready := struct {
		Address string `json:"address"`
		Mode    string `json:"mode"`
	}{server.Address(), mode}
	if err := json.NewEncoder(stdout).Encode(ready); err != nil {
		return err
	}
	return server.Serve(ctx)
}
