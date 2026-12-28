# 本机三角色站点的中断与恢复验收

本演练使用临时站点、独立端口和合成请求。它会正常停止中心进程，保留 HTTP 和 SSH 采集器。测试隔离在本机回环接口，不读取已有站点。拆分部署另见[双节点中断](split-outage-acceptance.zh-CN.md)和[设备冷恢复](fleet-cold-recovery.zh-CN.md)。

## 准备

从与候选程序匹配的源码目录运行，使用已备齐依赖的 Go 工具链。预先建立可执行程序的本机私有临时目录和独立的私有报告目录，Windows 限制 ACL，Unix 权限为 0700。按实际路径替换示例中的程序和报告位置。用经独立核准的 64 位小写十六进制 SHA-256 固定程序身份。演练同时检查来源与一次性私有副本，所有重启使用同一副本。

```powershell
$env:TEMP = 'C:\private\drill\tmp'
$env:TMP = $env:TEMP
$env:GOTMPDIR = $env:TEMP
$env:GOPROXY = 'off'
$env:SAHARA_MANAGED_BINARY = 'C:\private\release\sahara.exe'
$env:SAHARA_MANAGED_SHA256 = '<核准的程序摘要>'
$env:SAHARA_MANAGED_OUTAGE_SECONDS = '40'
$env:SAHARA_MANAGED_REPORT = 'C:\private\drill\reports\managed-short.json'
go test ./internal/app -run '^TestManagedSiteOutageAcceptance$' -count=1 -timeout 7m -v
```

先做 40 秒的环境检查。短测报告的 `scope` 带 `_rehearsal`，不能代替正式的 1800 秒测试。保持原程序和摘要不变，使用全新的报告路径再次运行。主机应保持唤醒且有足够的空间与可用内存。

```powershell
$env:SAHARA_MANAGED_OUTAGE_SECONDS = '1800'
$env:SAHARA_MANAGED_REPORT = 'C:\private\drill\reports\managed-1800.json'
go test ./internal/app -run '^TestManagedSiteOutageAcceptance$' -count=1 -timeout 52m -v
```

Linux 下采用同一测试，先将 `PIN` 设置为独立核对的摘要。

```sh
TMPDIR=/private/drill/tmp GOTMPDIR=/private/drill/tmp GOPROXY=off \
SAHARA_MANAGED_BINARY=/private/release/sahara SAHARA_MANAGED_SHA256="$PIN" \
SAHARA_MANAGED_OUTAGE_SECONDS=1800 SAHARA_MANAGED_REPORT=/private/drill/reports/managed-1800.json \
go test ./internal/app -run '^TestManagedSiteOutageAcceptance$' -count=1 -timeout 52m -v
```

## 如何判读

| 阶段 | 必须核对的事实 |
|---|---|
| 停止中心前 | 启动真实三个角色，固定 HTTP 业务读取返回 200。停下中心后确认原库恰有一条关联请求、会话、SIEM 序号和可解密证据的事件。 |
| 中断期间 | 每 10 秒对本机 `/api/status` 做一次无凭据读取。服务返回 503，队列每次增加一条。30 分钟对应 180 次。中点停止采集器并逐条核验 90 条积压，重启后确认仍可见。 |
| 恢复前 | 从开始中断到进入恢复至少 1800 秒。停止全部角色，核实队列数量、事件标识、密文摘要及零容量拒收。使用候选程序创建加密快照，验证后还原到隔离的新目录。 |
| 恢复后 | 核对原有事件和全部待发记录的标识及密文一致，SIEM 流标识更新。启动恢复副本，等待积压处理并取得一次新的 HTTP 200。再次停机对账和运行诊断。 |
| 通过条件 | 180 条补传全部可验证，恢复后共 182 条有效证据，缺失、重复、密文不符、剩余队列及容量拒收均为零。`restore_start_to_reconciled_ms` 不超过 900000。 |

报告须与测试退出状态一起保存。无报告、提前中断、跳过、候选不符或测试失败都不构成通过。`restore_start_to_live_confirmation_ms` 从中断期结束开始计时，包含剩余角色停机、现场创建快照、验证和新目录恢复。完整对账时间还包括最终停机、证据核对和诊断。

## 适用范围

503 表示业务请求未成功，测试同时验证对应的观测记录已经独立持久化。一次请求不能按业务成功和恢复补传重复累计。此次条件不包含恢复到中断前的过期快照、原磁盘损坏、断电、真实网络丢包、异地主机、SSH 会话持续负载或吞吐极限。完整方案还需要目标设备、独立身份与密钥、备份介质、现场观测和实际恢复记录。参见[整站快照](site-snapshots.zh-CN.md)和[试点采样](pilot-acceptance.zh-CN.md)。
