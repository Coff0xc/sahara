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
  function plan(prompt,catalog,targets,count,budget,groupNames={}) {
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
    const ordered=catalog.slice().sort((a,b)=>(scores.get(b.id)||0)-(scores.get(a.id)||0)).slice(0,Math.min(budget,24*count));
    const cards=Array.from({length:count},(_,i)=>({node:targets[i]?.id||"",generation:targets[i]?.registration_version||0,services:[]}));
    const groups=cards.map(()=>new Set());
    for(const svc of ordered){
      let best=0, cost=Infinity;
      cards.forEach((card,i)=>{
        const c=card.services.length-(groups[i].has(svc.group) ? .8 : 0);
        if(c<cost&&card.services.length<24){cost=c;best=i;}
      });
      cards[best].services.push(svc.id);
      groups[best].add(svc.group);
    }
    return {cards,topic};
  }
  return {plan};
})();
