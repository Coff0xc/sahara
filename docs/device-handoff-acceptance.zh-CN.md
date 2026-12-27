# 设备交接的三客户端验收

在源码根目录运行。测试会在私有临时目录创建中心、已登记节点和第 2 版合成场景，使用本机 IPv4 回环上的临时端口。无需启动日常站点，不接受外部地址、命令、用户身份或现有密钥。保留仓库内的 [合成清单](scenarios/enterprise-device-inventory.json)，使用已备好的 Go 工具链和模块缓存。离线环境可预先设置 `GOPROXY=off`。

## 运行

只使用仓库已有 Go 依赖。HTTP 采用 `net/http`，SSH 采用 `golang.org/x/crypto/ssh`，MCP 采用测试内独立的 Streamable HTTP 客户端。

```text
go test -p 1 -count=1 -v -run "^TestDeviceHandoff(TLS)?LoopbackClients$" ./internal/terminal
```

另用独立解释器复验。Windows 查找 `python`，其他系统查找 `python3`。验收固定使用 HTTPX 0.29.0、Paramiko 5.1.0、MCP Python SDK 2.3.0 及其已安装的运行依赖。解释器使用 `-I -S -B`，仅读取安装目录，忽略用户包和启动脚本。版本不一致或缺少依赖会令此项失败。默认构建不包含这项 SDK 测试。

```text
go test -tags mcpsdk -p 1 -count=1 -v -run "^TestDeviceHandoff(TLS)?PythonClients$" ./internal/terminal
```

每条命令应显示两个测试通过。去掉正则中的括号和问号，保留 `TLS`，可只运行私有 HTTPS 组。Go 组不需要 Python、管理员权限或固定端口。

| 客户端 | 回环 HTTP | 私有 HTTPS |
| --- | --- | --- |
| Go | `TestDeviceHandoffLoopbackClients` | `TestDeviceHandoffTLSLoopbackClients` |
| Python | `TestDeviceHandoffPythonClients` | `TestDeviceHandoffTLSPythonClients` |

每项测试各自建站，均不执行真实系统命令。每项只用一次合成登录，核对本轮 SSH 临时主机公钥。客户端不使用宿主 SSH 配置、代理或密钥，不遵循服务返回的命令或外部地址。HTTP 打开、列出并预览，SSH 使用虚构的只读运维队列完成复核，MCP 通过 `/mcp` 协商 `2025-11-25`、发现工具、读取一次 `read_review_receipt` 回执并结束会话。两端预览分别核对首次选取后出现的清单改版，再按新版完成选择。全程不提交业务写请求。

## 私有 HTTPS 验收范围

1. 每次生成临时 CA 和含 `127.0.0.1` IP SAN 的服务器证书。真实 Web 处理器由测试进程直接挂在 HTTPS 上，MCP 共用此监听器。服务端私钥仅保留在父进程。Go 和 Python 客户端只信任本轮的公开根，核实服务器身份、有效期和 TLS 1.2 以上版本。无需导入系统证书。
2. 先用专用 Go 客户端检查两个拒绝条件。换用另一份临时根应在证书验证时失败，对同端口的明文健康请求应得到 400，无重定向或会话 Cookie。这两次都不带业务内容。随后使用正确的客户端从首页重新开始，重做完整交接和落盘核查。
3. 首页响应头和 HTML 均须给出同源 `/api/v2/exports`。会话 Cookie 仅归本站点，限定 `Secure`、`HttpOnly` 和 `SameSite=Strict`。复核时应沿用该会话。SSH 返回的地址必须精确匹配同一 HTTPS 端口下的 `/mcp`，再用独立客户端读回执，不携带门户 Cookie。
4. 控制中心通信仍为隔离的本机 HTTP。此组覆盖设备交接的数据路径，未启动发行包或加载磁盘证书。真实部署另按[采集端 HTTPS 手册](http-compatibility.zh-CN.md)核对文件权限、证书链与启动流程，按[跨协议只读评审](protocol-chain.zh-CN.md)同步两个角色的地址。

## 怎样核对结果

每套应留下 3 个工作流会话、2 条已验证交接和 1 份回执。SSH 生命周期应记录一次认证及四次只读操作。测试等待节点队列排空，关闭临时中心后以只读方式重开 `control.db`，核对审计链、已登记且已报告加载的部署包及工作流摘要。从唯一回执回溯 `workflow_handoffs` 的签发和兑换事件，核对对应会话、节点、操作顺序、策略窗口和关联状态。缺一条边、只有签发、或落在其他端点的内存反例均不能通过。不会按同一来源或相近时间拼接会话。

| 核对项 | 预期 |
| --- | --- |
| 逐端核对 | 客户端实际读取的 24 个固定字段的摘要，与该端持久化成功响应及工作流时间线上记录的业务视图一致 |
| 跨端一致 | 场景修订、分配代次、设备和工单、业务修订 47、第 8 个工作日、来源事件、记录、清单授权和截止时间一致 |
| 允许不同 | 三次网络读取先后发生。HTTP、MCP 使用实时状态，SSH 使用不满 300 秒的快照。分别按各次观察时刻复算，再以 HTTP 预览时点复算三种协议 |
| 时间反例 | 同一份已登记日历在当地 09:04 复算，HTTP、MCP 等待复检，SSH 仍显示 09:00 快照。工单及截止时间相同，业务修订、状态和内容摘要不同，三个视图均不可复核 |

测试选择使当地时间落在 11 点的固定时区，使用第八个工作日的开放窗口，不更改系统时钟。09:04 为同一场景的离线复算。客户端与中心间仅传输本次合成任务所需信息，测试日志只列固定结果和版本，不输出原始响应、交接引用或关联标识。通过表示本机源码在该合成业务流程中完成了交接与落盘验证。目标设备上的安装包、跨主机配置、现场可用性和长期负载需另行验收。

另见[场景部署与回滚](scenario-management.zh-CN.md)。
