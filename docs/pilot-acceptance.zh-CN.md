# 授权试点的 30 天观测与复核

`sahara pilot` 将预登记的采样计划、观测员签名的原始记录和复核人独立签收的每日摘要分开保存。每份计划只对应一个匿名站点、一种拓扑和一组冻结的程序及配置。重复为每个站点建立计划，各自复核，不能用其他站点的成功样本抵消缺口。

**该工具核验采样覆盖、队列容量拒收和预登记预算。** 它不会启动服务、配置定时任务、导入既有业务日志或代替独立上线审批。只有 `sample` 会读取当次运行状态。拆分站点只访问指定中心受保护的健康接口。

## 1. 预备授权和密钥

先由站点所有方核准设备、采样范围、期限、资料保管人、签名人、维护窗口及故障预算。独立冻结候选程序、部署配置和权限清单。保存授权记录与部署清单的原始文件和 SHA-256，清单应覆盖实际设备、角色、预期节点、各平台程序摘要、配置版本、访问及留存要求。不得在计划中放入姓名、真实站点名、业务数据、证据或凭据。

示例假设使用本地私有目录。Unix 使用目录 0700 和文件 0600，Windows 使用受限 ACL。避免链接、共享盘、代码库和被监测服务的数据目录。观测员与复核人分别执行自己的密钥生成命令，使用各自已有的保护目录。每组密钥须单独生成，不能复用服务账号、控制中心审计密钥或其他签名身份。

```text
sahara pilot keygen --signing-key observer/obs.pilot.key --trust observer/obs.pilot.pub
sahara pilot keygen --signing-key review/reviewer.pilot.key --trust review/reviewer.pilot.pub
```

私钥由对应人员分别控制。以独立渠道确认复核人的公钥文件和输出中的 `trust_sha256`。给观测员的只有公钥和可信摘要。程序要求两个 Ed25519 公钥不同，无法自行证明两名实际保管人相互独立。

### 采集方式

- **个人或单机**用 `--site DIR` 指向 `setup` 受管站点。沿用[本机状态检查](site-runtime.zh-CN.md)的角色锁、固定回环端口、受信 TLS 及终端健康快照。检查中心、HTTP 和 SSH。只有能确认归属的新鲜诊断才采用。停机与不受管理的进程无法区分时记未知。
- **拆分站点**用 `--config private/ops.sites.json --alias ALIAS`。沿用[多中心巡检](sites-status.zh-CN.md)的独立 monitor 服务身份、固定 HTTPS 地址和根、拒绝重定向与单站超时。配置可有 1 至 16 个中心，每次只查询选中的一个。多中心分别使用独立账本及回执目录。不要使用管理员凭据当作 monitor 身份。
- 建账前，请中心管理员在原配置环境执行 `sahara service-account list --state-dir DIR`。确认选定的 [monitor 账号](service-accounts.zh-CN.md)处于 `active`，且 `expires_at` 晚于 `start_utc + 30 × 86400`，两者均按 Unix 秒计算。默认有效期 720 小时从签发时起算，无法覆盖等待开始的时间和后续完整 30 天。按核准期限提前签发并核对新账号，负责人还应核对 TLS 证书有效期。建账不联网，也不能从本地令牌判定到期时间。
- 拆分中心需要在获准配置中启用 `TRAP_PILOT_COUNTERS=true` 并按部署流程重启，等待 HTTP 与 SSH 采集器重新协商。默认关闭，不增加常规节点的数据库查询。开启后，支持该能力的已登记 HTTP/SSH 角色在既有心跳中额外读取队列的持久起算时间和容量拒收数。旧节点仍可正常运行，缺数据时不能据此批准拒收预算。旧中心未协商时不发送扩展，严格旧中心拒绝已协商字段时回落一次。Agent 等其他角色不参加该协商。

## 2. 冻结计划

将下列模板填入私有 `field.pilot.json`。其中 `0` 起始时间和大写占位符必须替换。这里的预算只为说明格式，实际值应由站点预先核准。

```json
{
  "format": "sahara-pilot-spec-v1",
  "site": "RANDOM_32_LOWERCASE_HEX",
  "scope": "field",
  "topology": "personal",
  "nodes": 1,
  "start_utc": 0,
  "slot_seconds": 300,
  "max_unplanned_slots": 4,
  "max_unknown_slots": 2,
  "max_capacity_refusals": 0,
  "maintenance": [{"first_slot": 1152, "end_slot_exclusive": 1155}],
  "candidate_sha256": "APPROVED_OBSERVER_BINARY_SHA256",
  "deployment_manifest_sha256": "APPROVED_DEPLOYMENT_SHA256",
  "authorization_sha256": "APPROVED_AUTHORIZATION_SHA256"
}
```

