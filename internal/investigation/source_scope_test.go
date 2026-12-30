package investigation

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Coff0xc/sahara/internal/privacy"
)

func TestSourceGuard(t *testing.T) {
	f := newAssessmentFixture(t)
	ctx := t.Context()
	v := NewWithSourceGuard(f.database, nil, "fixture")
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		scope, err := v.sourceScope(ctx, nil, "", "", []string{privacy.Digest("fixture", "source-v1:"+ip, 32)})
		if err != nil || scope != "loopback" {
			t.Fatal("missed loopback")
		}
	}
	for i := 0; i < 20; i++ {
		f.obs.SessionKey = fmt.Sprintf("%064x", i+1)
		f.interact(t, "root")
	}
	analysis, err := v.Analysis(ctx, f.id)
	if err != nil || analysis["source_scope"] != "concentrated" {
		t.Fatalf("source scope %v, %v", analysis["source_scope"], err)
	}
	change := ContainmentChange{TTLSeconds: 900}
	if _, err := v.Contain(ctx, f.id, change); !errors.Is(err, ErrSharedSource) {
		t.Fatalf("unreviewed containment: %v", err)
	}
	change.AcknowledgeShared = true
	if _, err := v.Contain(ctx, f.id, change); err != nil {
		t.Fatal(err)
	}
	if err := v.Release(ctx, f.id); err != nil {
		t.Fatal(err)
	}
	f.obs.PeerRef = privacy.Digest("fixture", "127.0.0.1", 24)
	f.obs.SessionKey = fmt.Sprintf("%064x", 21)
	f.interact(t, "root")
	analysis, err = v.Analysis(ctx, f.id)
	if err != nil || analysis["source_scope"] != "loopback" {
		t.Fatalf("legacy loopback scope %v, %v", analysis["source_scope"], err)
	}
	if _, err := v.Contain(ctx, f.id, change); !errors.Is(err, ErrSharedSource) {
		t.Fatalf("acknowledgement bypassed loopback protection: %v", err)
	}
}
