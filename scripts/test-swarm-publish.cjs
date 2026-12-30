"use strict";

// Offline console fixture. Browser requests are fulfilled in memory, with
// static files read from the local web tree. No controller or node runs.
const {chromium} = require("playwright");
const assert = require("node:assert/strict");
const path = require("node:path");
const root = path.resolve(__dirname,"../internal/control/web");
const ids = ["vpn","wiki","retail-pos-checkouts","metrics"];
const hash = "c".repeat(64);
const now = 1800000000;
const site = {
  plan:{revision:0,cards:[]}, reports:{},ready:{},nodes:[],now,
  max_nodes:20,max_services:24,service_limits:{},groups:{},
  catalog:ids.map(id=>({id,en:id,zh:id,path:"/"+id,mode:"snapshot",group:"business"}))
};
const card = {node:"sim",generation:3,services:ids,language:"auto",x:64,y:144};
const layers = ids.map((service,i)=>({node:"sim",service,layer:["edge","office","core","data"][i]}));
const links = ids.slice(1).map((id,i)=>({from:"sim/"+ids[i],to:"sim/"+id}));
const writes = [], errors = [];
let conflict = true, restriction = "", expansion = false, malformed = false;
const extra = "retail-order-packing";
site.catalog[2].business_resource = ids[2];
site.catalog.push({...site.catalog[2],id:extra,business_resource:extra,path:"/"+extra,zh:"零售订单装箱"});
const expanded = {...card,services:[...ids,extra]};
const delta = [{node:"sim",existing:true,services:[extra]}];
function preview(query) {
  const revision = site.plan.revision;
  if (expansion) {
    const base = {revision,industry:"commerce",templates:[{industry:"commerce",chain:["retail-pos-checkouts",extra]}],
      capacity:{available:1,required:2,minimum:1,effective:1,shortfall:1,targets:[{node:"sim",slots:1,reason:"assigned"}]},
      diff:{mode:"expand",chains:[["retail-pos-checkouts",extra]]}};
    if (site.plan.cards[0].services.includes(extra)) return {...base,ok:false,reason:"already_assigned",
      rollback_available:true,rollback_sha256:hash,diff:{...base.diff,mode:"complete",rollback:delta},capacity:null};
    if (query.get("service_limit")!=="1") return {...base,ok:false,reason:"insufficient_capacity",
      diff:{...base.diff,conflicts:[{node:"sim",service:extra,reason:"insufficient_capacity"}]}};
    return {...base,ok:true,reason:"ok",cards:[expanded],layers:[...layers,{node:"sim",service:extra,layer:"core"}],
      plan_sha256:hash,added:0,added_services:1,changed_nodes:1,capacity:{...base.capacity,required:1,shortfall:0},
      diff:{...base.diff,remaining:1,additions:malformed?[{...delta[0],services:["wrong"]}]:delta}};
  }
  if (!site.nodes.length) return {revision,ok:false,reason:"no_nodes"};
  if (restriction) return {revision,ok:false,reason:restriction};
  if (site.plan.cards.length) return {revision,ok:false,reason:"already_assigned",rollback_available:true,
    rollback_sha256:hash,current:{layers,links,industry:"commerce"}};
  return {revision,ok:true,reason:"ok",industry:"commerce",cards:[card],plan_sha256:hash,added:1,added_services:4,layers,links};
}
async function handle(route) {
  const req = route.request(), url = new URL(req.url()), p = url.pathname;
  if (url.origin!=="https://console.invalid") return route.abort();
  if (p==="/") return route.fulfill({path:path.join(root,"index.html")});
  if (p.startsWith("/assets/")) return route.fulfill({path:path.join(root,p.slice(8))});
  if (p!=="/api/v1/swarm") return route.fulfill({json:{items:[],records:[],configured:false,enabled:false,audit_valid:false}});
  if (req.method()==="GET") return route.fulfill({json:url.searchParams.get("view")==="auto" ? preview(url.searchParams) : site});
  const change = req.postDataJSON();
  writes.push(change);
  if (conflict) return route.fulfill({status:409,json:{error:"swarm_conflict"}});
  const rollback = change.action==="auto_rollback";
  site.previous = site.plan;
  if (expansion) {
    site.plan = {revision:site.plan.revision+1,cards:[rollback?card:expanded]};
    return route.fulfill({json:{ok:true,revision:site.plan.revision,plan_sha256:hash,added:0,added_services:rollback?0:1}});
  }
  site.plan = {revision:site.plan.revision+1,cards:rollback?[]:[card]};
  return route.fulfill({json:{ok:true,revision:site.plan.revision,plan_sha256:hash,added:rollback?0:1,added_services:rollback?0:4}});
}

