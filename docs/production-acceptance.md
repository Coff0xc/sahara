# 生产验收与发布演练 / Production acceptance and release rehearsal

当前状态为**试点**。自动化使用隔离环境与合成数据。独立的中英文分析员盲测、代表性正常流量误报估计，以及目标站点的恢复和上线审批仍待完成。每个企业站点分别记录部署区域、角色、数据驻留、留存期限、访问审计负责人和升级批准人。

Current status is **pilot**. Automated evidence comes from isolated runs with synthetic data. English and Chinese blind reviews, a representative benign-traffic false-positive estimate, and recovery and cutover approval at the deployment site remain open. Record the region, data residency and retention, role owners, audit owner, and release approver for each site.

## 角色与凭据 / Roles and credentials

| 角色 / Role | 最小边界 / Required boundary |
| --- | --- |
| 中心 / Hub | Restrict the admin and approver credentials to the control service. An explicitly deployed shared-state gateway also requires the matching audit and privacy keys and belongs inside the hub's trust boundary. Publish the direct control port on loopback. The split ingress proxies only the exact node API routes over TLS and uses a read-only certificate mount. The hub has a dedicated state volume. |
| 节点 / Node | Use a unique registered node token, evidence key, privacy key and state volumes. The correlation key is intentionally shared across this hub's cohort. Send each generated `node.env` once over a restricted channel and store it with mode `0600`. Install the trusted hub CA and keep hostname verification enabled. |
| 管理入口 / Management | Set `TRAP_ADMIN_BIND` in `admin.env` to a management interface or loopback behind a private gateway. The host health check follows that bind on 443. The access service receives the login verifier. Management login and the control API bearer token are separate checks. Keep 9000, 9080, 9081 and 9082 off public interfaces. Plan certificate issuance before using a private bind. The shared public ACME policy requires certificate reachability. Use corporate TLS termination or a site-issued certificate for a private management endpoint. |
| 独立 AI 日志 / AI journal | The standalone journal gets its own writable volume and evidence key. The control process mounts the journal read-only. Port 8443 routes the allowed AI API paths to loopback 9083 by default. Select 9084 via `TRAP_PUBLIC_AI_UPSTREAM_PORT` only when the independent `public-ai` profile is deliberately deployed. |

轮换节点凭据时，先记录当前版本和待发量，再通过管理接口按版本轮换。安全分发新值，使用同一组持久卷重建节点容器。核对旧凭据被拒绝、新凭据通过、其他节点仍正常以及审计中的 `node_rotated`。吊销时核对 `node_revoked`。证据密钥单独轮换，保留恢复旧证据所需的对应密钥代次。审计或回执中只记录代次和事件 ID。

Rotate one node at a time using the current credential version. Distribute the replacement privately and recreate services with their existing volumes. Verify the rejected old token, accepted replacement, unaffected peer node and the audit entry. Rotate evidence keys separately and retain the key generations needed to recover historical evidence.

## 网络与最小权限 / Network and privilege

从 Git 检出目录用实际部署的私有环境文件执行角色检查。单机运行 `standalone` 和 `admin`。拆分部署在中心运行 `hub`，在每个采集节点运行 `node`，在管理主机运行 `admin`。以下命令只输出固定状态码。

Run the role check with the actual private environment files. Use `standalone` and `admin` for a single VM. In a split installation, check the hub, every node and the management entry independently. The checks print status codes only.

```sh
python3 deploy/check-role-isolation.py hub --env-file "$HUB_COMPOSE_ENV"
python3 deploy/check-role-isolation.py node --env-file "$NODE_COMPOSE_ENV"
python3 deploy/check-role-isolation.py admin --env-file "$ADMIN_COMPOSE_ENV" --private-admin
python3 deploy/check-role-isolation.py standalone --env-file "$STANDALONE_COMPOSE_ENV"
```

- **单机 / Single VM.** Use the existing dedicated-host [standalone provisioning](../deploy/standalone.md). Install the `sahara_egress` and host tables before running containers. The public bridge permits same-bridge communication so collectors can submit to control. Control authorization remains required. The standalone firewall blocks new cross-bridge, host and external connections from the collectors.
- **拆分 / Split.** Install `apply-network-policy.py` and `sahara-split-egress.service` on Linux hosts running the hub or nodes. Put the destination policy in `/opt/sahara/split-egress.json` and require `sahara-split-egress.service` before Docker in that host's Docker unit drop-in. Apply or reload the policy before starting the services. It covers bridges named `br-sah-node*`, `br-sah-agent*`, `br-sah-model*` and `br-sah-edge*`. Assign unique suffixes with the Compose bridge settings if projects share a Docker host. The installer replaces only its named nftables table. Preserve the host's inbound firewall rules and confirm the management binding from the deployment network.
- **出站 / Egress.** Allow exact IPv4 or IPv6 addresses and TCP ports in `node` or `hub`. Keep the node list limited to the designated TLS ingestion endpoint. The hub list covers explicitly approved SIEM, notification and model endpoints. Both lists default to empty and the ingress bridge permits replies to established traffic. Compose configures local-only DNS upstream. When required, pin approved endpoint names with Compose `extra_hosts` and retain the names for TLS verification. Coordinate IP changes before cutover. The optional Agent uses a separate bridge with a loopback-only published port. Follow the [node egress guide](../deploy/node-egress.md) to pin the hub address, restrict both bridges and verify the gateway address before enabling the profile.

