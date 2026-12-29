package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"io"
	"strconv"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

type deliveryPackage struct {
	Source   string                      `json:"source"`
	Format   string                      `json:"format"`
	Site     string                      `json:"site_public_hex"`
	Receiver string                      `json:"receiver_public_hex"`
	Records  []enterprise.DeliveryRecord `json:"records"`
}

func decodeDelivery(in io.Reader) (deliveryPackage, error) {
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	var pkg deliveryPackage
	if err != nil || enterprise.Decode(bytes.NewReader(raw), &pkg) != nil || pkg.Source != "synthetic" || pkg.Format != enterprise.DeliveryFormat {
		return deliveryPackage{}, enterprise.ErrDelivery
	}
	// Preserve casework's exact field and signature representation when
	// dispatching a nested bundle. In particular aliases and omitted zero
	// fields must not become valid by round-tripping through typed structs.
	var tree any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&tree) != nil {
		return deliveryPackage{}, enterprise.ErrDelivery
	}
	got, err := canonical.Marshal(tree)
	expected, e := canonical.Marshal(pkg)
	if err != nil || e != nil || !bytes.Equal(got, expected) {
		return deliveryPackage{}, enterprise.ErrDelivery
	}
	return pkg, nil
}

func runDelivery(args []string, in io.Reader, out io.Writer) int {
	if len(args) < 2 || len(args[1]) != 1 {
		return 2
	}
	slot, err := strconv.Atoi(args[1])
	if err != nil || slot < 1 || slot > 6 {
		return 2
	}
	var envelope deliveryPackage
	var site, recipient ed25519.PublicKey
	var issuer, receiver ed25519.PrivateKey
	switch args[0] {
	case "export", "unsigned", "demo":
		if len(args) != 2 {
			return 2
		}
		site, issuer, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return 2
		}
		recipient, receiver, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return 2
		}
	case "verify", "page":
		if len(args) != 4 || len(args[2]) != 64 || len(args[3]) != 64 || args[2] == args[3] {
			return 2
		}
		site, err = hex.DecodeString(args[2])
		if err != nil || hex.EncodeToString(site) != args[2] {
			return 2
		}
		recipient, err = hex.DecodeString(args[3])
		if err != nil || hex.EncodeToString(recipient) != args[3] {
			return 2
		}
		envelope, err = decodeDelivery(in)
		if err != nil || envelope.Site != args[2] || envelope.Receiver != args[3] {
			return 2
		}
	default:
		return 2
	}
	lab, err := enterprise.NewDeliveryLaboratory(slot)
	if err != nil {
		return 2
	}
	if issuer != nil {
		envelope = deliveryPackage{Source: "synthetic", Format: enterprise.DeliveryFormat, Site: hex.EncodeToString(site), Receiver: hex.EncodeToString(recipient)}
		envelope.Records, err = lab.Export(issuer)
		if err != nil {
			return 2
		}
		if args[0] != "unsigned" {
			envelope.Records, err = lab.Countersign(envelope.Records, site, receiver)
			if err != nil {
				return 2
			}
		}
	}
	report, err := lab.Verify(envelope.Records, site, recipient)
	if err != nil {
		return 2
	}
	switch args[0] {
	case "export", "unsigned":
		if json.NewEncoder(out).Encode(envelope) != nil {
			return 2
		}
		return 0
	case "page":
		if deliveryPage(out, report) != nil {
			return 2
		}
	default:
		if json.NewEncoder(out).Encode(report) != nil {
			return 2
		}
	}
	if report.Pending != 0 {
		return 1
	}
	return 0
}

// The local HTML contains only data that the independent replay produced.
// It has no scripts, outbound links, remote assets or state transitions.
func deliveryPage(out io.Writer, r enterprise.DeliveryReport) error {
	page, err := template.New("case").Funcs(template.FuncMap{"projection": func(v enterprise.DeliveryView) (string, error) {
		raw, err := json.MarshalIndent(v, "", "  ")
		return string(raw), err
	}}).Parse(`<!doctype html>
<html lang="zh-CN"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>合成案卷核验</title><style>body{max-width:68rem;margin:auto;padding:1rem;font:16px/1.55 system-ui;color:#162c40;background:#f6f8fa}article{margin:1.25rem 0;padding:1rem;background:white;border-left:4px solid #37647a}summary{cursor:pointer;font-weight:600}details{padding:.5rem}pre,code{overflow-wrap:anywhere;white-space:pre-wrap}li{font-family:monospace}h1,h2{line-height:1.25}</style>
<main><h1>合成案卷核验</h1><p>{{.Scope.Region}} / {{.Scope.Site}} · 模拟时钟 · 仅限本地演练</p>
<p>合成签收 {{.Signed}}　待签收 {{.Pending}}　证据不足 {{.Held}}</p>
{{range .Cases}}<article><h2>{{(index .Views 0).Scenario}}</h2>
<p>当前签收状态 <code>{{.State}}</code></p>
{{range .Views}}<details open><summary>材料修订 {{.Version}} · {{.Known}} 毫秒 UTC</summary>
<p>事实记录 {{len .Events}} 条，业务回执 {{.Receipts}} 条，重投 {{.Replayed}} 条</p>
<p>复算结论 <code>{{.Conclusion}}</code></p>
<p>缺口 {{len .Gaps}} 项</p><ul>{{range .Gaps}}<li>{{.Code}} · {{.Event}}</li>{{end}}</ul>
<details><summary>查看事件、业务修订与完整复算记录</summary><pre>{{projection .}}</pre></details>
</details>{{end}}</article>{{end}}</main></html>`)
	if err != nil {
		return err
	}
	return page.Execute(out, r)
}
