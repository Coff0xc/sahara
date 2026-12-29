package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/terminal"
)

const maxRestartLimit = 5

var (
	errRestartOptions = errors.New("use --restart-limit 0..5; --recover-wal additionally requires a positive restart limit")
	errRestartScope   = errors.New("cannot verify stopped local site, credential or queue state; run doctor and preserve the site for offline checks")
	errRestartProfile = errors.New("site configuration, certificate or persistent role identity changed; stop and review before restarting manually")
	errRestartWAL     = errors.New("committed state may be pending; keep the original files and use site-recover --site DIR")
	errRestartLimit   = errors.New("automatic restart limit exhausted; all managed roles stopped, review status --json and run doctor before manual startup")
	errRestartProgram = errors.New("cannot verify the original local executable; check release integrity before restarting manually")
)

type restartPolicy struct {
	// A login registration uses the exact same stopped-site checks as
	// normal supervised startup. Planning must not write a restart event.
	preflightOnly       bool
	checkLogin          func(programHash string) error
	limit, attempt      int
	wal                 bool
	key, lastMAC, runID string
	failed              string
	fixed               []siteEntry
	hostKey             string
	program             os.FileInfo
	programHash         string
}

// A replacement executable requires an intentional new launch. Compare
// content as well as file identity, including on platforms with live rename.
func (p *restartPolicy) verifyProgram(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || !filepath.IsAbs(path) {
		return errRestartProgram
	}
	if p.program != nil && (!os.SameFile(p.program, info) || p.program.Size() != info.Size() || !p.program.ModTime().Equal(info.ModTime())) {
		return errRestartProgram
	}
	f, err := os.Open(path)
	if err != nil {
		return errRestartProgram
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return errRestartProgram
	}
	digest, err := copySiteBytes(ctx, io.Discard, f, info.Size())
	if err != nil || p.program != nil && digest != p.programHash {
		return errRestartProgram
	}
	p.program, p.programHash = info, digest
	return nil
}

func (p *restartPolicy) flags(fs *flag.FlagSet) {
	seen := false
	fs.Func("restart-limit", "maximum group relaunches after a running role exits (0..5, default 0)", func(raw string) error {
		value, err := strconv.Atoi(raw)
		if seen || err != nil || value < 0 || value > maxRestartLimit || strconv.Itoa(value) != raw {
			return errRestartOptions
		}
		seen = true
		p.limit = value
		return nil
	})
	fs.BoolFunc("recover-wal", "rehearse and apply committed WAL files after a supervised role exits", func(v string) error {
		if p.wal || v != "true" {
			return errRestartOptions
		}
		p.wal = true
		return nil
	})
}