- `site` 为新生成的 32 位小写十六进制匿名代号。各摘要为 64 位小写十六进制，不能全为零。不要以真实站点名称的简单散列代替随机代号。
- `field` 只用于已经授权的真实试点。开始时刻为未来 90 天内某个 UTC 零点的整数 Unix 秒，结束为连续 30 个 UTC 日后。建账与第 0 日批准均须先于开始时刻。演练使用 `synthetic`，允许从当日 UTC 零点计算，已过时段仍记缺失，永远不能满足现场严格检查。没有补录或指定采样时刻的参数。
- `personal`、`single` 对应一个受管节点。`split` 每份新计划登记同一中心的 1 至 20 个活动节点，每个节点含 HTTP 和 SSH。按核准的实际活动总数填写，不能只选其中一部分。中心还受 `TRAP_MAX_NODES` 限制，已撤销登记仍占名额。多个中心分别建账。节点增加、消失、登记版本变化或设备身份变化需要复核，禁止改写已经冻结的计划。旧版签过名的 21 至 32 节点账本仍可离线验证，但单中心无法提供相应数量的活动节点。
- `slot_seconds` 可选 300 或 900。分别对应 8640 或 2880 个采样时段。从 0 开始计数，维护时段含起点、不含终点。最多 120 段，按时间排序且不重叠。无维护时填写空数组。维护时仍采样并保留故障、未知和拒收数据。
- `candidate_sha256` 指实际执行计划和采样的 Sahara 程序，由可信发行记录独立核对。观测命令在探测前后重新计算自身程序摘要。另两项摘要用于绑定独立批准的资料。应由复核人核对原件，工具不会读取或代替复核这些原件。

```text
sahara pilot plan --spec field.pilot.json --ledger runs/first --signing-key observer/obs.pilot.key --review-trust review/reviewer.pilot.pub --review-sha256 REVIEW_KEY_SHA256 --site local-site
```

拆分站点在 `plan` 和 `sample` 两处都将 `--site local-site` 替换为 `--config private/ops.sites.json --alias north`。建账要求全新目录，不访问远端。保管返回的 `plan_sha256`，后续不同人员均从独立授权记录取得这一值。观察来源以带密钥的摘要绑定。

- 单机绑定根目录、站点描述、三角色配置和 Web 采集器用于访问控制中心的 CA。若启用了 `setup --sensor-https`，还会读取并核验采集端服务证书、私钥及专用根证书，将三份文件的内容一同纳入绑定。账本不写出这些文件、路径或各文件的独立摘要。未启用采集端 HTTPS 的原有计划沿用原绑定。控制中心的服务端私钥和叶证书不单独纳入此项，需另用受控部署清单核对。
- 拆分绑定选定中心配置、monitor 账号、令牌文件名及固定根，账本不保存令牌。服务账号轮换要求签发新 ID，会改变绑定。若试点期间必须撤销或轮换，先按授权程序处置账号，保留原账与缺口，使用新身份重新建账、批准和观测，不能拼接两个计划的样本。

## 3. 独立授权、按需采样和逐日签收

复核人核对计划、公钥、候选及原始授权，在**已有独立私有空目录**签发第 0 日批准。若采用两台机器，复核人使用账本的受控副本，观测员只需要批准回执的副本。不要把复核私钥交给观测命令。复核副本与日回执应放在独立保管位置。

```text
sahara pilot witness --ledger runs/first --plan-sha256 PLAN_SHA256 --receipts custody/first --signing-key review/reviewer.pilot.key --day 0
sahara pilot sample --ledger runs/first --plan-sha256 PLAN_SHA256 --receipts custody/first --signing-key observer/obs.pilot.key --site local-site
```

在每个时段中部执行一次 `sample`，或由站点已有的受授权调度系统调用同一条命令。命令完成一次采样即退出。不要同时执行多个写入。重复时段、采样跨越时段边界、已有后续 UTC 日记录时向前一日写入均拒绝。成功写入只表示已留存一次观测，检查 `status`、`control` 和 `diagnostic` 才能判断采集结果。时钟异常、认证失败、网络超时和不确定的归属均不得判在线。监测源配置与冻结值不符时停止访问该源并记录异常。

单机采集端 HTTPS 的证书、私钥或专用根证书即使只是原址重新编码，文件字节变化也会改变绑定。建账时文件不可读或证书验证失败会拒绝建账。单机 HTTP、HTTPS 和拆分监控配置均在探测前后重新核对绑定。采样前不匹配时跳过状态请求，采样后复核发现变化时丢弃本次读数。两种情况都记录 `status=unknown` 和 `diagnostic=configuration`，不能按正常时段计入。拆分中心同时给出监控版本及架构响应头时，须与已声明的 pilot 正文一致。先确认试点窗口内证书有效，必须续期时优先完成维护，保留原账和缺口，再对新配置建账、批准和观测。不能合并不同配置的时段。前后核对不能证明两次检查之间从未发生过短暂替换。

