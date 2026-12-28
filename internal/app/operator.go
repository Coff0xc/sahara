package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"golang.org/x/term"
)

func runOperator(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	usage := errors.New("operator requires create, rotate, enroll, renew, role, suspend, resume, revoke, list, history or oidc-check")
	if len(args) == 0 {
		return usage
	}
	if args[0] == "oidc-check" {
		return runOperatorOIDCCheck(ctx, args[1:], stdout, stderr)
	}
	m := operator.Mutation{Action: args[0]}
	fs := flag.NewFlagSet("operator "+m.Action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	site := fs.String("site", "", "site created by setup")
	state := fs.String("state-dir", "", "existing private control state directory")
	var piped bool
	if m.Action != "list" {
		fs.StringVar(&m.ID, "id", "", "operator ID")
	}
	if m.Action != "create" && m.Action != "enroll" && m.Action != "list" && m.Action != "history" {
		fs.IntVar(&m.Revision, "revision", 0, "required current revision from operator list")
	}
	if m.Action == "create" || m.Action == "role" || m.Action == "enroll" {
		fs.StringVar(&m.Role, "role", "", "analyst, evidence, auditor, publisher, approver or OIDC-only administrator")
	}
	if m.Action == "enroll" {
		fs.BoolVar(&piped, "subject-stdin", false, "read the exact provisioned OIDC subject from a secure non-terminal pipe")
	}
	switch m.Action {
	case "enroll", "renew":
		fs.DurationVar(&m.Lifetime, "ttl", 30*24*time.Hour, "SSO grant lifetime from 1 minute to 365 days")
	case "create", "rotate":
		fs.DurationVar(&m.Lifetime, "ttl", 30*24*time.Hour, "lifetime from 1 minute to 365 days")
		fs.StringVar(&m.Output, "output", "", "new .token file in a private directory outside control state")
		fs.BoolVar(&piped, "password-stdin", false, "read one password from a non-terminal input stream")
	case "list", "history", "role", "suspend", "resume", "revoke":
	default:
		return usage
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usage
	}
	if m.Role == operator.Administrator && (m.Action == "create" || *site != "") {
		return errors.New("administrator requires a standalone HTTPS center and an enrolled OIDC identity")
	}
	release, err := holdSiteAccess(*site, *state)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := controlConfig(*site, *state)
	if err != nil {
		return err
	}
	if *site == "" {
		releaseProfile, err := controlProfileLease(cfg.StateDir, false)
		if err != nil {
			return err
		}
		defer releaseProfile()
	}
	if err = cfg.RequireSecrets("control"); err != nil {
		return err
	}
	if _, err = privatefile.StatRegular(filepath.Join(cfg.StateDir, "control.db")); err != nil {
		return errors.New("existing private control database required")
	}
	if err = checkLocalControlSchema(ctx, cfg.StateDir); err != nil {
		return err
	}
	r := operator.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	if m.Action == "role" && m.Role == operator.Administrator {
		if _, err := staffsso.Load(cfg.OperatorOIDCFile); err != nil {
			return err
		}
	}
	var result any
	switch m.Action {
	case "list":
		result, err = r.List(ctx, time.Now())
	case "history":
		result, err = r.History(ctx, m.ID)
	default:
		if m.Action == "enroll" {
			if m.ID == "" || !operator.ValidRole(m.Role) || !piped {
				return errors.New("SSO enrollment requires --id, --role and --subject-stdin")
			}
			settings, err := staffsso.Load(cfg.OperatorOIDCFile)
			if err != nil {
				return err
			}
			if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				return errors.New("--subject-stdin refuses interactive input")
			}
			raw, err := io.ReadAll(io.LimitReader(stdin, 258))
			if err != nil || len(raw) == 258 {
				clear(raw)
				return errors.New("expected a single OIDC subject of at most 255 bytes")
			}
			defer clear(raw)
			m.Identity = operator.Identity{Issuer: settings.Issuer, ClientID: settings.ClientID, Subject: string(bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r")))}
		}
		if m.Action == "create" || m.Action == "rotate" {
			if filepath.Ext(m.Output) != ".token" || m.ID == "" || (m.Action == "create" && !operator.ValidRole(m.Role)) || (m.Action == "rotate" && m.Revision < 1) {
				fs.Usage()
				return errors.New("missing operator options")
			}
			m.Output, err = prepareAccountOutput(cfg.StateDir, m.Output, true)
			if err != nil {
				return err
			}
			m.Password, err = readOperatorPassword(stdin, stderr, piped)
			if err != nil {
				return err
			}
			defer clear(m.Password)
		}
		result, err = r.Apply(ctx, m, time.Now())
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}

func readOperatorPassword(stdin io.Reader, stderr io.Writer, piped bool) ([]byte, error) {
	f, isFile := stdin.(*os.File)
	interactive := isFile && term.IsTerminal(int(f.Fd()))
	if piped {
		if interactive {
			return nil, errors.New("--password-stdin refuses interactive input")
		}
		raw, err := io.ReadAll(io.LimitReader(stdin, 75))
		if err != nil {
			clear(raw)
			return nil, errors.New("cannot read operator password")
		}
		return bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r")), nil
	}
	if !interactive {
		return nil, errors.New("use a terminal or supply --password-stdin through a secure pipe")
	}
	fmt.Fprint(stderr, "New operator password (15+ characters, at most 72 UTF-8 bytes): ")
	first, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(stderr)
	if err != nil {
		clear(first)
		return nil, err
	}
	fmt.Fprint(stderr, "Repeat password: ")
	second, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(stderr)
	defer clear(second)
	if err != nil || !bytes.Equal(first, second) {
		clear(first)
		return nil, errors.New("password confirmation failed")
	}
	return first, nil
}
