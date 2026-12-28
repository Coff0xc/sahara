package app

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

// Return only aggregate counts, the verification digest and publication times.
// Never expose a lookup by address, file names or document contents.
func runSourceIndicators(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("source-indicators", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	const usage = "usage: sahara source-indicators --state-dir DIR --file ABS_PATH --sha256 DIGEST"
	invalid := errors.New("invalid source-indicators arguments")
	values := map[string]string{}
	for _, key := range []string{"state-dir", "file", "sha256"} {
		fs.Func(key, "", func(value string) error {
			if values[key] != "" || strings.TrimSpace(value) == "" {
				return invalid
			}
			values[key] = value
			return nil
		})
	}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprintln(stderr, usage)
		return err
	}
	if err != nil || fs.NArg() != 0 || len(values) != 3 {
		_, _ = fmt.Fprintln(stderr, usage)
		return invalid
	}
	pin := values["sha256"]
	if len(pin) != 64 {
		return sourcecontext.ErrIndicatorPin
	}
	digest, err := hex.DecodeString(pin)
	if err != nil || hex.EncodeToString(digest) != pin {
		return sourcecontext.ErrIndicatorPin
	}
	summary, err := sourcecontext.CheckIndicators(values["state-dir"], values["file"], pin, time.Now().UTC())
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(summary)
}
