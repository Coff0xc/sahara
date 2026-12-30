"use strict";

// Offline console regression. All browser requests terminate in synthetic
// fixtures. Optional first argument is a directory for screenshots.
const {chromium} = require("playwright");
const assert = require("node:assert/strict");
const path = require("node:path");
const fs = require("node:fs");
const root = path.resolve(__dirname,"../internal/control/web");
const output = process.argv[2];
const groups = ["manufacturing","logistics","hospitality","support","commerce","operations"];
const now = 1798761600;
function plan(version) {
  const scene = {version,start_unix:now-360,seed:493+version,tick_seconds:60,
    industries:groups.map((group,i)=>({group,demand:[54+version,50,30,35,70,40][i],capacity:[66,60,42,50,85,60][i]})),
    events:[{group:"commerce",kind:"surge",tick:0,duration:8,percent:40},
      {group:"logistics",kind:"surge",tick:2,duration:8,percent:25,parent:1},
      {group:"support",kind:"surge",tick:5,duration:6,percent:15,parent:2}]};
  if (version===4) for (const item of scene.industries) Object.assign(item,{variant:2,review_percent:30});
  return {scene,model:"SIM-LOCAL",call_id:"SIM-CALL-"+version,generated_at:now-360,automatic:false,based_on_version:version-1,
    review_hour:version===4?{logistics:[1,3,2]}:null,committed_hour:{logistics:[1,4,0]},
    observed_hour:{manufacturing:[4,2,0],logistics:[5,3,1]}};
}
const history = [plan(3)];
const data = {revision:4,active:history[0].scene,configured:true,distribution_revision:4,history,refresh_minutes:0,
  current_tick:6,daily_limit:200,daily_used:8,deployed:{manufacturing:1,logistics:1,hospitality:1,support:1,commerce:0,operations:0},
  committed_hour:{logistics:[2,4,0]},review_hour:{logistics:[3,1,0]},
  pulses:Object.fromEntries(history[0].scene.industries.map(({group,capacity,demand},i)=>{
    const load = [57,63,30,40,98,40][i];
    return [group,{demand:load,capacity,completed:Math.min(load,capacity),backlog:[0,15,0,0,91,0][i],kind:load===demand?"steady":"surge"}];
  })),
  last_attempt:{at:now-360,reason:"accepted",call_id:"SIM-CALL-3",model:"SIM-LOCAL",reserved:true,usage_state:"complete",usage:{total_tokens:853},price:"0.003 USD"}};
const ids = ["factory-production-output","coldchain-crossdock","hospitality-room-inventory","gov-service-requests","separate"];
const swarm = {now,plan:{revision:8,cards:[]},nodes:[],reports:{},ready:{},groups:{},max_services:24,max_nodes:20,
  catalog:ids.map((id,i)=>({id,group:i===4?"fulfillment":"business",zh:id,en:id,path:"/"+id,mode:"snapshot"}))};
