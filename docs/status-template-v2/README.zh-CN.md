# 只读状态模板 v2

**打开[离线可视化编辑器](editor.html)**。下载并解压后，在本机浏览器中直接打开 `docs/status-template-v2/editor.html`。只需这一个文件，无需启动 Sahara。浏览器需要支持本地 JavaScript、文件选择和下载。

第三方作者可以把一组虚构组件的状态变化写进一份 JSON。Sahara 在监听前把它转换为最多八个只读快照。每个连接都有自己的浏览位置，始终从第一阶段开始。两个客户端可以同时查看不同阶段，断线后没有恢复游标。没有定时推进、跨连接写入或后台任务。

两个端口默认关闭。服务仅支持下文列出的固定查询。模板不能定义程序、正则、脚本、回调、登录提示、任意回复或新命令，不能访问本地文件或远程服务。服务不收集口令，不回显输入，不把请求行提交到日志或中心事件库。**模板中的标识符和数据对连接者可见**，只使用经审核的合成内容，切勿填入真实标识、地址或秘密。通道为明文，只在获授权的隔离环境启用，客户端禁用自动登录。

## 选择版本

- [v1 静态目录](../status-template.zh-CN.md) 使用 `sahara.status.v1`。原始查询、样例和摘要保持不变。只启用 Telnet 且未提供模板时仍使用内置 v1。
- v2 使用 `sahara.status.v2` 并要求 `timeline`。两个监听器共享同一份模板。已有客户端可以照常查询初始状态，需要导航时先查 `HELP`，仅当列出 `PHASE NEXT PREV` 时使用。向 v1 发送新查询会返回 500 并关闭连接。
- `version` 是合成服务自身的版本。格式版本由 `schema` 决定。旧版程序不识别 v2，回退程序前先切回已预检的 v1 模板。

## 在浏览器里编排阶段

1. 选择「打印队列」「包装线」或「极简模板」，再点「载入」。也可导入本机的 v2 `.json` 文件。编辑器仅读取所选文件，不连接站点、不发送请求、不安装或启用服务。导入失败保留当前草稿，v1 文件仍用原有预检方式。
2. 在「组件与初始状态」填写合成名称、任务数和容量。移动组件会调整目录顺序，改名会同步各阶段的引用。移除组件前会提示受影响的变更数，确认后将同时移除这些变更。
3. 点「跳到阶段」直接进入当前阶段。初始阶段固定在首位。「在后面插入阶段」会填入一项便于修改的示例变更。请核对它的目标、状态和任务数，再添加其他变更。前移或后移阶段会改变继承关系，阶段内部的变更顺序只影响列表和摘要。
4. 在「只读预览」用箭头逐阶段核对状态、任务数和沿用关系，展开查询回复可看相应的合成文本。点「导出前核对」中的问题可定位到字段。容量越界、空阶段、无实际变化等问题会暂停预览和导出，相关后续阶段标为「待核对」。手机上可用「查看预览」与「返回编辑」跳转。
5. 点「导出 JSON」下载 `sahara-服务名.status.json`。保存后按下文要求存放到私有目录，使用服务账号运行 `sahara status-template --file`，比对 SHA-256、组件数、阶段数、初始与最严重状态。若浏览器无法显示摘要，以命令行预检为准。若两处摘要不同，请暂停使用并核对文件。浏览器无法验证本机权限、配置或运行中的版本。

右上角可切换中文和英文。用 Tab 切换焦点，回车或空格操作按钮，阶段按钮支持方向键、Home 和 End。Ctrl 或 ⌘ 加 Z 可撤销，同时按 Shift 重做，最多保留 50 步。草稿和历史仅存在当前页面内存，刷新或关闭前请导出。**浏览器下载目录不保证私有**，请只使用虚构数据并核对下载后缀。

## 编写与预检

[JSON Schema](schema.json) 提供字段约束，命令行还检查重复键、字节数、组件引用、任务数和实际变化。可从下面两个样例开始。

