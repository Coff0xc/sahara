# E26 采购和制品的本地复核

## 入口和约束

原有 `internal/job/purchase.go` 计算预留额，`internal/job/domains.go` 给出制品元数据，`internal/control/swarm_purchase.go` 在控制库单独核对真实留存的交接和读取，`internal/sensor/job.go` 仍负责原有交互。新增 `internal/enterprise/review_chain.go` 在 [业务日历](calendar.zh-CN.md) 上按证据水位复算。实验命令不会发起 HTTP、SSH 或 MCP 连接，协议名决定使用哪种本地投影。此版本要求同租户、区域、站点和驻留区完全匹配。未开放跨区原件读取、实时端点、签收、自动建案或对外发布。

预置私有目录，按 E25 说明在该目录发布 `synth/east/northwind/east` 的合成样例。把 `$journal` 指向这个规范绝对路径，将本地编译的 `eval/enterprise` 工具的绝对路径赋给 `$tool`。使用独立保留的已复核包摘要，当前样例为 `9ab7ad877826f1b12c272e09fad57445bdcdd70bc2b015b6d5f549e1ca10b587`。以下命令从仓库根目录复算已保存的 [12 个合成案例及 16 次命令输入输出](review-samples.json)。一次退出码为 1 可以是预期的缺证，须同时核对具体结果。

```powershell
@'
import hashlib, json, subprocess, sys
from pathlib import Path
suite = json.loads(Path("docs/enterprise-lab/review-samples.json").read_bytes())
pin = "9ab7ad877826f1b12c272e09fad57445bdcdd70bc2b015b6d5f549e1ca10b587"
if suite["package"] != pin or len(suite["cases"]) != 12:
    raise SystemExit("unexpected sample set")
n = 0
for case in suite["cases"]:
    for step in case["steps"]:
        run = subprocess.run([sys.argv[1], "chain", suite["binding"], sys.argv[2], pin],
                             input=json.dumps(step["request"]).encode(), capture_output=True)
        if (run.returncode != step["exit_code"] or json.loads(run.stdout) != step["observed"]
                or hashlib.sha256(run.stdout).hexdigest() != step["stdout_sha256"]):
            raise SystemExit(case["id"])
        n += 1
if n != 16:
    raise SystemExit("incomplete")
print("verified", n)
'@ | python -B -X utf8 - $tool $journal
if ($LASTEXITCODE -ne 0) { throw '样例复算失败' }
```

## 数据和结果

`chain BINDING PRIVATE_DIR SHA256` 从标准输入读取 `sahara-synthetic-review-v1`。每批最多 2,048 条、1 MiB，指定 `calendar_sha256` 和 `known_at`。每个 `events` 元素包含本站合成证据号、模板、对象、版次、修订及其摘要、步骤、协议、读取结果、观察和收到时间。后续步骤填写 `origin_event`。如有清理时间，用 `removed_at` 保留缺口。原始输入可供后续水位复算。样例中的回执均为实验计算，不能作为外部平台接收确认。

| 线索 | 角色及可见范围 |
|---|---|
| 采购 | HTTP 门户、摘要和审批，SSH 仓库数量，MCP 预算和复核。审批、分配件数和预留额分字段输出，缺失保持为空。 |
| 制品 | HTTP 检索，SSH 清单和 MCP 复核。用对象、版次、修订和内容摘要核对。名称相同不能合并。 |

按站点本地午夜的固定间隔取 SSH 快照。整批先按知晓时间过滤，再按依赖顺序复算。原件晚到可使新水位获得结论，旧水位仍能原样复算。拒绝、撤销、版本冲突、清理、未知上游或权限缺失不会形成有效回执。同号内容不同整批拒绝。相同重投只贡献一次结果，同一根事件的再次回执单列。当前仅在本批核对幂等性，未接入生产持久化交接和跨批去重。

- 退出 0 表示核对完成，仍需读每条 `state`。`denied` 是明确拒绝，不能据此确认业务生效。
- 退出 1 表示没有可见记录或存在缺口。`revision_conflict` 需复核两端水位。`missing_origin` 需查原站留存。`not_ready` 表示本版不能确认回执。
- 退出 2 表示输入、目录、范围或包验证失败。丢弃输出，冻结可疑版本，恢复到成套的有效日历、批准摘要和原始事件。回退时停用该命令即可，原生产数据库、队列和角色权限均未变动。

## 实验结果

2026-12-29，Windows amd64、Go 1.27.5。北美合成站在 09:00 分配 48 件，单价 65 元，预留 3,120 元。09:04 的实时审批已撤回，旧仓库快照仍保留 48 件，拒绝混接。09:06 刷新后数量和预留均为零。制品的晚到原件按旧、新、旧三个水位复算，第一次和第三次输出完全一致。两条线各 6 个场景还覆盖明确拒绝、冲突、清理和重投。

```powershell
& ./scripts/test-windows.ps1 -Packages @('-v','-count=3','-run','^TestReview(Matrix|InputAndScope)$|^TestChainCommand','-bench','^BenchmarkReviewChain$','-benchtime=20x','-benchmem','./internal/enterprise','./eval/enterprise')
```

每轮 20 次，含 240 个修订的包重编译校验和 9 条读取复核，三轮均值为 11.612、11.739、11.507 ms。初版仅检验包摘要，每次约 0.474 ms，不能用于当前版本的性能宣称。计时不含网络、文件读取和业务发布。尚未评估跨区端到端时延。