(async()=>{
  const browser = await chromium.launch({channel:"msedge",headless:true});
  try {
    const page = await browser.newPage({viewport:{width:1366,height:900},locale:"zh-CN",reducedMotion:"reduce",serviceWorkers:"block"});
    page.on("pageerror",e=>errors.push(e.message));
    page.setDefaultTimeout(6000);
    await page.route("**/*",handle);
    await page.goto("https://console.invalid/#work/swarm");
    await page.fill("#token","simulation-only-".repeat(3));
    await page.click("#login-form button");
    const ui = page.locator("#sw-auto-publish");
    const button = name=>ui.getByRole("button",{name,exact:true});
    const click = name=>button(name).click();
    const wait = text=>ui.getByText(text,{exact:false}).first().waitFor();
    const shot = async name=>{
      if (process.argv[2]) await ui.screenshot({path:path.join(process.argv[2],name+".png")});
    };
    const reload = ()=>page.evaluate(()=>swarmConsole.reload(true));
    await ui.locator("summary").filter({hasText:"另建独立站点"}).click();
    await wait("sahara setup-auto --start-publish");
    await shot("new-site");
    site.nodes.push({id:"sim",label:"SIM",registration:"active",registration_version:3,desired_policy:{mode:"normal"},
      services:[{name:"http",state:"ready",policy_status:"matched",reported_at:now}]});
    site.service_limits.sim = 4;
    restriction = "approval_required";
    await reload();
    await wait("本站要求审批");
    assert.equal(await button("一键生成并发布").count(),0);
    restriction = "";
    await click("重新预检");
    await wait("预检通过");
    await ui.locator("summary").filter({hasText:"查看发布计划"}).click();
    await wait("sim / vpn → sim / wiki");
    for (const width of [1366,375]) {
      await page.setViewportSize({width,height:850});
      assert(await ui.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
      await shot("plan-"+width);
    }
    await page.setViewportSize({width:1366,height:900});
    await click("在画布微调");
    await page.locator("#sw-card-0").waitFor();
    assert(await button("一键生成并发布").isDisabled());
    await page.click("#sw-undo");
    assert.equal(writes.length,0);
    await click("一键生成并发布");
    await wait("方案或修订已变化");
    assert.equal(writes.length,1);
    conflict = false;
    await click("重新预检");
    await click("一键生成并发布");
    await wait("已发布 v1");
    assert.match(await page.locator("#sw-metrics").innerText(),/部署回执\s+0 \/ 1/);
    await shot("published");
    site.reports.sim = {at:now,revision:1,generation:3,checks:true,counts:{}};
    site.ready.sim = true;
    await reload();
    assert.match(await page.locator("#sw-metrics").innerText(),/就绪节点\s+1 \/ 1/);
    await page.click("#sw-live");
    await click("回退本次发布");
    await click("取消");
    assert.equal(writes.length,2);
    await click("回退本次发布");
    await click("确认回退");
    await wait("已提交回退 v2");
    const request = {action:"auto",expected:0,confirm:true,plan_sha256:hash};
    assert.deepEqual(writes,[request,request,{...request,action:"auto_rollback",expected:1}]);
    expansion = malformed = true;
    site.plan = {revision:3,cards:[card]};
    site.service_limits.sim = 5;
    await reload();
    await wait("最小方案需新增 1 个实例");
    await shot("minimum");
    await click("按最小上限预检");
    await wait("未取得当前版本");
    assert.equal(await button("一键生成并发布").count(),0);
    malformed = false;
    await click("重新预检");
    await wait("原节点追加 · 4 → 5");
    await wait("本次未纳入的业务链 1");
    await shot("expansion");
    await page.setViewportSize({width:375,height:850});
    assert(await ui.evaluate(el=>el.scrollWidth<=el.clientWidth+1));
    await shot("expansion-mobile");
    await click("一键生成并发布");
    await wait("已发布 v4");
    await click("回退本次发布");
    await wait("保留原分配 · 5 → 4");
    await shot("undo-expansion");
    await click("确认回退");
    await wait("已提交回退 v5");
    assert.deepEqual(writes.slice(3),[{...request,expected:3,service_limit:1},{...request,action:"auto_rollback",expected:4}]);
    assert.deepEqual(site.plan.cards,[card]);
    // One expired peer must not cancel an unrelated, still valid pair.
    for (const id of ["old","fresh","waiting"]) site.nodes.push({...site.nodes[0],id});
    const shared = {state:"shared",reason:"shared",at:now-4,expires_at:now-1,peers:["sim"]};
    site.ledger_scopes = {
      sim:{...shared,peers:["old","fresh"],peer_expires_at:{old:now-1,fresh:now+15}},
      old:{...shared,peer_expires_at:{sim:now-1}},
      fresh:{...shared,expires_at:now+15,peer_expires_at:{sim:now+15}},
      waiting:{state:"alone",reason:"one_way",at:now-4,expires_at:now+15,peers:[]}
    };
    await reload();
    await page.click("#sw-business");
    const scope = id=>page.locator('.sw-business-dialog [data-scope-node="'+id+'"]');
    assert.match(await scope("sim").innerText(),/同域确认 · fresh/);
    assert.match(await scope("old").innerText(),/确认已过期/);
    assert.match(await scope("waiting").innerText(),/仅单向回执/);
    await page.keyboard.press("Escape");
    site.ledger_scopes.fresh.peer_expires_at.sim = now-1;
    await reload();
    await page.click("#sw-business");
    assert.doesNotMatch(await scope("sim").innerText(),/同域确认/);
    assert.deepEqual(errors,[]);
    console.log("Swarm publish, review, conflict, acknowledgements and rollback passed.");
  } finally {
    await browser.close();
  }
})().catch(e=>{console.error(e);process.exitCode=1;});
