# 首轮本机复验记录

> 保留首轮问题及当时的复现条件。当前候选的重新验证范围见[第二轮交付说明](round2.zh-CN.md)。

基线 `84d5a028bec9b830ac24d1e265040a233dfcc74e`。Windows amd64，Go 1.27.5 自动工具链。测试仅运行仓库自带的受控及合成样例，没有连接现场节点。

## 已完成的定向验证

| 验证 | 结果与边界 |
|---|---|
| 主程序版本 | `2.14.0-dev`，schema 22；可编译执行。 |
| `eval/agent-lab` 默认演示 | 8 条样例输出，正常退出，临时工作环境。 |
| `eval/agent-lab/report.py` | 复算 JSON 与仓库保存汇总完全相同；不是重新执行 120 场模型实验。 |
| 历史回放与防御对照 | 通过；受控审批样例的四策略结果可复算。 |
| `case-verify` | 合成案件版本 4，10 个事件、1 个证据缺口和 1 个 shadow finding，经仓库测试公钥验证通过。 |
| Go 核心专项测试 | `risk`、`workflow`、`world`、`defenselab`、`casework`、`trial`、`study` 通过。`engine` 的 `TestPairedObservationChecksIdentityAndReplayBeforeCapacity` 失败。 |

## 全量测试

首次 `go test ./...` 在 C 盘临时目录因磁盘空间不足中断，实查 C 盘剩余约 0.05 GiB，而 D 盘约 885 GiB。编译输出和写库因磁盘耗尽造成的错误不能认定为源码缺陷。

已在 `D:\Project\Github\sahara-review-build-84d5a02` 下为本次复验创建独立编译缓存和临时目录，使用 `go test -p 2 ./...` 重试。输出保存在 `test.stdout.log` 和 `test.stderr.log`。这次无需删除用户已有缓存或文件。

第二次全量测试已经结束，共返回 69 个 Go 包结果。49 个通过，9 个失败（其中 delivery 包因超时失败），11 个没有测试文件。没有再次出现 C 盘空间不足导致的编译错误，标准错误文件为空。全局结果 `FAIL`。

| 全量复验 | 数量 |
|---|---:|
| 通过 | 49 |
| 失败或超时 | 9 |
| 无测试文件 | 11 |
| 合计 | 69 |

失败包为 `deploy/workflow-init`、`eval/study`、`internal/app`、`internal/backup`、`internal/control`、`internal/delivery`、`internal/engine`、`internal/nodes`、`internal/store`。HTTP/MCP sensor、terminal、publicai、aidecoy、agentgateway、defenselab、defensereview、casework、trial、workflow、world 等测试包通过。通过表示本次运行的测试成功，不能作为全部产品能力的证书。

| 已确认的测试问题 | 实际错误 | 初步归因及产品处理 |
|---|---|---|
| `deploy/workflow-init` `TestJobPilotPrivateConfiguration` | `unsafe environment file control` | 测试直接比较 `os.Stat().Mode().Perm()` 与 POSIX `0600`（`main_test.go:22`）；Windows 需要适配原生文件访问权限检查。 |
| `eval/study` `TestCutoverRecomputesEvidenceAndFailsClosed` | `cannot run offline site verifier with python3, check runtime and review key dependencies` | `eval/recovery/verify.go:46` 固定执行 `python3`，当前 Windows 此名称解析至 WindowsApps，而 `python.exe` 位于独立 Python 3.12 安装。需进一步确认可执行文件及依赖，改进运行时发现和错误信息，不直接归因验证逻辑。 |
| `internal/app`、`internal/backup`、`internal/control`、`internal/engine`、`internal/nodes`、`internal/store` | `replica requires a private regular file` | `internal/store/replica.go:202` 采用 POSIX 权限位；须按平台实现等价访问安全验证，Unix 不降低权限约束。 |
| `internal/delivery` `TestOutboxTenThousandEventsSurviveRestartAndDrain` | 包测试在 10 分钟上限超时 | 测试包含 10,000 条逐次持久入队、归档、重启及逐条清理。当前 Windows/D 盘负载下未能完成；尚未区分存储延迟和实现成本，不宣称存在数据丢失。需要测量真实目标存储的同步写入耗时和吞吐。 |
| `internal/store` `TestCheckpointTailRechecksActualWAL` 的 `stable`、`outdated` | 两个 WAL 检查点断言均失败 | 在两次全量运行中均出现，单独原因尚未复核。需要独立受控重跑并分析当前操作系统、文件系统、时序与 SQLite 版本。不能归结为其他副本权限问题。 |

原始日志保存在 [本地复验记录](<D:/Project/Github/sahara-review-build-84d5a02/test.stdout.log>)；本文件保留可公开阅读的本机验证摘要。发布与 CI 的既有 Linux 验证需按对应版本解释，不能用本次 Windows 失败推断其全部平台失败。

测试只验证运行过的项目，现场部署、真实流量、Linux 主机 KVM、独立存储/电源故障、多种原生系统支持、第三方安全审计及大规模研究实验仍需在对应环境执行。
