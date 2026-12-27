package app

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const retiredPrefix = ".sahara-retired-"

var (
	errSiteRetired    = errors.New("site disabled; use site-retire verify and site-retire enable with the matching archive and key")
	errRetireMarker   = errors.New("site retirement marker is invalid or inaccessible; preserve the site and verify the original encrypted backup separately")
	errRetireState    = errors.New("unexpected site state; check and disable require an active site, verify and enable require a disabled site")
	errRetireSnapshot = errors.New("the encrypted archive or its key could not be verified; check the original pair using site-snapshot verify")
	errRetireMismatch = errors.New("archive does not match this site or retirement marker; use a fresh archive before disabling or the original verified pair when enabling")
	errRetireOffline  = errors.New("cannot prove the site is offline; stop all three roles and maintenance tasks, check loopback ports and run doctor")
	errRetireDelivery = errors.New("undelivered observations or non-final notifications remain; review storage check, restore delivery and confirm all lanes before retiring")
	errRetireVersion  = errors.New("site or archive schema differs from this program; use the matching release or perform a staged site-upgrade while active")
)

func (r *doctorReport) expiredWhileDisabled(leaf *x509.Certificate, options x509.VerifyOptions) bool {
	now := time.Now()
	if r.retiredTLSAt.IsZero() || !r.retiredTLSAt.Before(now) {
		return false
	}
	options.CurrentTime = r.retiredTLSAt
	chains, err := leaf.Verify(options)
	if err != nil {
		return false
	}
	for _, chain := range chains {
		for _, cert := range chain {
			if cert.NotAfter.Before(now) {
				return true
			}
		}
	}
	return false
}

func siteRetirementMarker(root string) (string, error) {
	dir, err := os.Open(root)
	if err != nil {
		return "", errRetireMarker
	}
	defer dir.Close()
	names, err := dir.Readdirnames(maxSnapshotFiles + 1)
	if err != nil || len(names) > maxSnapshotFiles {
		return "", errRetireMarker
	}
	marker := ""
	for _, name := range names {
		if !strings.HasPrefix(strings.ToLower(name), retiredPrefix) {
			continue
		}
		code, ok := strings.CutPrefix(name, retiredPrefix)
		raw, err := hex.DecodeString(code)
		if marker != "" || !ok || err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != code {
			return "", errRetireMarker
		}
		path := filepath.Join(root, name)
		if privatefile.CheckDirectory(path) != nil {
			return "", errRetireMarker
		}
		f, err := os.Open(path)
		if err != nil {
			return "", errRetireMarker
		}
		_, err = f.Readdirnames(1)
		if f.Close() != nil || !errors.Is(err, io.EOF) {
			return "", errRetireMarker
		}
		marker = name
	}
	return marker, nil
}

func requireSiteActive(root string) error {
	marker, err := siteRetirementMarker(root)
	if err != nil {
		return err
	}
	if marker != "" {
		return errSiteRetired
	}
	return nil
}
