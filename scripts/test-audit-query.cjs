// Offline DOM fixture. Run the actual audit panel code against delayed pages.
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const web = path.join(__dirname,"../internal/control/web");
const app = fs.readFileSync(path.join(web,"app.js"),"utf8");
const html = fs.readFileSync(path.join(web,"index.html"),"utf8");
const code = app.slice(app.indexOf("let auditGeneration"),app.indexOf("async function refresh()"));
const elements = new Map();
const node = (tag,text="") => ({
  tag,textContent:text,children:[],value:"",
  addEventListener(event,handler){ this[event] = handler; },
  append(...items){ this.children.push(...items); },
  replaceChildren(...items){ this.children = items; },
  reset(){ for (const item of elements.values()) item.value = ""; }
});
function $(id) {
  assert(html.includes('id="'+id+'"'),id);
  if (!elements.has(id)) elements.set(id,node("div"));
  return elements.get(id);
}
const calls = [];
const state = {tab:"audit",token:"fixture"};
const entry = {id:10,action:"scene_generated",actor:"operator:sample",result:"success",
  committed_hour:[1,2,3],scene_version:7,call_id:"8cbfae26-b319-430b-9891-2bc7663fe226",
  detail:"private fixture",hash:"b".repeat(64),previous:"a".repeat(64)};
const snapshot = "10."+entry.hash;
let respond = () => ({valid:true,head_id:10,head_hash:entry.hash,snapshot,items:[entry],next_before:10});
const context = vm.createContext({
  $,node,state,URLSearchParams,labels:{},operatorRoles:{},fmtTime:String,
  notify:message=>assert.fail(message),
  actionButton:(text,click)=>Object.assign(node("button",text),{click}),
  json:async url => { calls.push(new URL(url,"https://fixture.invalid").searchParams); return respond(); }
});
vm.runInContext(code,context);
const flatten = el => [el,...el.children.flatMap(flatten)];
async function run(){
  $("audit-result").value="success";
  await context.loadAudit();
  const panel=flatten($("audit-rows"));
  assert(!panel.some(n=>n.textContent==="private fixture"));
  assert(panel.some(n=>String(n.textContent).includes("1 / 2 / 3")));
  assert.equal(calls[0].get("view"),"review");
  assert.equal(calls[0].get("result"),"success");
  await context.loadAudit([0,10]);
  assert.equal(calls[1].get("before"),"10");
  await context.loadAudit([0]);
  assert(!calls[2].has("before"));
  for (const call of calls.slice(1)) assert.equal(call.get("snapshot"),snapshot);
  await panel.find(n=>n.textContent==="场景版本 7").click();
  assert.equal(calls.at(-1).get("scene_version"),"7");
  assert(!calls.at(-1).has("result") && !calls.at(-1).has("snapshot"));
  respond=()=>({valid:false,items:[entry]});
  await context.loadAudit();
  assert.equal($("audit-rows").children.length,0);
  assert($("audit-next").disabled);
  let done;
  respond=()=>new Promise(resolve=>{done=resolve;});
  const pending=context.loadAudit();
  $("logout").click();
  state.token="";
  done({valid:true,items:[entry]});
  await pending;
  assert.equal($("audit-rows").children.length,0);
  console.log("audit review panel OK");
}
run().catch(err=>{console.error(err);process.exitCode=1;});