| 样例 | 各阶段整体状态 | 预检 SHA-256 |
| --- | --- | --- |
| [打印队列](print-queue.example.json) | ready → degraded → maintenance → ready | `0c6ea3e9e22ba7c2fff3fa19b57137066af686aaf61405fd0b11e65020968f4d` |
| [包装线](packing-line.example.json) | ready → degraded → offline → maintenance → ready | `ecb63d8f671f37df3b9c6213c83be8a77673a134be9955660617b8306197bfe3` |

1. 输入为不超过 8192 字节的 UTF-8 JSON。字段须逐字匹配，不允许重复、缺省、额外字段或空值。根对象包含 `schema`、`service`、`version`、`components` 和 `timeline`。
2. `service` 和 `name` 使用 1 至 24 个小写 ASCII 字符，以字母开头，可含数字和单连字符，不能以连字符结尾。禁用登录、口令等保留分段，完整列表见 Schema。版本由三个 0 至 999 的十进制整数以点连接，不加多余前导零。
3. `components` 是第一阶段的有序目录，含 1 至 12 项。每项必须有唯一的 `name`、`state`、`jobs` 和 `capacity`。容量为 1 至 10000 的整数，任务数为 0 至该组件容量的整数。每个阶段的整体状态取最严重的组件状态，严重性从低到高为 `ready`、`maintenance`、`degraded`、`offline`。
4. `timeline` 是有序的 1 至 7 个后续步骤。每步只含 `changes` 数组，至少一项。每项必须同时含已有组件的 `name`、新 `state` 和新 `jobs`。同一步中每个组件只出现一次，状态和任务数至少有一项相对上一阶段发生变化。未列出的组件继承上一阶段的值。容量、名称、顺序和服务版本始终固定。

离线检查无需站点、控制端或监听器。标准输入只验证内容。摘要使用校验后的结构按固定字段顺序重编码计算，保留数组顺序，忽略空白和对象字段顺序。摘要用于比对内容，不能证明作者身份。

```sh
sahara status-template --sample-v2 | sahara status-template
sahara status-template < docs/status-template-v2/packing-line.example.json
```

第一条的预期输出如下。

```json
{"schema":"sahara.status.v2","components":2,"state":"ready","sha256":"0c6ea3e9e22ba7c2fff3fa19b57137066af686aaf61405fd0b11e65020968f4d","phases":4,"worst_state":"degraded"}
```

## 独立传感器的部署与回退

仅适用于已注册、具有有效控制策略的独立 `serve sensor`。由 `setup` 管理的站点不启用这两个额外端口。

1. 保存上一版及摘要。把已审核的编辑器导出文件或 `.example.json` 样例复制到本机私有目录，使用 `.status.json` 后缀，文件为规范绝对路径的 `*.status.json`，不支持网络共享、符号链接或多硬链接。Unix 目录和文件建议分别为 0700 和 0600，Windows 使用限服务账号等受信主体的 ACL。使用实际服务账号执行以下文件预检并核对摘要。

   ```sh
   sahara status-template --file /srv/sahara/private/print-queue.status.json
   ```

2. 在独立传感器角色配置中选择不冲突的端口。仅需普通 TCP 时将 Telnet 端口设为 0。普通 TCP 必须配置模板。

   ```dotenv
   TRAP_TELNET_PORT=10023
   TRAP_STATUS_PORT=10024
   TRAP_STATUS_TEMPLATE_FILE=/srv/sahara/private/print-queue.status.json
   ```

3. 在隔离的本机环境运行 `sahara serve sensor --host 127.0.0.1`。附属端口跟随 HTTP 主机绑定。模板只在启动时加载一次。模板校验失败时启动会报错，附属端口绑定失败时回滚本次已打开的附属端口。
4. 从本机查看传感器 HTTP 的 `GET /_sensor/healthz`，逐项比对 `lure_protocols.status_template` 与预检结果。再用下表的打印队列示例验证查询。
5. 停机后可换回经过预检的上一版文件并重启。完全停用时将两个端口都设为 0、移除 `TRAP_STATUS_TEMPLATE_FILE` 并重启。停机会关闭等待中的连接，计数从下次启动重新开始。