```json
{
  "node": [{"ip": "192.0.2.10", "port": 9443}],
  "hub": [{"ip": "2001:db8::20", "port": 443}]
}
```

示例仅用于说明格式。使用实际批准的地址。在隔离的 Linux namespaces 中运行 `sudo unshare --net --fork bash eval/deploy-acceptance/check-egress.sh` 验证已放行与被阻断的普通 TCP 连接。另用站点测试流量核对上线后路由、VPN、DNS、TLS、本地卷权限和重启持久性。

Use the site's approved addresses in the policy. Run the namespace test above to exercise allowed and blocked TCP connections without reaching external services. Verify routing, VPN, DNS, TLS, state volume ownership and the effective rules after a restart at the intended site.

## 发布物 / Release assets

在干净检出目录，用 Python 3.12、`go.mod` 声明的 Go 工具链以及 Docker Buildx 运行以下命令。在 Linux amd64 主机复验，镜像以本地归档交付。

Run from a clean checkout on Linux amd64 with Python 3.12, the Go toolchain declared in `go.mod`, and Docker Buildx. Use a new output directory.

```sh
python3 scripts/build-release.py --output dist/candidate
(cd dist/candidate && sha256sum --strict --check SHA256SUMS)
```

发行候选构建流程从解包的源码独立构建全部五个 Go 入口。主程序目标为 Linux、macOS、Windows 的 amd64 和 arm64。流程要求核对 Linux amd64 镜像内程序与发行主程序逐字节一致，并检查容器用户和版本。`release-provenance.json` 记录提交、源树、镜像配置摘要、产物摘要和历史回退提交。CycloneDX 清单涵盖各目标链接的 Go 模块和镜像中的 Debian 包。各非本机目标的交叉构建和依赖通知检查通过后，仍需目标系统上的启动验证。当前源码版本为 `2.14.0-dev`，控制库 23；历史演练不代替该候选树的验证。

### 核对发行候选目录

`release-provenance.json` 的 `sha256` 应恰有 12 个文件。`SHA256SUMS` 还包含来源记录本身，共 13 行。整个发布目录共 14 个文件。额外的报告、签名、运行数据或源码包旁的 JSON 清单均不能混进这个目录。签署人应保留一份原始交付目录，另按[离线更新说明](offline-updates.zh-CN.md)准备签名交付件。仅核对同一渠道下载的校验和无法证实发行方身份。

| 交付内容 | 文件名 |
|---|---|
| Windows 主程序 | `sahara-windows-amd64.exe`、`sahara-windows-arm64.exe` |
| Linux 主程序 | `sahara-linux-amd64`、`sahara-linux-arm64` |
| macOS 主程序 | `sahara-darwin-amd64`、`sahara-darwin-arm64` |
| Linux amd64 隔离辅助程序 | `sahara-guest-linux-amd64`、`sahara-hivm-linux-amd64` |
| 配套文件 | `sahara-image-linux-amd64.tar`、`sahara.sbom.cdx.json`、`sahara-source.tar.gz`、`release-notes.md` |

先通过独立可信渠道核对源码包摘要，再解压到新的空目录。在解压目录内用 GNU `sha256sum --strict --check SOURCE-SHA256SUMS` 检查清单所列文件。该清单不校验自身，也不检查额外文件。包内有 `LEGAL.md`、`SECURITY.md`、`third_party/` 许可、`docs/` 运行手册、[离线场景编辑器](scenarios/editor.html)、[离线状态模板编辑器](status-template-v2/editor.html)及其公开样例。[单独打包源码](source-maintenance.md)时默认生成的外置 `.tar.gz.json` 仅供单独制包使用。

### 从已核验的发行候选主程序开始

