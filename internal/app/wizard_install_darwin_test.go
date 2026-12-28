package app

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWizardInstallDarwinQuarantine(t *testing.T) {
	p := newWizardInstallTest(t)
	const attribute = "com.apple.quarantine"
	const contents = "0081;00000000;Sahara test;"
	if err := unix.Setxattr(p.source, attribute, []byte(contents), 0); err != nil {
		t.Fatal("unable to create synthetic quarantine attribute")
	}
	if _, err := prepareWizardInstall(t.Context(), p.dir, p.source, p.digest); !errors.Is(err, errWizardInstallPolicy) {
		t.Fatal("accepted a quarantined source during the initial check")
	}
	if err := p.install(t.Context()); !errors.Is(err, errWizardInstallPolicy) {
		t.Fatal("accepted quarantine applied after the initial check")
	}
	var retained [128]byte
	n, err := unix.Getxattr(p.source, attribute, retained[:])
	if err != nil || string(retained[:n]) != contents {
		t.Fatal("source marking changed")
	}
	expectWizardInstallAbsent(t, p.dir)
}
