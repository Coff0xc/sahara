package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCaseComparePage(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the offline comparison browser check")
	}
	dir := siteSnapshotFolder(t)
	f := syntheticCaseExports(t)
	mismatch := f
	mismatch.right = f.other
	pages := []string{}
	for _, lang := range []string{"zh", "en"} {
		name := filepath.Join(dir, lang+".case-compare.html")
		f.command(t, nil, "--language", lang, "--html", name)
		pages = append(pages, name)
		name = filepath.Join(dir, lang+"-blocked.case-compare.html")
		mismatch.command(t, errCaseCompareMismatch, "--language", lang, "--html", name)
		pages = append(pages, name)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	args := []string{"-I", "-B", "-X", "utf8", "-c", `
import os,sys
from pathlib import Path
from playwright.sync_api import sync_playwright

with sync_playwright() as runner:
    browser=runner.chromium.launch(executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking","--disable-component-update","--disable-sync",
              "--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND"])
    try:
        for width in [1440,390]:
            mobile=width<600
            context=browser.new_context(viewport={"width":width,"height":900},is_mobile=mobile,
                has_touch=mobile,java_script_enabled=False,service_workers="block",offline=True)
            context.route("**/*",lambda route:route.abort())
            page=context.new_page()
            page.set_default_timeout(4000)
            requests=[]
            page.on("request",lambda request:requests.append(request.url))
            for i,path in enumerate(sys.argv[1:]):
                en=i>=2
                blocked=i%2==1
                body=Path(path).read_text(encoding="utf8")
                page.set_content(body)
                assert page.locator("html").get_attribute("lang")==("en" if en else "zh-CN")
                assert page.locator("html").evaluate("e => e.scrollWidth<=window.innerWidth")
                assert page.locator("script,iframe,link,img,a,form,object").count()==0
                assert page.locator("meta[http-equiv='Content-Security-Policy']").count()==1
                assert "hidden-case-text" not in body and "snapshot_sha256" not in body
                if blocked:
                    assert page.locator("article,table,section").count()==0
                    assert ("Different case references" if en else "案件编号不同") in page.locator("aside").inner_text()
                    continue
                assert page.locator("article").count()==2
                a,b=[page.locator("article").nth(j).bounding_box() for j in range(2)]
                if mobile:
                    assert a["x"]==b["x"] and a["y"]<b["y"]
                else:
                    assert a["x"]<b["x"] and a["y"]==b["y"]
                assert page.locator("#evidence tbody tr").count()==9
                assert page.locator("#evidence tbody tr").nth(0).locator("td").all_inner_texts()==["2","1","1","1","0"]
                assert page.locator("#evidence tbody tr").nth(2).locator("td").all_inner_texts()==["1","0","0","1","0"]
                assert ("Review evidence unavailable" if en else "复核证据不可用") in page.locator("#gaps").inner_text()
                review=page.locator("#reviews .list li").inner_text()
                for token in ["E2","R2","R3","Association withdrawn" if en else "撤回人工关联"]:
                    assert token in review
                assert page.locator("#changes tbody tr").count()==1
                assert ("Not included" if en else "未收录") in page.locator("#changes tbody tr").inner_text()
                assert ("unsigned" if en else "未签名") in page.locator("footer").inner_text()
                if mobile:
                    region=page.locator("#changes .bands")
                    assert region.evaluate("e => e.scrollWidth>e.clientWidth")
                    region.evaluate("e => e.scrollLeft=e.scrollWidth")
                    assert region.locator("thead th").last.bounding_box()["x"]<width
            assert not requests,requests
            context.close()
    finally:
        browser.close()
`}
	cmd := exec.CommandContext(ctx, python, append(args, pages...)...)
	configureSiteCommand(cmd)
	cmd.Dir, cmd.Env = dir, offlineBrowserEnv(t, dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline case comparison browser: %v\n%s", err, out)
	}
}
