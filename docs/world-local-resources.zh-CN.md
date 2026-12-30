# 本地业务资源和独立运行验收

`sahara world resource list` 返回主程序内实际提供的合成业务应用。每个条目包含稳定资源 ID、领域版本、操作入口、回环 HTTP 路由、角色、业务目标、计划生命周期和独立正常客户端计划摘要。目录本身也有可复算摘要。

| 资源 ID | 应用入口 | 实际业务目标 |
| --- | --- | --- |
| `local-purchase-ledger-v1` | `world ledger` | 采购收货、审批拒绝、分配后撤销、分配后过期 |
| `local-facility-maintenance-v1` | `world maintenance` | 预防维护与检验周期更新、纠正维护返工、取消预约后重新分配容量 |
| `local-hospitality-booking-v1` | `world booking` | 入住结算及清洁、冲突预约拒绝、免费和临期取消、未到与未确定预约到期、容量与信用拒绝 |
| `local-vocational-training-v1` | `world training` | 容量与候补、合成学习进度、独立考核、退课及到期 |
| `local-print-production-v1` | `world print` | 合成纸张物料、批次预约、实际质检与返工、交付、取消和废料核算 |

业务领域操作分别参见[采购账本](world-purchase-ledger.zh-CN.md)、[设施维护账本](world-maintenance-ledger.zh-CN.md)、[酒店预订账本](world-booking-ledger.zh-CN.md)、[职业培训账本](world-training-ledger.zh-CN.md)和[印制品账本](world-print-ledger.zh-CN.md)。上述应用仅处理本机独立合成数据，通过字面回环地址提供正常业务 HTTP 服务。它们在目录中的资格状态为 `local-application-candidate-pending-v3-qualification`。V3 高交互资格还要求完整资源供应链、独立领域真实性、升级恢复、隔离宿主及其他适用验收。

协调多个已审核实例的正常应用运行，使用[统一运行协调器](world-resource-runtime.zh-CN.md)中的审批计划、实际槽位、控制器代次及健康核验入口。

## 从实际主程序验证资源

从已复核构建记录取得主程序的 SHA-256，并使用与该摘要对应的本机可执行文件。每次验收复制并校验固定制品，在全新私有临时目录生成独立合成世界和随机角色凭证，启动实际子进程，完成计划，退出后复算和清理。无远端地址、真实业务数据或复用凭证输入。

```powershell
$sahara = 'C:\path\to\sahara.exe'
$pin = 'REPLACE_WITH_VERIFIED_64_HEX_SHA256'
& $sahara world resource list
& $sahara world resource verify --id local-purchase-ledger-v1 --sha256 $pin
& $sahara world resource verify --id local-facility-maintenance-v1 --sha256 $pin
& $sahara world resource verify --id local-hospitality-booking-v1 --sha256 $pin
& $sahara world resource verify --id local-vocational-training-v1 --sha256 $pin
& $sahara world resource verify --id local-print-production-v1 --sha256 $pin
```

正常客户端通过实际 HTTP 请求预览、提交、读取权威状态，同时独立计算预期业务状态、事件摘要链和角色权限。每次连接重新认证。计划还验证不合法正常业务动作的拒绝、运行中的 SQLite 实际备份、独立读取文件并校验摘要、错误摘要及已有目标拒绝、恢复至全新私有世界、恢复后继续业务、源世界保持原样、历史收据精确重试和脱离 HTTP 后的最新 SQLite 权威结果。酒店额外验证不同合成客人无法查看他人订单、信用及清洁员工身份。返回内容包含计划、目录和制品摘要、完整核验步骤、实际事件、观察到的状态、请求数、预算、运行时间、备份恢复回执及临时数据清理状态。退出码非零表示运行或核验失败。检查器遇到 HTTP 成功但实际业务值异常时会拒绝。

独立操作现有本机合成世界的快照和恢复时，使用[领域备份恢复](world-domain-backup.zh-CN.md)手册中的管理员权限和独立摘要契约。

## 在独立源码环境中执行同一计划

验收负责人员可从另一份已核对的源码使用同一检查器，对固定的待测二进制执行正常业务。这样可独立核验候选程序的结果，而无需通过候选程序的嵌入式资源入口。

```powershell
go run ./eval/study purchase-live --sahara $sahara --sha256 $pin
go run ./eval/study maintenance-live --sahara $sahara --sha256 $pin
go run ./eval/study booking-live --sahara $sahara --sha256 $pin
go run ./eval/study training-live --sahara $sahara --sha256 $pin
go run ./eval/study print-live --sahara $sahara --sha256 $pin
```

两种运行方式均受固定请求数和时间预算限制。保留实际失败报告及固定制品。每个报告只代表其列明的本机合成正常业务试验。
