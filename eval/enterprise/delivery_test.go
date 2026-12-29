package main

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestDeliveryCLIPageMatchesReplayAndExport(t *testing.T) {
	var output bytes.Buffer
	if runDelivery([]string{"export", "1"}, nil, &output) != 0 {
		t.Fatal("export")
	}
	raw := output.String()
	var pkg deliveryPackage
	if json.Unmarshal(output.Bytes(), &pkg) != nil || len(pkg.Records) != 12 {
		t.Fatal("export format")
	}
	if strings.Contains(raw, "private") || strings.Contains(raw, "credential") {
		t.Fatal("unexpected material")
	}
	check := func(mode string, want int) string {
		t.Helper()
		output.Reset()
		if code := runDelivery([]string{mode, "1", pkg.Site, pkg.Receiver}, strings.NewReader(raw), &output); code != want {
			t.Fatalf("mode %s exit %d", mode, code)
		}
		return output.String()
	}
	var report enterprise.DeliveryReport
	if json.Unmarshal([]byte(check("verify", 0)), &report) != nil || len(report.Cases) != 12 || report.Signed != 5 || report.Pending != 0 || report.Held != 7 || report.FieldAuthorized {
		t.Fatal("report")
	}
	page := check("page", 0)
	if strings.Contains(page, "<script") || strings.Count(page, "<article>") != 12 {
		t.Fatal("page")
	}
	sections := strings.Split(page, "<pre>")[1:]
	seen := 0
	for i, item := range report.Cases {
		for j, view := range item.Views {
			if seen >= len(sections) {
				t.Fatal("missing view")
			}
			body, _, found := strings.Cut(sections[seen], "</pre>")
			var displayed enterprise.DeliveryView
			if !found || json.Unmarshal([]byte(html.UnescapeString(body)), &displayed) != nil {
				t.Fatal("page view")
			}
			a, _ := json.Marshal(displayed)
			b, _ := json.Marshal(view)
			c, _ := json.Marshal(pkg.Records[i].Views[j])
			if !bytes.Equal(a, b) || !bytes.Equal(b, c) {
				t.Fatal("view mismatch", i, j)
			}
			seen++
		}
	}
	if seen != 16 || len(sections) != seen {
		t.Fatal("unexpected number of views", seen)
	}
	t.Logf("verified views=%d cases=%d signed=%d held=%d bytes=%d", seen, len(report.Cases), report.Signed, report.Held, len(raw))
	pkg.Records[0].Receipt = nil
	noReceipt, _ := json.Marshal(pkg)
	raw = string(noReceipt)
	if json.Unmarshal([]byte(check("verify", 1)), &report) != nil || report.Signed != 4 || report.Pending != 1 || report.Cases[0].State != "awaiting_signature" {
		t.Fatal("missing receipt passed")
	}
	for _, bad := range []string{
		raw + raw, strings.Replace(raw, "site_public_hex", "SITE_PUBLIC_HEX", 1),
		strings.Replace(raw, "case-purchase-01", "case-purchase-03", 1),
		strings.Replace(raw, `"source":"synthetic"`, `"source":"synthetic","source":"synthetic"`, 1),
		strings.Replace(raw, "synthetic", "external", 1),
		strings.Repeat(" ", 1<<20) + raw,
	} {
		output.Reset()
		if runDelivery([]string{"verify", "1", pkg.Site, pkg.Receiver}, strings.NewReader(bad), &output) != 2 || output.Len() != 0 {
			t.Fatal("accepted altered or ambiguous input")
		}
	}
	for _, a := range [][]string{{"verify", "1", pkg.Receiver, pkg.Site}, {"verify", "2", pkg.Site, pkg.Receiver}, {"verify", "1", pkg.Site, pkg.Site}, {"verify", "1"}, {"demo", "7"}, {"other", "2"}} {
		if runDelivery(a, strings.NewReader(raw), io.Discard) != 2 {
			t.Fatal("accepted invalid command")
		}
	}
}