## 查询与边界

普通 TCP 每行以 CRLF 结束，Telnet 的 NVT 协商见 [v1 客户端说明](../status-template.zh-CN.md)。查询不区分大小写。下表为打印队列同一连接的交互顺序，省略 Telnet 控制字节和行终止符。

| 请求 | 返回 |
| --- | --- |
| 连接成功 | `220 print-queue status. Read only. Type HELP.` |
| `HELP` | `200 HELP STATUS LIST SHOW <component> VERSION PHASE NEXT PREV QUIT` |
| `VERSION` | `200 print-queue 2.0.0` |
| `LIST` | `200 renderer scheduler` |
| `PHASE` | `200 schema=sahara.status.v2 phase=1/4 state=ready` |
| `PREV` | `409 Phase boundary.` |
| `NEXT` | `200 schema=sahara.status.v2 phase=2/4 state=degraded` |
| `STATUS` | `200 print-queue state=degraded components=2` |
| `SHOW renderer` | `200 renderer state=degraded jobs=11 capacity=12` |
| `PREV` | `200 schema=sahara.status.v2 phase=1/4 state=ready` |
| `QUIT` | `221 Bye.` 后关闭 |

`PHASE` 只读当前位置。`NEXT` 和 `PREV` 每次移动一步，在任一端越界返回 409，位置不变、连接继续。合法但不存在的组件返回 404。未知命令和导航参数返回固定 500 后关闭。格式错误、超限和策略变更可能直接断开连接。

- 每条连接最多 8 秒、32 条查询、8192 字节输入，单行正文至多 510 字节。边界拒绝也消耗查询次数。Telnet 每连接至多 48 条 IAC 控制序列，单次子协商上限 128 个解码字节。所有附属协议共享 64 个连接名额及传感器速率限制。每次查询和回复前检查有效策略，暂停或过期后禁止继续读取。
- `lure_protocols.status_template.state` 始终表示第一阶段，`worst_state` 表示所有合成阶段的最严重状态。两者都不能用来判断传感器是否在线，也不代表某个客户端正在浏览的阶段。
- `lure_protocols.listeners.status` 和 `.telnet` 分别记录 `Phase` 查询次数以及成功移动的 `Next`、`Prev` 次数。`Boundary` 是 `Refused` 的子集，不要相加。流量按协议汇总，不添加组件、输入或客户端标识标签。计数不能证明客户端收到了回复。

## 本机验收

### 离线编辑器

以下示例假定本机 Python 已安装 Playwright，并已备好 Chromium。可设置 `SAHARA_UI_CHROMIUM` 指定本机 Chrome 的绝对路径。未设置 `SAHARA_UI_PYTHON` 时只执行单文件内容、脚本和样式摘要以及内置模板契约核对，浏览器测试会明确跳过。

```powershell
$env:SAHARA_UI_PYTHON = (Get-Command python).Source
go test -p 1 -count=1 -v ./internal/app -run '^TestStatusTemplateEditor'
```

浏览器用例在断网的独立上下文中打开本机文件，检查双语、键盘、桌面与窄屏布局、引用重排、导入失败时的草稿保护和各阶段预览。六份下载文件经私有目录中的 Go 命令入口逐份复核，含 12 组件、8 阶段的完整样例和恰好 8192 字节的输入。该用例不开端口，不验证服务上线或真实移动设备。

### 模板与协议

```powershell
$env:SAHARA_TEST_TELNET_CLIENTS='1'
go test -count=1 -v ./internal/lureproto ./internal/app ./internal/config -run '^Test(Telnet|Status)'
```

客户端用例需要 Python 3.12 的 `telnetlib`、标准 TCP 套接字及支持 Telnet 的 curl。未设置环境变量时跳过该组实客户端用例。测试只使用临时回环端口和合成数据，覆盖 v1/v2 兼容、模板越界和拒绝、不同连接独立浏览、策略暂停、离线与运行中摘要比对、计数、关停和中心事件为空。没有进行公网、跨站点或长期负载验收。
