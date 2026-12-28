package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/storage"
)

func runSIEMImport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var dir, file, source, authorization string
	fs := flag.NewFlagSet("siem "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&dir, "directory", "", "dedicated private external observation ledger directory")
	if args[0] == "import" {
		fs.StringVar(&file, "file", "", "local private, already de-identified JSON export")
		fs.StringVar(&source, "source", "", "approved source UUID")
		fs.StringVar(&authorization, "authorization", "", "approved source authorization UUID")
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || dir == "" || fs.NArg() != 0 || !uniqueSIEMOptions(fs, args[1:]) {
		return errors.New("invalid siem import flags")
	}
	if args[0] == "import-status" {
		report, err := siemimport.Status(ctx, dir)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(report)
	}
	if file == "" || source == "" || authorization == "" {
		return errors.New("siem import requires file, source and authorization")
	}
	input, err := storage.OpenPrivate(file)
	if err != nil {
		return siemimport.ErrInput
	}
	defer input.Close()
	receipt, err := siemimport.Import(ctx, dir, source, authorization, input, time.Now())
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(receipt)
}