// Called with the exclusive active-site lease. Never retry an initial
// failure, a rejected rehearsal or a failure while starting a new group.
func (p *restartPolicy) prepare(ctx context.Context, root, executable string, out io.Writer) (err error) {
	retry := p.failed != ""
	reason := "check_failed"
	defer func() {
		if err != nil && retry {
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				reason = "cancelled"
				err = nil
			}
			err = errors.Join(err, p.record(root, reason))
		}
	}()
	if retry {
		if p.attempt >= p.limit {
			return errRestartLimit
		}
		p.attempt++
		delay := time.Second << (p.attempt - 1)
		if err := p.record(root, "backoff"); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "%s 异常退出，所有托管角色已停止。等待 %d 秒后执行第 %d/%d 次离线核验。\n", p.failed, int(delay/time.Second), p.attempt, p.limit); err != nil {
			return err
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.verifyProgram(ctx, executable); err != nil {
		reason = "program_changed"
		return err
	}
	site, err := readLocalSite(root)
	if err != nil {
		return errRestartProfile
	}
	for _, role := range localRoles {
		if roleOwnership(root, role) != "unmanaged_or_stopped" {
			reason = "role_busy"
			return errSiteBusy
		}
	}
	release, err := reserveSite(site)
	if err != nil {
		reason = "port_busy"
		return errors.New("site listener unavailable; stop conflicting services before starting manually")
	}
	defer release()
	m, err := inspectSiteFiles(ctx, root, true)
	if err != nil {
		return errors.Join(errRestartScope, err)
	}
	if m.Schema != store.SchemaVersion {
		return errSiteVersion
	}
	configs, err := checkSiteFiles(root, m, true)
	if err != nil {
		return errors.Join(errRestartScope, err)
	}
	hub := configs["control"]
	tls := doctorReport{Passed: true}
	tls.inspectTLS(hub, configs["sensor"], configs["terminal"])
	if !tls.Passed {
		reason = "certificate_invalid"
		return errRestartProfile
	}
	fixed, hot, host := restartInputs(m)
	if retry {
		if !slices.Equal(p.fixed, fixed) || p.hostKey == "" || p.hostKey != host || m.source["sensor/outbox.db"] == nil || m.source["terminal/terminal-outbox.db"] == nil {
			reason = "profile_changed"
			return errRestartProfile
		}
	}
	if hot {
		if !retry || !p.wal {
			reason = "wal_blocked"
			return errRestartWAL
		}
		if err := p.record(root, "wal_rehearsal"); err != nil {
			return err
		}
		reason = "wal_failed"
		if err := recoverStoppedSite(ctx, root, io.Discard); err != nil {
			return err
		}
		if err := p.record(root, "wal_verified"); err != nil {
			return err
		}
	} else if err := validateSnapshotSite(ctx, root, m); err != nil {
		return errors.Join(errRestartScope, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !retry {
		history, err := loadRestartJournal(root, hub.AuditKey)
		if err != nil {
			return err
		}
		if p.checkLogin != nil {
			if err := p.checkLogin(p.programHash); err != nil {
				return err
			}
		}
		if p.preflightOnly {
			return nil
		}
		p.fixed, p.hostKey = fixed, host
		p.key, p.lastMAC, p.runID = hub.AuditKey, history.MAC, rand.Text()
	}
	if err := p.record(root, "starting"); err != nil {
		return err
	}
	p.failed = ""
	return nil
}

// Registered configuration, certificate files and optional static bundles
// are fixed during a run. Policy caches, queues and the control database
// evolve normally and are verified against their own schemas and bindings.
func restartInputs(m siteManifest) (fixed []siteEntry, hot bool, host string) {
	for _, e := range m.Files {
		if recoverableWAL(e.Name) && e.Size > 0 {
			hot = true
		}
		switch e.Name {
		case "terminal/ssh_host_ed25519_key":
			host = e.Hash
		case "control/" + restartFile, "control/control-backup-rehearsal.json", "terminal/policy-cache.json", "sensor/policy-cache.json", "terminal/terminal-health.json", "terminal/" + terminal.NodeBootFile:
		default:
			if strings.HasPrefix(e.Name, "control/service-accounts/") {
				continue
			}
			name := strings.TrimSuffix(strings.TrimSuffix(e.Name, "-wal"), "-shm")
			switch name {
			case "control/control.db", "control/operators.db", "sensor/outbox.db", "terminal/terminal-outbox.db", "control/trials.db", snapshotExternalLedger:
			default:
				fixed = append(fixed, e)
			}
		}
	}
	return
}

func (p *restartPolicy) ready(root string) error {
	data, err := readUpdateFile(filepath.Join(root, "terminal", "ssh_host_ed25519_key"), 64<<10)
	if err != nil {
		return errRestartProfile
	}
	hash := sha256.Sum256(data)
	clear(data)
	value := hex.EncodeToString(hash[:])
	if p.hostKey != "" && p.hostKey != value {
		return errRestartProfile
	}
	p.hostKey = value
	return p.record(root, "running")
}

func (p *restartPolicy) finish(ctx context.Context, root string, result error) error {
	switch {
	case result != nil:
		return errors.Join(result, p.record(root, "group_failed"))
	case ctx.Err() != nil || p.failed == "":
		return p.record(root, "cancelled")
	case p.attempt >= p.limit:
		return errors.Join(errRestartLimit, p.record(root, "limit_reached"))
	default:
		return p.record(root, "stopped_for_restart")
	}
}
