package app

import (
	"errors"
	"flag"

	"github.com/Coff0xc/sahara/internal/defenselab"
)

type defenseHistoryFlags struct {
	input, signedCase, publicKey, eventID string
}

func (sources *defenseHistoryFlags) bind(flags *flag.FlagSet, inputFlag string) {
	flags.StringVar(&sources.input, inputFlag, "", "authorized redacted history input")
	flags.StringVar(&sources.signedCase, "signed-case", "", "verified-site investigation bundle")
	flags.StringVar(&sources.publicKey, "case-public", "", "trusted public key for the investigation bundle")
	flags.StringVar(&sources.eventID, "case-event", "", "retained event ID, defaults to the case anchor")
}

func (sources defenseHistoryFlags) project() (*defenselab.HistoryReport, error) {
	if sources.signedCase == "" {
		if sources.publicKey != "" || sources.eventID != "" {
			return nil, errors.New("case key or event requires --signed-case")
		}
		return readLinkedHistory(sources.input)
	}
	if sources.input != "" || sources.publicKey == "" {
		return nil, errors.New("--signed-case requires --case-public and is exclusive with raw history input")
	}
	bundle, err := readVerifiedCase(sources.signedCase, sources.publicKey)
	if err != nil {
		return nil, err
	}
	report, err := defenselab.ReplayVerifiedCase(bundle, sources.eventID)
	if err != nil {
		return nil, err
	}
	return &report, nil
}
