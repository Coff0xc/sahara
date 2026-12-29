package app

import (
	"errors"
	"flag"
	"io"
	"os"
	"strconv"
	"strings"
)

var (
	errPilotArgs      = errors.New("invalid pilot options; use pilot --help")
	errPilotPath      = errors.New("pilot requires independent private local keys, ledger and custody directories, and a new target when creating files")
	errPilotSource    = errors.New("cannot validate frozen local site or selected monitor profile; check role configuration, keys and CA")
	errPilotReport    = errors.New("pilot observation evidence remains incomplete, synthetic or over budget")
	errPilotCandidate = errors.New("pilot observer differs from the frozen candidate; preserve the ledger and investigate the change")
)

type pilotOptions struct {
	metrics                                                                          string
	readable                                                                         bool
	dayPin                                                                           string
	op, ledger, pin, spec, site, profile, alias, receipts, signing, trust, reviewPin string
	day                                                                              int
	strict                                                                           bool
	ledgerID, receiptID                                                              os.FileInfo
	ledgerOutput                                                                     fleetOutput
	frozenPlan, approval                                                             retentionInput
}

const pilotUsage = `sahara pilot keygen --signing-key NEW.pilot.key --trust NEW.pilot.pub
sahara pilot drill [--mode backup|replica] [--writes 64] [--workers 4] [--max-recovery-ms N] [--min-writes-per-second N]
sahara pilot measure --plan FILE.pilot.json --plan-sha256 HEX --records FILE.pilot.json
sahara pilot plan --spec FILE.pilot.json --ledger NEW_DIR --signing-key OBS.pilot.key --review-trust REVIEW.pilot.pub --review-sha256 HEX (--site DIR | --config FILE.sites.json --alias NAME)
sahara pilot witness --ledger DIR --plan-sha256 HEX --receipts PRIVATE_DIR --signing-key REVIEW.pilot.key --day 0..30 [--day-sha256 HEX] [--metrics FILE.pilot.json]
sahara pilot sample --ledger DIR --plan-sha256 HEX --receipts PRIVATE_DIR --signing-key OBS.pilot.key (--site DIR | --config FILE.sites.json --alias NAME)
sahara pilot verify --ledger DIR --plan-sha256 HEX --receipts PRIVATE_DIR [--strict] [--readable]
Split plans cover one center and 1..20 active nodes. Check monitor account expiry through the end of the 30-day window before enrollment.`

func parsePilot(args []string) (pilotOptions, error) {
	var c pilotOptions
	if len(args) == 0 {
		return c, errPilotArgs
	}
	c.op = args[0]
	fs := flag.NewFlagSet("pilot "+c.op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	set := func(name string, dst *string) {
		fs.Func(name, "", func(v string) error {
			if *dst != "" || strings.TrimSpace(v) == "" {
				return errPilotArgs
			}
			*dst = v
			return nil
		})
	}
	if c.op != "verify" {
		set("signing-key", &c.signing)
	}
	if c.op != "keygen" {
		set("ledger", &c.ledger)
	}
	if c.op == "plan" || c.op == "sample" {
		set("site", &c.site)
		set("config", &c.profile)
		set("alias", &c.alias)
	}
	if c.op != "plan" && c.op != "keygen" {
		set("plan-sha256", &c.pin)
		set("receipts", &c.receipts)
	}
	var day string
	switch c.op {
	case "keygen":
		set("trust", &c.trust)
	case "plan":
		set("spec", &c.spec)
		set("review-trust", &c.trust)
		set("review-sha256", &c.reviewPin)
	case "witness":
		set("metrics", &c.metrics)
		set("day", &day)
		set("day-sha256", &c.dayPin)
	case "verify":
		fs.BoolVar(&c.readable, "readable", false, "bilingual text summary")
		fs.BoolFunc("strict", "", func(s string) error {
			if c.strict || s != "true" {
				return errPilotArgs
			}
			c.strict = true
			return nil
		})
	case "sample":
	default:
		return c, errPilotArgs
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return c, errPilotArgs
	}
	if c.op != "verify" && !strings.HasSuffix(c.signing, ".pilot.key") || c.op != "keygen" && c.ledger == "" ||
		(c.op == "keygen" || c.op == "plan") && !strings.HasSuffix(c.trust, ".pilot.pub") ||
		c.op == "plan" && (!strings.HasSuffix(c.spec, ".pilot.json") || !proofDigest(c.reviewPin)) ||
		c.op != "plan" && c.op != "keygen" && (c.receipts == "" || !proofDigest(c.pin)) {
		return c, errPilotArgs
	}
	if c.op == "plan" || c.op == "sample" {
		if (c.site == "") == (c.profile == "") || (c.profile == "") != (c.alias == "") {
			return c, errPilotArgs
		}
	}
	if c.op == "witness" {
		n, err := strconv.Atoi(day)
		if err != nil || n < 0 || n > 30 || strconv.Itoa(n) != day {
			return c, errPilotArgs
		}
		c.day = n
		if n == 0 && (c.dayPin != "" || c.metrics != "") || n > 0 && !proofDigest(c.dayPin) || c.metrics != "" && !strings.HasSuffix(c.metrics, ".pilot.json") {
			return c, errPilotArgs
		}
	}
	return c, nil
}
