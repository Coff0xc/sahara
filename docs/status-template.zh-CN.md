# Telnet 和静态状态模板

本文介绍默认的 v1 静态目录。要为同一组组件定义多个只读阶段，请参阅 [v2 模板、可部署样例与回退说明](status-template-v2/README.zh-CN.md)。两个版本复用相同的监听器与配置。

独立 HTTP 传感器可以增加两个可选的只读 TCP 服务。Telnet 使用受限的 NVT 文本协商，纯文本通道使用 CRLF 行协议。两个端口可以共用同一份数据，例如虚构的打印队列或包装线。均默认关闭，不需要登录。服务不请求身份信息、不回显输入、不提供命令执行、上传、代理、动态脚本或宿主机文件访问。两个端口均未提供传输加密。请只在获授权的隔离范围内使用，客户端关闭自动登录。

**这两个服务不会生成中心登录事件。** 只统计固定命令类别、连接、流量和拒绝等计数。不要以状态查询次数推断攻击者身份或凭据命中。

## 预检模板

不需要连接控制中心，也不会打开监听器。以下命令打印内置样例并检查格式。

```sh
sahara status-template --sample | sahara status-template
```

可用[虚构包装线模板](status-template-v1/packing.example.json)检查自定义内容。标准输入只检查内容和大小。

```powershell
Get-Content -Raw docs/status-template-v1/packing.example.json | sahara status-template
```

该模板的预期摘要如下。摘要使用经校验的数据重新编码后计算，空格和换行不影响结果，组件顺序会影响结果。

```json
{"schema":"sahara.status.v1","components":3,"state":"degraded","sha256":"d3b221b26ffb80b84c2e87c0e44290d91cfba86c95ebee0ccf41fc96b1607db2"}
```

实际启用自定义模板前，请将经审核的合成数据独立保存到受限的本机目录。使用规范绝对路径和 `.status.json` 后缀。Unix 目录和文件建议分别为 0700、0600，Windows 使用仅允许服务账号等受信主体访问的 ACL。文件需为单一硬链接的常规文件，不支持共享路径或符号链接。使用服务账号运行文件预检，验证权限及内容。

```sh
sahara status-template --file /srv/sahara/private/packing.status.json
```

不要把模板的内容当作秘密。合规字段会直接返回给连接者。严禁真实标识、机密、地址或个人数据。模板仅在监听前读入一次。预检通过后仍需重启传感器使变更生效，失败时不会悄悄使用内置数据替代。替换前应保留上一版及摘要，回退时重新校验并重启。

## 启用和停用

在独立 `serve sensor` 的角色配置中按需设置以下项目。`setup` 管理的站点、其他角色和单机备份恢复不启用额外服务。

| 配置 | 约束 |
| --- | --- |
| `TRAP_TELNET_PORT` | 0 关闭，1 至 65535 开启。未指定模板时使用内置 `print-queue` 数据 |
| `TRAP_STATUS_PORT` | 0 关闭，1 至 65535 开启。纯文本通道必须提供模板 |
| `TRAP_STATUS_TEMPLATE_FILE` | 一个经过预检的本机私有文件。只要配置就会应用于启用的两个通道。两个端口均关闭时需移除此项 |

端口必须相互独立并避开其他监听器。示例配置仅针对隔离的临时独立传感器。仍需完成原有节点注册与控制中心策略配置。

```dotenv
TRAP_TELNET_PORT=10023
TRAP_STATUS_PORT=10024
TRAP_STATUS_TEMPLATE_FILE=/srv/sahara/private/packing.status.json
```

```sh
sahara serve sensor --host 127.0.0.1
```

附属端口跟随 HTTP 传感器的主机绑定。任一附属监听器初始化失败时，已打开的附属端口回滚并返回错误。实际监听中断会让传感器退出，运维侧应核查端口占用。停用时将两个端口设置为 0、移除模板路径并重启。关闭服务会中止等待中的会话并释放连接。

## 可复用模板契约

