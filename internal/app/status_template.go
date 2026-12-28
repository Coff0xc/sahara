package app

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/Coff0xc/sahara/internal/lureproto"
)

// Offline only. No site directory, configured listener or control endpoint
// is loaded. Never echo a user-provided file path or rejected template data.
func runStatusTemplate(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("status-template", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sample := fs.Bool("sample", false, "print a synthetic template")
	sampleV2 := fs.Bool("sample-v2", false, "print a read-only synthetic timeline template")
	file := fs.String("file", "", "preflight a private *.status.json file")
	usage := func() error {
		_, err := fmt.Fprintln(stderr, "usage: sahara status-template [--sample | --sample-v2 | --file ABS_PATH] (default: read template JSON from stdin)")
		return err
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return usage()
		}
		_ = usage()
		return errors.New("invalid status-template arguments")
	}
	var useFile bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "file" {
			useFile = true
		}
	})
	if fs.NArg() != 0 || *sample && *sampleV2 || (useFile && (*file == "" || *sample || *sampleV2)) {
		_ = usage()
		return errors.New("invalid status-template arguments")
	}
	if *sample {
		_, err := fmt.Fprintln(stdout, lureproto.SampleStatusTemplate())
		return err
	}
	if *sampleV2 {
		_, err := fmt.Fprintln(stdout, lureproto.SampleStatusTemplateV2())
		return err
	}
	var summary lureproto.StatusSummary
	var err error
	if useFile {
		summary, err = lureproto.CheckStatusFile(*file)
	} else {
		if stdin == nil {
			return lureproto.ErrStatusTemplate
		}
		raw, readErr := io.ReadAll(io.LimitReader(stdin, lureproto.MaxStatusBytes+1))
		defer clear(raw)
		if readErr != nil {
			return lureproto.ErrStatusTemplate
		}
		summary, err = lureproto.CheckStatusTemplate(raw)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(summary)
}
