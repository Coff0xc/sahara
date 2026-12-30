"use strict";

// Small offline TF-IDF nearest-neighbour planner. The model only ranks known
// catalog entries. Node binding and resource limits stay deterministic.
const swarmPlanner = (() => {
  const examples = {
    office:["总部办公 邮件 协作 文件共享 文档 审批 通讯录 远程办公 VPN","office collaboration documents mail remote access staff"],
    retail:["电商 零售 网店 商城 物流 订单 客户 仓库 库存 供应链 采购","retail ecommerce orders shipping warehouse supply chain customer"],
    factory:["工厂 制造 车间 生产 工业 设备 质检 排程 物料 加工","manufacturing production plant factory inventory industrial assembly"],
    software:["开发 软件 研发 源码 代码 云原生 发布 测试 运维 容器 集群","devops software development engineering git kubernetes containers cloud pipeline"],
    data:["数据中心 数据分析 监控 日志 搜索 存储 归档 恢复 备份 AI 模型","data center analytics monitoring search backup storage artificial intelligence"],
    identity:["身份 权限 认证 账号 安全 登录 域控 目录 零信任 远程接入","identity security access authentication login accounts remote directory"]
  };
  Object.assign(examples, {
    internet:["网站 互联网 门户 网络平台 流量 电商平台","internet web website online portal streaming cdn"],
    finance:["银行 保险 证券 理财 金融 核算 支付 清算","bank financial fintech payments securities clearing","财务 风控 工资 会计 预算 账单 审计 报销","finance accounting payroll banking insurance audit budget"],
    energy:["能源 电力 风电 电厂 光伏 石油 天然气","energy electricity solar wind renewable power oil gas"],
    telecom:["移动 通信 电信 运营商 基站 网络设备 光纤","telecom broadband carrier mobile communications"],
    developer:["个人开发者 独立开发 程序员 本地编程 自建项目","personal developer indie coding freelance"],
    web3:["区块链 钱包 以太坊 链上 数字资产 节点","web3 blockchain wallet ethereum chain crypto"],
    aiasset:["人工智能 大模型 推理 模型 数据集 模型托管 基础资产","ai llm model inference dataset embeddings"],
    compute:["算力集群 显卡 智算 调度 训练 分布式计算","compute gpu hpc accelerator cluster training"],
    gov:["政府 政务 机关 行政 公共事务 市民","government citizen public administration municipal"],
    cloud:["云资产 云主机 云平台 云计算 云原生 云管理","cloud iaas infrastructure provider"],
    k8s:["容器编排 容器集群 命名空间 工作负载","k8s kubernetes pods workload namespace"],
    docker:["容器 镜像 编排 容器主机","docker image container containers compose"],
    vm:["虚拟机 虚拟化 宿主机 快照","vm vms virtualization hypervisor virtual machines"],
    healthcare:["医疗 健康 医院 诊所 患者","hospital health healthcare clinic"],
    education:["教育 学校 校园 教学 学生","education school university campus"],
    logistics:["物流 配送 路线 仓储 快递","transportation logistics warehouse delivery shipping"],
    transport:["交通 轨道 铁路 公路 航空","transport transit railway aviation"],
    utilities:["公用事业 水务 供水 供暖","utilities water heating"],
    construction:["建筑 工地 工程 施工","construction building contractors"],
    agriculture:["农业 农场 养殖 种植","agriculture farming farm"],
    media:["传媒 媒体 电视 新闻 视频","media television publishing video"],
    research:["科研 研究 实验室 科学","research science lab laboratory"],
    ics:["工控 工业控制 工业监测 工控系统 仪表 控制器","industrial controls ics plc scada modbus opc"],
    historian:["工厂历史库 工业时序库 历史趋势","process historian trends"],
    production:["生产执行 生产排程","production execution"],
    robotics:["机器人 工业机器人","robotics robots"],
    maintenance:["设备运维 计划检修","asset maintenance"],
    building:["楼宇自控 智慧楼宇","building automation hvac"],
    water:["水务监测 污水","water management"],
    grid:["电网 配电监测 配电","power distribution grid"],
    process:["流程工业 工艺流程","process industry"],
    quality:["质量管理 质量检测","quality management"],
    kernel:["内核 内核健康 操作系统","kernel linux windows os unix"],
    scheduler:["内核调度 进程调度","kernel scheduling scheduler"],
    memory:["内存 内存子系统","memory ram"],
    netstack:["网络栈 内核网络","network stack tcp ip"],
    filesystem:["文件系统","filesystem file systems"],
    blockio:["块设备 磁盘","block io disk"],
    performance:["性能观测 性能瓶颈","performance telemetry"],
    isolation:["资源隔离 沙箱","resource isolation cgroup"],
    cloudops:["云运营 云运维","cloud operations"],
    objectstore:["对象存储","object storage s3"],
    kubeops:["集群运维","kubernetes operations k8s cluster"],
    mesh:["服务网格","service mesh"],
    runtime:["容器运行时","container runtime"],
    inference:["推理服务 模型推理","inference serving"],
    rag:["知识检索 检索增强","rag retrieval pipelines"],
    mlops:["模型运维","model operations mlops"],
    accelerator:["算力互联","accelerator fabric"],
    datacenter:["数据中心 机房","datacenter data center"],
    supply:["供应链","supply chain"],
    payments:["支付清结算","payment settlement"],
    hospitality:["酒店 住宿 宾馆 旅游","hotel accommodation hospitality travel"]
  });
  const priorities = {
    office:"directory mail oa drive wiki sso vpn hr itsm iam backup finance",
    retail:"crm erp wms search finance metrics iam object oa backup registry mail",
    factory:"mes wms erp metrics grafana vpn directory itsm backup finance drive ci",
    software:"git ci registry k8s grafana metrics sso wiki itsm search object backup",
    finance:"finance erp iam sso oa backup directory hr vpn metrics mail drive",
    data:"metrics grafana search object backup k8s ai registry iam directory git itsm",
    identity:"directory sso iam vpn itsm mail drive wiki metrics backup oa hr",
    general:"directory mail erp git grafana sso drive crm ci backup iam oa wms registry metrics vpn wiki finance k8s object hr itsm mes search ai"
  };
  function words(input) {
    const bag = new Set();
    for (const word of input.toLowerCase().match(/[a-z0-9]+|[\u3400-\u9fff]+/g) || []) {
      bag.add(word);
      if (/^[\u3400-\u9fff]/.test(word)) {
        for (let i=0;i<word.length-1;i++) bag.add(word.slice(i,i+2));
      }
    }
    return bag;
  }
  const corpus=Object.entries(examples).flatMap(([topic,lines])=>lines.map(line=>({topic,tokens:words(line)})));
  const weights=new Map();
  for (const row of corpus) for (const term of row.tokens) {
    const frequency=corpus.filter(item=>item.tokens.has(term)).length;
    weights.set(term, (1+Math.log((corpus.length+1)/(frequency+1)))**2);
  }
  function similarity(a,b) {
    let overlap=0,aa=0,bb=0;
    for(const term of a) {
      aa+=weights.get(term)||1;
      if(b.has(term)) overlap+=weights.get(term)||1;
    }
    for(const term of b) bb+=weights.get(term)||1;
    return overlap/Math.sqrt(aa*bb||1);
  }
  // Resource bundles use the same joins as the catalog consistency checks.
  // A complete bundle is a plan, not a successful runtime observation.
  const flows=[
    [/采购|订单复核|预算审批|procurement|purchase|purchasing/i,["erp","finance","oa","wms","supply-receipts"]],
    [/生产|制造|工厂|factory|manufactur|production/i,["mes","factory-production-output","production-shift-log"]],
    [/清算|支付|支付对账|payments?|clearing/i,["finance-clearing-batches","payments-amounts","finance-reconciliation"]],
    [/数据仓库|数据核对|warehouse extract|warehouse reconciliation/i,["warehouse-extract","warehouse-reconcile"]],
    [/消息|流处理|messaging|streaming/i,["messaging-publishers","streaming-ingest","streaming-late"]],
    [/训练集|数据集|dataset|mlops/i,["aiasset-dataset-cards","mlops-splits"]],
    [/集群资源|节点容量|allocatable|cluster capacity/i,["k8s-nodes","kubeops-allocatable"]],
    [/算力分配|设备布局|gpu allocation|gpu layout/i,["compute-gpu-nodes","accelerator-layout"]]
  ];
  function plan(prompt,catalog,targets,count,budget,groupNames={},previous=[],minimal=false,maxChanges=Infinity,capacity=24) {
    // Capacity words (e.g. “3 nodes”) do not identify a sector or service.
    const input=prompt.toLowerCase().replace(/(?:节点|台设备|探针|服务总数|\b(?:nodes?|sensors?|devices?|services?|resources?|profiles?)\b)/g," ");
    const query=words(input);
    query.delete("资产");
    query.delete("集群");
    const extra=Object.entries(groupNames).filter(([id])=>!examples[id]).map(([id,pair])=>({topic:id,tokens:words(id+" "+pair.join(" "))}));
    const matches=corpus.concat(extra).map(row=>({topic:row.topic,score:similarity(query,row.tokens)}))
      .filter(m=>m.score>0).sort((a,b)=>b.score-a.score);
    const topic=matches[0]?.topic||"general";
    const scores=new Map();
    function add(name,weight){
      (priorities[name] || priorities.general).split(" ").forEach((id,i,list)=>scores.set(id,(scores.get(id)||0)+weight*(list.length-i)/list.length));
    }
    add("general",.06);
    const topics=new Set();
    for(const m of matches){
      if(topics.has(m.topic))continue;
      topics.add(m.topic);
      if(topics.size>10)break;
      if(priorities[m.topic])add(m.topic,m.score*.65);
      const group=catalog.filter(s=>s.group===m.topic);
      group.forEach((s,i)=>scores.set(s.id,(scores.get(s.id)||0)+m.score*(1.5-i/group.length)+(i===0?1:0)));
    }
    for(const s of catalog){
      const name=s.en.toLowerCase();
      if(query.has(s.id)||input.includes(s.zh)||query.has(name)||name.includes(" ")&&input.includes(name)){
        scores.set(s.id,(scores.get(s.id)||0)+5);
      }
    }
    const original=new Map(previous.filter(c=>targets.slice(0,count).some(n=>n.id===c.node&&n.registration_version===c.generation)).map(c=>[c.node,c.services]));
    const existing=new Set(Array.from(original.values()).flat());
    const index=new Map(catalog.map(s=>[s.id,s]));
    const goals=flows.filter(([re,chain])=>re.test(prompt)&&chain.every(id=>index.has(id))).map(([,chain])=>chain);
    const kept=ids=>ids.filter(id=>existing.has(id)).length;
    goals.sort((a,b)=>(a.length-kept(a))-(b.length-kept(b))||a.length-b.length);
    const reasons=new Map(),required=new Set(goals.flat());
    const ranked=catalog.slice().sort((a,b)=>((scores.get(b.id)||0)+Number(existing.has(b.id))*.4)-((scores.get(a.id)||0)+Number(existing.has(a.id))*.4));
    const limits=Array.from({length:count},(_,i)=>typeof capacity==="function"?capacity(targets[i]?.id):capacity);
    const size=Math.min(budget,limits.reduce((sum,n)=>sum+n,0));
    const selected=new Set();
    for(const chain of goals){
      for(const [i,id] of chain.entries())if(selected.size<size){
        selected.add(id);
        reasons.set(id,{kind:"step",after:chain[i-1]});
      }
    }
    const minimum=Math.max(count,required.size||1);
    // Preserve unmet mandatory dependencies in the preview so that an
    // impossibly low maintenance limit cannot silently omit a requested flow.
    let additions=selected.size-kept([...selected]);
    const constrained=additions<=maxChanges&&maxChanges<size;
    for(const s of ranked){
      if(selected.size>=(minimal?Math.min(minimum,size):size))break;
      if(selected.has(s.id))continue;
      if(constrained&&!existing.has(s.id)&&additions>=maxChanges)continue;
      selected.add(s.id);
      if(!existing.has(s.id))additions++;
      reasons.set(s.id,{kind:existing.has(s.id)?"retain":scores.get(s.id)>.06?"match":"fallback"});
    }
    // Keep one service per requested node even if this makes the preview
    // infeasible. The caller will report the excess and withhold the draft.
    if(selected.size<count)for(const s of ranked){
      if(selected.size>=count)break;
      if(selected.has(s.id))continue;
      selected.add(s.id);reasons.set(s.id,{kind:"fallback"});
    }
    const ordered=Array.from(selected,id=>index.get(id));
    if(constrained)ordered.sort((a,b)=>Number(existing.has(b.id))-Number(existing.has(a.id)));
    const cards=Array.from({length:count},(_,i)=>({node:targets[i]?.id||"",generation:targets[i]?.registration_version||0,services:[]}));
    const groups=cards.map(()=>new Set());
    for(const [offset,svc] of ordered.entries()){
      let best=0, cost=Infinity;
      const needEmpty=ordered.length-offset<=cards.filter(c=>!c.services.length).length;
      cards.forEach((card,i)=>{
        if(needEmpty&&card.services.length)return;
        const c=card.services.length-(groups[i].has(svc.group) ? .8 : 0)-
          (original.get(card.node)?.includes(svc.id)?(constrained?50:4):0)-(card.services.includes(reasons.get(svc.id)?.after)?8:0);
        if(c<cost&&card.services.length<limits[i]){cost=c;best=i;}
      });
      cards[best].services.push(svc.id);
      groups[best].add(svc.group);
    }
    const missed=Array.from(required).filter(id=>!selected.has(id));
    const done=goals.filter(g=>g.every(id=>selected.has(id))).length;
    const changes=cards.reduce((sum,c)=>sum+c.services.filter(id=>!original.get(c.node)?.includes(id)).length,0);
    const retained=selected.size-changes;
    for(const card of cards){
      if(previous.some(c=>c.node===card.node&&c.generation===card.generation&&c.require_purchase)&&
        card.services.some(id=>["erp","finance","oa","wms","supply-receipts"].includes(id)))card.require_purchase=true;
      if(previous.some(c=>c.node===card.node&&c.generation===card.generation&&c.require_artifact)&&
        card.services.some(id=>["git","ci","registry"].includes(id)))card.require_artifact=true;
    }
    const removed=previous.reduce((n,c)=>n+c.services.length,0)-retained;
    return {cards,topic,reasons,done,missed,minimum,changes,goals:goals.length,retained,removed};
  }
  // Entries are read-only HTTP services, not new listeners. Each replica
  // needs a distinct registered node. Never evict a service to make room.
  function expand(previous,targets,ids,capacity,copies,budget,batchSize) {
    if (![copies,budget,batchSize].every(n=>Number.isSafeInteger(n)&&n>0) ||
        copies>targets.length || new Set(targets.map(n=>n.id)).size!==targets.length) return null;
    const before=new Map(previous.map(c=>[c.node,c]));
    const work=targets.map(n=>{
      const original=before.get(n.id);
      const limit=typeof capacity==="function"?capacity(n.id):capacity;
      return {node:n.id,generation:n.registration_version,original,limit,added:[],used:new Set(original?.services)};
    });
    if(work.some(c=>!Number.isSafeInteger(c.limit)||c.used.size>c.limit || c.original&&c.original.generation!==c.generation))return null;
    const free=work.reduce((sum,c)=>sum+c.limit-c.used.size,0);
    const wanted=[...new Set(ids)];
    let added=0,missing=0;
    // Maximise distinct coverage before adding another copy of a service.
    for(let round=1;round<=copies;round++){
      for(const id of wanted){
        const have=work.filter(c=>c.used.has(id)).length;
        if(have>=round)continue;
        if(added<budget){
          const available=work.filter(c=>c.used.size<c.limit&&!c.used.has(id));
          available.sort((a,b)=>a.used.size-b.used.size||a.added.length-b.added.length);
          if(available.length){
            available[0].used.add(id);
            available[0].added.push(id);
            added++;
            continue;
          }
        }
        missing++;
      }
    }
    const changes=work.filter(c=>c.added.length);
    const batches=[];
    let current=previous;
    for(let i=0;i<changes.length;i+=batchSize){
      const delta=changes.slice(i,i+batchSize);
      current=current.slice();
      for(const entry of delta){
        const card=entry.original||{node:entry.node,generation:entry.generation,language:"auto"};
        const next={...card,services:[...entry.used]};
        if(entry.original) current[current.indexOf(entry.original)]=next;
        else current.push(next);
      }
      batches.push({cards:current,delta:delta.map(({node,generation,added})=>({node,generation,added}))});
    }
    return {batches,free,added,missing,changed:changes.length};
  }
  return {plan,expand};
})();
