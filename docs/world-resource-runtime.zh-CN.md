# 本地合成应用统一运行协调器

`sahara world resource runtime` 在一个本机前台控制进程内协调资源目录中的正常合成业务应用。每个实例使用独立、已有的私有 SQLite 世界与独立角色凭证。实际服务只监听由系统分配的 `127.0.0.1` 端口。协调器的 SQLite 注册表保存批准计划、稳定实例身份、控制器代次、当前观测和历史转移；各业务数据库仍是业务事实与事务回执的权威。

## 创建私有运行根目录

在本机已有私有父目录内选择一个尚不存在的运行根路径。初始化创建协调器数据库、锁标记及 `worlds` 子目录，不覆盖既有目录。

```powershell
$sahara = 'C:\path\to\sahara.exe'
$runtime = 'D:\private\business-runtime'
& $sahara world resource runtime init --root $runtime
```

为每个稳定实例 ID 在 `$runtime/worlds/<id>/` 下建立独立私有目录。在其 `state` 路径通过所属领域的 `world ... init` 创建全新合成业务世界，或者将一个经批准的私有合成世界恢复到该新路径。保存该世界的独立审计员私有凭证为 `$runtime/worlds/<id>/auditor.json`，并执行领域 `verify` 记录创世和世界身份。协调器仅用此审计员凭证进行只读健康和历史复核，所有写入仍由真实正常业务角色通过相应业务入口提交。管理员凭证保存在另外的私有位置。

各实例 ID 与世界 ID、领域资源 ID、创世摘要绑定。删除实例在下一计划中的条目仍保留这份注册身份历史，其他实例不得复用该世界权威。

## 审阅并提交期望计划

计划包含当前主程序资源目录摘要和独立核验的主程序制品 SHA-256，以及单调代次、授权结束时间和同时运行槽位上限。一个槽位对应一个实际本机应用监听器。当前运行配置最多同时选择 8 个实例，每份计划最多 32 个实例，授权期限最长 24 小时。CPU、内存及真实隔离宿主的资源配额仍需专门验收。

```powershell
$catalog = & $sahara world resource list | ConvertFrom-Json
$pin = 'REPLACE_WITH_VERIFIED_64_HEX_SHA256'
$world = & $sahara world ledger verify --state-dir "$runtime\worlds\purchase\state" --credential "$runtime\worlds\purchase\auditor.json" | ConvertFrom-Json
$plan = @{
  version = 1
  generation = 1
  catalog_sha256 = $catalog.sha256
  executable_sha256 = $pin
  expires_unix_seconds = [DateTimeOffset]::UtcNow.AddMinutes(30).ToUnixTimeSeconds()
  max_running = 1
  instances = @(@{
    id = 'purchase'; resource_id = 'local-purchase-ledger-v1'
    world_id = $world.world_id; genesis_sha256 = $world.genesis_sha256
    desired = 'running'; priority = 10
  })
}
$plan | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath "$runtime\plan.json" -Encoding utf8
$review = & $sahara world resource runtime preview --root $runtime --plan "$runtime\plan.json" | ConvertFrom-Json
# 独立审阅 world_id、genesis_sha256、制品摘要、实例和授权有效期后批准精确摘要。
& $sahara world resource runtime apply --root $runtime --plan "$runtime\plan.json" --sha256 $review.sha256
```

审批应用会重新检查实际世界和审计员权限，按规范化计划摘要及原子代次检查提交。相同代次与摘要的精确重试返回既有结果。更改期望运行实例、优先级、期限或槽位时，提交下一代次。`desired='stopped'` 保留业务世界和身份，停止该实例的协调器监听器。槽位不足时优先级更高的实例获选，同优先级按实例 ID 排序；未选中的实例显示 `waiting_capacity`。

## 启动协调器与观察运行结果

在独立本机终端执行前台控制进程。另一终端读取实际观察状态及历史。

```powershell
& $sahara world resource runtime run --root $runtime
# 另一个终端
& $sahara world resource runtime status --root $runtime
& $sahara world resource runtime history --root $runtime --after 0 --limit 100
```

实际启动发布 `ready` 前会验证预期世界和历史，并对真实回环监听器发起鉴权 HTTP `verify`。每次新请求检查当前持久计划、控制器代次、租约及允许的真实观测；启动中的监听器仅开放审核探针。计划替换会撤销旧代次的新请求资格并重建受管理监听器。之前已经接纳的业务事务继续受其领域数据库事务规则管理。

一个稳定私有全局 OS 锁限制本地控制器，每个控制器 epoch 另持有自己的 OS 锁。`status` 只有在两个对应实际锁均持有、观测有效且授权未过期时才把先前实际验证状态显示为 `ready`。常规新请求也要求八秒内的有效健康观测。失联或不可证明的存量观测保留原始记录，有效状态显示 `unobserved`。控制器停止、失权或授权到期时关闭其实际监听器。有序停止等待实际请求处理器退出并验证最终业务状态，将最后一次真实提交的证明持久化。紧急终止后可以重新运行已批准且未过期的计划，重开真实业务状态。

新控制器拒绝曾独立验证过的世界版本回退及丢失已验证历史前缀的高版本分支。最高已观察的版本、状态摘要和链头摘要会持久保留，水位索引必须与最近一条含验证证明的历史观测一致。实际 HTTP 历史证明跨代次继续核验。若主动恢复较旧快照确实有业务需要，须使用独立审阅的新恢复世界与运行权威，源注册实例保留原已确认的水位。

运行历史是本机未签名观测和领域内部摘要，使用有界本地历史与可复核的业务审计记录。它的真实 CPU、内存和网络隔离拓扑，以及与区域控制、KVM 资源池的共同调度，仍需要对应宿主和部署验收。

## 独立本机进程验收

`eval/study/runtime-live.py` 从一个已核验的实际程序创建两个全新合成世界，验证独立 OS 控制进程、优先槽位、实际业务请求、进程突然退出、恢复及授权到期。测试目录在调用者提供的本机私有目录下生成并清理。

```powershell
python -B ./eval/study/runtime-live.py --sahara $sahara --sha256 $pin --workspace 'D:\private'
```