Object.assign(swarm.catalog[1],{zh:"冷链越库",scene_group:"logistics",business_resource:ids[1]});
swarm.business_profiles = {[ids[1]]:{object:"越库单",capacity:80,unit:"件",steps:["受理","复核"]}};
for (let i=0;i<2;i++) {
  const id = "sim-"+(i+1);
  swarm.nodes.push({id,label:"SIM "+(i+1),registration:"active",registration_version:2,services:[],desired_policy:{mode:"normal"}});
  swarm.plan.cards.push({node:id,generation:2,x:i*230,y:120,services:ids.slice(i*2,i?5:2),language:"auto"});
  swarm.reports[id] = {generation:2,revision:8,at:now-(i?34:3),scene:{revision:4,version:3,tick:6},counts:{}};
}
(async()=>{
  const browser = await chromium.launch({channel:"msedge",headless:true});
  const errors = [], writes = [], impacts = [];
  let conflict = false;
  try {
    const page = await browser.newPage({viewport:{width:1440,height:900},locale:"zh-CN",reducedMotion:"reduce"});
    page.setDefaultTimeout(4500);
    page.on("pageerror",e=>errors.push(e.message));
    await page.route("**/*",route=>{
      const req = route.request(), url = new URL(req.url()), p = url.pathname;
      if (url.origin!=="https://console.invalid") return route.abort();
      if (p==="/") return route.fulfill({path:path.join(root,"index.html")});
      if (p.startsWith("/assets/")) return route.fulfill({path:path.join(root,p.slice(8))});
      if (p==="/api/v1/swarm") return route.fulfill({json:url.searchParams.has("light")?
        {...swarm,catalog:undefined,business_profiles:undefined}:swarm});
      if (p==="/api/v1/scenes" && url.searchParams.get("view")==="impact") {
        assert.equal(req.method(),"GET");
        const query = Object.fromEntries(url.searchParams);
        impacts.push(query);
        const tick = Number(query.tick);
        const sample = version=>({version,variant:version===4?2:0,review_percent:version===4?30:0,
          quantity:8,review:version===4,state:version===4?"待复核":"已受理",
          preferences:[{label:"模拟温区（℃）",value:version===4?"2至8":"15至25"}]});
        if (tick===7) return route.fulfill({status:422,json:{error:"sample_unavailable"}});
        return route.fulfill({json:{resource:query.resource,tick,group:"logistics",
          base:sample(Number(query.base)),candidate:sample(Number(query.version))}});
      }
      if (p==="/api/v1/scenes" || p==="/api/v1/scenes/generate") {
        if (req.method()!=="GET") {
          const payload = req.postDataJSON();
          writes.push([req.method(),payload]);
          if (conflict || payload.revision!==data.revision) return route.fulfill({status:409,json:{error:"scene_conflict"}});
          data.revision++;
          if (p.endsWith("/generate")) {
            history.unshift(plan(4));
            data.daily_used++;
            data.last_attempt.call_id="SIM-CALL-4";
          } else {
            data.active = history.find(h=>h.scene.version===payload.version)?.scene || null;
            data.distribution_revision = data.revision;
            data.refresh_minutes = payload.refresh_minutes;
          }
        }
        return route.fulfill({json:data});
      }
      return route.fulfill({json:{enabled:false,configured:false,records:[],items:[],audit_valid:false}});
    });
    await page.goto("https://console.invalid/#work/model-access");
    await page.fill("#token","simulation-only-".repeat(3));
    await page.click("#login-form button");
    const dialog = page.locator("#scene-operations");
    const click = name=>dialog.getByRole("button",{name,exact:true}).click();
    const shot = async name=>{
      if (!output) return;
      fs.mkdirSync(output,{recursive:true});
      await page.screenshot({path:path.join(output,name+".png")});
    };
    await page.click("#model-access-tasks [data-destination=swarm]");
    await dialog.getByText("2 / 4",{exact:true}).waitFor();
    await shot("activity");
    for (const [width,height] of [[375,812],[390,844],[768,1024],[1366,768],[1920,1080]]) {
      await page.setViewportSize({width,height});
      assert(await dialog.evaluate(el=>[el,...el.querySelectorAll("section,nav,header,.table-scroll")].every(x=>x.scrollWidth<=x.clientWidth+1)));
      if (width===390 || width===768) await shot("activity-"+width);
    }
    await page.setViewportSize({width:1440,height:900});
    await click("实例确认");
    await dialog.getByText("回执过期").waitFor();
    await shot("receipts");
    await click("生成新预览");
    await click("取消");
    assert.equal(writes.length,0);
    await click("生成新预览");
    await click("确认生成");
    await dialog.locator("select").waitFor();
    assert.equal(data.active.version,3);
    assert.equal(writes[0][0],"POST");
    assert.match(writes[0][1].request_id,/^[a-f0-9-]{36}$/);
    assert.deepEqual(Object.keys(writes[0][1]).sort(),["request_id","revision"]);
    await dialog.getByText("21–100 / 2–5 / 0",{exact:true}).waitFor();
    await dialog.getByText("101+ / 6–20 / 1",{exact:true}).waitFor();
    await shot("compare");
    await click("查看生成依据");
    await dialog.getByText("隔离档较高 · 下限 25%").waitFor();
    assert.equal(await dialog.getByText("无复核依据",{exact:true}).count(),5);
    await dialog.getByText("1 / 6–20 / 2–5",{exact:true}).waitFor();
    await dialog.getByText("隔离档较高 · 下限 25%").scrollIntoViewIfNeeded();
    await shot("review-evidence");
    await click("办理试算");
    await dialog.getByText("先复核数量").waitFor();
    assert.deepEqual(impacts[0],{view:"impact",version:"4",base:"3",tick:"6",resource:ids[1]});
    await dialog.getByText("15至25",{exact:true}).waitFor();
    await dialog.getByText("2至8",{exact:true}).waitFor();
    await shot("impact");
    await page.setViewportSize({width:375,height:812});
    assert(await dialog.evaluate(el=>[el,...el.querySelectorAll("section,nav,form,.table-scroll")].every(x=>x.scrollWidth<=x.clientWidth+1)));
    await shot("impact-mobile");
    await dialog.getByText("2至8",{exact:true}).scrollIntoViewIfNeeded();
    await shot("impact-result-mobile");
    await dialog.getByLabel("时间片",{exact:true}).fill("7");
    await click("同条件试算");
    await dialog.getByText(/该入口无法试算/).waitFor();
    assert.equal(await dialog.getByText("先复核数量").count(),0);
    await dialog.getByLabel("时间片",{exact:true}).fill("8");
    await dialog.getByLabel("对照版本",{exact:true}).selectOption("0");
    await dialog.getByText(/默认合成进件规则/).waitFor();
    assert.equal(writes.length,1);
    await page.setViewportSize({width:1440,height:900});
    await click("核对启停");
    await dialog.locator("input").fill("59");
    await click("核对激活 v4");
    assert.equal(writes.length,1);
    await dialog.locator("input").fill("120");
    await click("核对激活 v4");
    await click("确认变更");
    await dialog.getByText("版本未同步").first().waitFor();
    assert.deepEqual(writes[1],["PUT",{revision:5,version:4,refresh_minutes:120}]);
    await click("办理试算");
    await dialog.getByText("先复核数量").waitFor();
    assert.deepEqual(impacts.at(-1),{...impacts[0],tick:"8"});
    await click("调用与费用");
    await dialog.getByText("0.003 USD").waitFor();
    await shot("cost");
    await click("版本与启停");
    await click("停用当前版本");
    await click("确认变更");
    await dialog.getByText("控制端已更新",{exact:false}).waitFor();
    assert.deepEqual(writes[2],["PUT",{revision:6,version:0,refresh_minutes:0}]);
    conflict=true;
    await click("生成新预览");
    await click("确认生成");
    await dialog.getByText(/修订有变化/).waitFor();
    assert.equal(writes.length,4);
    await page.keyboard.press("Escape");
    await page.click("#model-access-tasks [data-destination=assistant]");
    await page.fill("#ask-input","/swarm-status AI 业务场景");
    await page.press("#ask-input","Enter");
    await page.click('[data-kind="scenes"]');
    await dialog.getByText("尚未激活 AI 场景").waitFor();
    await click("关闭");
    await page.click(".nav-button[data-tab=swarm]");
    await page.click("#sw-scenes");
    await dialog.getByText("尚未激活 AI 场景").waitFor();
    await page.goBack();
    await dialog.waitFor({state:"detached"});
    assert.equal(writes.length,4);
    assert.deepEqual(errors,[]);
    console.log("PASS: preview, schedule, receipts, usage, stop, conflict, assistant, swarm, cleanup, six viewports");
  } finally {
    if (errors.length) console.error(errors);
    await browser.close();
  }
})().catch(error=>{console.error(error);process.exitCode=1;});