1. 按操作系统和处理器选择上表中的一个主程序。单文件发行程序可以直接独立运行。先独立核对来源与摘要，保留原始文件名和交付件。可用[离线安装向导](wizard-install.zh-CN.md)将核实后的主程序复制到全新、当前用户专用的程序目录，Windows 副本命名为 `sahara.exe`，Linux 和 macOS 副本命名为 `sahara`。站点数据放在程序目录外。
2. 在该目录打开终端。Windows 运行 `.\sahara.exe self-test`。Linux 和 macOS 先对已核实的副本执行 `chmod 700 ./sahara`，再运行 `./sahara self-test`。这一步只在临时站点[自检](self-test.zh-CN.md)。
3. 用 `.\sahara.exe local --show-path` 或 `./sahara local --show-path` 核对默认数据目录。首次创建时按[安装与登录](setup-wizard.zh-CN.md)执行 `.\sahara.exe local` 或 `./sahara local`。无浏览器设备使用[终端安装](setup.zh-CN.md)。
4. 已有站点先保留旧程序和[经核验的整站备份](site-snapshots.zh-CN.md)，再做[更新预检](offline-updates.zh-CN.md)。旧控制库按[受管站点迁移](site-upgrade.zh-CN.md)或[独立中心迁移](control-upgrade.zh-CN.md)操作，切勿覆盖原目录。上线前独立演练[恢复流程](recovery-operations.md)。

The current release process requires six standalone native programs, two Linux amd64 Firecracker helpers, a Linux amd64 image archive, CycloneDX inventory, source with embedded `SOURCE-SHA256SUMS`, and release notes. The 13-line `SHA256SUMS` also covers `release-provenance.json`. Verify provenance independently before copying the correct program to a fresh user-owned directory. Run `self-test` before creating a new site. Review the migration and recovery plan first for existing sites. The explicit stable release workflow requires a matching stable tag on `main` and a separate publish request after sign-off. Signed offline updates require a separate trust and signing process.

## 上线判定 / Cutover decision

使用[误报与恢复验收](cutover-criteria.md)记录站点预算、可复算实验和候选判定。当前中英文真人盲测均为 0 对，代表性正常任务误报率未知。

Use the [false-positive and recovery criteria](cutover-criteria.md) to run the candidate checks and record the site budgets. English and Simplified Chinese blind-review coverage is currently zero pairs. The representative benign false-positive rate is unknown.

| 项目 / Gate | 通过依据 / Evidence to record |
| --- | --- |
| 容量与恢复 / Capacity and recovery | Record the target topology, workload, p95, sustained and peak rates, retained volume size, queue budgets, measured RTO/RPO and approved targets. Require zero loss for observations durably queued within the agreed outage envelope. Measure checkpoint rollback loss separately. Repeat backup, restore and rollback in a new state directory with the matching version and key generation. |
| 告警接入 / Alerting | Record a synthetic routine event and an authorized test denial in the approved receiver. Verify counts, deduplication, replay and alert acceptance through a planned outage. Keep proof of delivery, backlog monitoring and an on-call escalation path. |
| 正常任务误报 / Benign false-positive budget | Before collecting results, record the maximum acceptable high-severity false-positive rate, denominator, locales and workflow strata, confidence level and permitted alert queue cost. Count independently labeled normal task runs, with repeated observations grouped by independent unit. Record the count, denominator and confidence bounds. Require the upper confidence bound to meet the approved budget. Missing labeled samples leave this gate open. |
| 调查复核 / Analyst review | Record independent English and Chinese paired evaluations of raw events versus task timelines, including time, checks, errors, missing evidence and manual review triggers. Keep operator identity unknown when unsupported by evidence. |
| 发布决定 / Release decision | Record the approved candidate SHA and image digest, per-gate links, remaining opt-in features, approval owner, maintenance window and rollback authority. A failed or missing gate keeps that deployment at pilot status. |

基础 HTTP/SSH 遥测、注册节点 TLS、留存和管理 API 可在对应拓扑复验。跨协议任务链、MCP 恢复、可选 Public AI 和 独立网桥上的 Agent 按各自的启用条件在隔离试点验证。模型适配、真人分类、跨区域容量与自动主中心故障切换没有生产验收。证据缺口、低置信分类、恢复点后的已确认缺失和死信都需要人工复核。

Use the [capacity baseline](../eval/capacity/RESULTS.md), [recovery drill](../eval/recovery/RESULTS.md), [recovery runbook](recovery-operations.md), [SIEM verification](siem-export.md) and [comparative evaluation protocol](../eval/study/README.md) to reproduce the lab evidence. Treat single-center availability, cross-region residency and organization-specific error budgets as deployment constraints. Review absent evidence, low-confidence classifications, missing acknowledged events after rollback, and dead letters by hand.
