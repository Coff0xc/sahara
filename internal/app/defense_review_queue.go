package app

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
)

func runReviewQueue(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	const usage = "usage: sahara defense-review queue init|enqueue|status|worker"
	if len(args) == 0 {
		return errors.New(usage)
	}
	action := args[0]
	flags := flag.NewFlagSet("defense-review queue "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("db", "", "path to the private review queue database")
	site := flags.String("site", "", "expected queue site")
	casePath := flags.String("case-public", "", "trusted site case public key")
	auditPath := flags.String("audit-public", "", "separately trusted auditor public key")
	var input, event, id, role, seed, inboxPath string
	var once bool
	switch action {
	case "init":
	case "enqueue":
		flags.StringVar(&input, "case", "", "signed case to queue")
		flags.StringVar(&event, "event", "", "retained case event, defaults to the anchor")
	case "status":
		flags.StringVar(&id, "id", "", "review task ID returned by enqueue")
	case "worker":
		flags.StringVar(&role, "role", "", "one role from architect through auditor")
		flags.StringVar(&seed, "audit-private", "", "independent auditor seed, restricted to the auditor role")
		flags.StringVar(&inboxPath, "inbox", "", "architect only: private directory of signed JSON cases")
		flags.BoolVar(&once, "once", false, "attempt a single job and exit")
	default:
		return errors.New(usage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *path == "" || *site == "" || *casePath == "" || *auditPath == "" {
		return errors.New("review queue requires --db, --site, --case-public and --audit-public")
	}
	if action == "enqueue" && input == "" {
		return errors.New("review queue enqueue requires --case")
	}
	if action == "status" && id == "" {
		return errors.New("review queue status requires --id")
	}
	caseKey, err := casework.ReadKey(*casePath, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	auditKey, err := casework.ReadKey(*auditPath, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	queue, err := defensereview.OpenQueue(ctx, *path, *site, caseKey, auditKey, action == "init")
	if err != nil {
		return err
	}
	defer queue.Close()
	output := json.NewEncoder(stdout)
	switch action {
	case "init":
		return output.Encode(map[string]string{"site": *site, "state": "initialized"})
	case "enqueue":
		file, err := os.Open(input)
		if err != nil {
			return err
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, casework.MaxBundleBytes+1))
		if err != nil {
			return err
		}
		status, err := queue.Enqueue(ctx, raw, event)
		if err != nil {
			return err
		}
		return output.Encode(status)
	case "status":
		status, err := queue.Status(ctx, id)
		if err != nil {
			return err
		}
		return output.Encode(status)
	}
	var signer ed25519.PrivateKey
	if seed != "" {
		key, err := casework.ReadKey(seed, ed25519.SeedSize)
		if err != nil {
			return err
		}
		signer = ed25519.NewKeyFromSeed(key)
	}
	var inbox *defensereview.Inbox
	if inboxPath != "" {
		if role != "architect" || signer != nil {
			return errors.New("only an architect without a signing key may watch an inbox")
		}
		inbox, err = defensereview.OpenInbox(inboxPath)
		if err != nil {
			return err
		}
		defer inbox.Close()
	}
	var nextScan time.Time
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var intake *defensereview.Intake
		if inbox != nil && !time.Now().Before(nextScan) {
			result, scanErr := inbox.Scan(ctx, queue)
			if ctx.Err() != nil {
				return nil
			}
			if scanErr != nil {
				if once {
					return scanErr
				}
				if err := json.NewEncoder(stderr).Encode(map[string]string{"inbox_error": scanErr.Error()}); err != nil {
					return err
				}
			}
			intake = &result
			if !once && (len(result.Tasks) > 0 || result.Rejected > 0) {
				if err := output.Encode(result); err != nil {
					return err
				}
			}
			nextScan = time.Now().Add(5 * time.Second)
		}
		processed, err := queue.WorkOnce(ctx, role, signer)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, defensereview.ErrExpiredReviewLease) {
			processed, err = false, nil
		}
		if err != nil {
			return err
		}
		if once {
			if intake != nil {
				return output.Encode(map[string]any{"processed": processed, "intake": intake})
			}
			return output.Encode(map[string]bool{"processed": processed})
		}
		if !processed {
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
	}
	return nil
}