第三方模板作者只需提供静态数据。[JSON Schema](status-template-v1/schema.json)采用 [Draft 2020-12](https://json-schema.org/draft/2020-12)。启用前还需通过上述 CLI 检查跨字段约束和文件安全。

- UTF-8 JSON 最多 8192 字节，根对象只接受 `schema`、`service`、`version`、`components`。要求字段精确拼写且不重复。`schema` 固定为 `sahara.status.v1`。
- `service` 和每个 `name` 是 1 至 24 个字符的小写 ASCII 标识符，以字母开头，可含数字和单连字符，不能以连字符结尾。登录、口令、令牌等保留字不能作为名称分段。`version` 使用三个以点分隔的十进制整数，每段为 0 至 999，不使用多余前导零。
- `components` 含 1 至 12 个组件，名称不可重复。每项必须含 `name`、`state`、`jobs` 和 `capacity`。容量整数为 1 至 10000，任务数整数介于 0 和该组件容量之间。服务取最严重的组件状态，按 `ready`、`maintenance`、`degraded`、`offline` 排列。它表示合成业务状态，传感器自身的健康情况另行报告。
- 此模板不加载第三方二进制、脚本或规则。控制字符、路径、外部地址、未声明字段、动态占位符和自定义回复都不属于格式。

## 普通客户端

两种通道连接后均收到 `220` 欢迎行。输入只支持下表所列 ASCII 查询，大小写不敏感。每条返回一行 CRLF 文本。

| 查询 | 包装线示例 |
| --- | --- |
| `HELP` | `200 HELP STATUS LIST SHOW <component> VERSION QUIT` |
| `STATUS` | `200 packing-line state=degraded components=3` |
| `LIST` | `200 sorter labeler dispatch` |
| `SHOW sorter` | `200 sorter state=ready jobs=11 capacity=30` |
| `VERSION` | `200 packing-line 2.1.3` |
| `QUIT` | `221 Bye.` 并关闭 |

不存在的合法组件返回固定 404，连接仍可用。未支持的语句返回固定 500 并断开，不回显参数。畸形、超时、预算用尽或策略拒绝时可能直接关闭。服务不主动发起其他连接，查询按加载时的内存数据回答。

Telnet 启动时双向请求抑制 Go Ahead，处理 WILL、WONT、DO、DONT，拒绝其他选项。支持有限的 AYT、EC、EL、NOP 和 GA，支持退格和删除字符。IP、BREAK、AO 结束会话。未请求的子协商仅在严格边界内丢弃。按行终止支持 CRLF，另兼容发送 LF 或 CR NUL 的行式终端。未启用二进制、环境、回显、认证或终端类型收集。纯文本通道只接受 CRLF。协议背景可参阅 [RFC 854](https://www.rfc-editor.org/rfc/rfc854.html) 和 [RFC 858](https://www.rfc-editor.org/rfc/rfc858.html)。

## 运行边界和排障

- 所有附属协议共享 64 个连接名额和传感器的频率限制。每条连接最多 8 秒、32 条查询。状态协议接收总预算为 8192 字节，每行正文最多 510 字节。Telnet 每条连接最多 48 个 IAC 控制序列，子协商内容最多 128 个解码字节。
- 控制中心策略尚未就绪、过期、暂停或来源受限时不发欢迎行。已开启的会话会在查询、协商和返回前复核。控制中心离线后的有效时限以传感器现有策略新鲜度为准。
- 从同机回环访问 `GET /_sensor/healthz`，查看 `lure_protocols.listeners.telnet`、`lure_protocols.listeners.status` 和 `lure_protocols.status_template`。对照预检摘要可以判定生效模板。监听器计数为进程生命周期统计，停机和每分钟也会输出固定分类的 `lure_stats`。
- `Negotiations` 统计收到的选项协商。`Help`、`Status`、`List`、`Show`、`Version`、`Quit` 仅统计支持的查询，`Refused` 统计拒绝次数。`Malformed`、`Limited`、`TimedOut` 分别指格式、预算和超时。这里只记录固定类别，无未识别输入、查询参数或模板路径。监听流量统计复用传感器的聚合计量。原有协议行为见[低交互协议兼容范围](low-interaction-compatibility.zh-CN.md)。

## 本机合成回归

```sh
go test ./internal/lureproto ./internal/config ./internal/app -run 'Test(Telnet|Status)' -count=1
```

可选的实客户端回归使用 [Python 3.12 telnetlib](https://docs.python.org/3.12/library/telnetlib.html)、Python 标准 TCP 客户端和启用 Telnet 支持的 [curl](https://curl.se/docs/manpage.html)。仅访问临时回环监听器，禁用 curl 用户配置及代理。Python 3.13 已移除标准库 telnetlib，请使用单独的 Python 3.12 测试环境。

```powershell
$env:SAHARA_TEST_TELNET_CLIENTS='1'
go test ./internal/lureproto -run TestTelnetRealClients -count=1 -v
```