同时检查 `capacity_counters_complete` 和 `disk_observed`。旧采集器心跳可以证明角色在线，却无法补齐持久拒收计数。状态未知、过期或未经核验的角色读数不计入已知积压及拒收计数，超出有效范围的计数按未核验处理。任一项为假都将阻止严格通过，包括维护期间完全停机导致读数缺失的情形。将复核和采样输出放在专用账本及回执目录之外，目录内出现无关文件会拒绝操作。

每日 UTC 零点后将前一天的完整账本副本交给复核人，连同已有批准和日回执进行离线复算。核对每一天的异常、缺样、角色和预算数据。复核人独立确认该日 `days[].day_sha256`，在当天结束后的 24 小时内执行对应的日签收。第 1 至 30 日逐日重复。签收确认材料本身，不能将故障改写为通过。

```text
sahara pilot verify --ledger runs/first --plan-sha256 PLAN_SHA256 --receipts custody/first
sahara pilot witness --ledger runs/first --plan-sha256 PLAN_SHA256 --receipts custody/first --signing-key review/reviewer.pilot.key --day 1 --day-sha256 DAY_1_SHA256
```

按日独立保管 `receipt_sha256`、回执和计划摘要。单日以计划摘要和日序号作为链起点，签名样本依次绑定前一条摘要，独立日回执绑定日期、数量和末尾摘要。命令固定本次账本与回执目录的身份，前后复核已认证的计划、批准和材料；追加前比较完整的旧日文件字节，落盘后读回，再报告采样或签收结果。每日文件限制 8 MiB，单条限制 24 KiB。缺日、记录截断、重复、乱序、跨计划拼接、程序变化或回执不一致都会被拒绝或阻止严格通过。发生中断时保留原始文件，禁止删改签名行、回填成功样本或将缺失误作零拒收。

## 4. 期末离线复算

```text
sahara pilot verify --ledger runs/first --plan-sha256 PLAN_SHA256 --receipts custody/first --strict
```

验证只使用独立计划摘要、签名账本和回执，不接触站点或私钥。损坏、验签失败或缺少预授权时返回错误。普通复算用于查看过程信息；`--strict` 还要求现场窗口已结束、全时段记录齐全、所有日回执有效、读数与计数连续且预算通过，否则退出非零。合成范围恒为 `synthetic`，现场结果为 `incomplete`、`failed` 或 `observations_within_budget`。

| 结果 | 解释 |
|---|---|
| `observed_surface` 和角色计数 | 单机观察本机服务的状态检查。拆分观察指定中心的存储就绪、新鲜心跳和各节点 SSH 生命周期余量，无法证明每台设备的实际监听端口能从业务网络访问。账本仅保存带密钥的节点代号。第一次完整观测确定成员基线，仍需用部署清单核对实际设备。 |
| `due_slots`、`captured`、`missing` | 已结束的时段及当前已采样时段进入分母。未到期的未来时段不算缺样。遗漏的时段计未知，维护单列。缺样同时阻止严格通过。 |
| `observed_ready_basis_points` | 以非维护时段为分母、全部要求均就绪的时段为分子，结果向下取整。服务受限、积压或容量受阻计不可用。无可判读信息时记未知。该比例不代表时段内每秒可用。 |
| `observed_refusals_lower_bound` | 同一角色、同一起算时间下相邻已知持久队列拒收数的增量之和，跨日增量计入后一日。首次读数只作基线。计数起点改变、回退、角色集合变更或计数缺失都会阻止严格通过。它不涵盖全部中心拒收、Agent、未持久化的失败或未观察到的时段。 |
| 磁盘与延迟 | `minimum_observed_free_bytes` 是中心卷可读样本的最低剩余字节。缺读数单列。最大积压按单个角色计。`probe_p95_ms` 和 `probe_p99_ms` 按最近秩计算巡检耗时，业务事件延迟需另行测量。 |

## 5. 独立验收边界

信任依赖获批候选、受保护时钟、签名密钥分离及独立保管。签名无法排除保管人串通、虚假申报现场、整套材料和独立信任源一起回退或采样间的短故障。版本协商无法证明远程进程的实际二进制。报告中的 `runtime_independently_attested`、`events_reconciled` 始终为假，应单独完成运行程序与配置复核、角色权限和操作审计验收、[逐事件对账](../eval/recovery/README.md)、[现场恢复证据](../eval/recovery/site.md)及[原有上线复核](../eval/study/README.md)。这份报告不产生稳定版批准。
