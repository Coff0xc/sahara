# 授权业务组件的离线导入

工具接受已获授权的独立 JSON 布局树。使用方将允许复用的局部结构、分组顺序和样式选项记录在 `layout` 中，用 `bindings` 对应模拟业务字段和动作。组件不能指定真实文案、商标、图片地址、代码、网络请求或输入控件。`authorized` 是使用方的声明，授权文件应在本地另行留存。请勿将客户页面、授权材料、凭据或原始业务数据写入项目或组件包。

## 本地预览

从项目根目录运行。示例使用仓库内的虚构数据，预览文件必须为新文件。输入输出都在当前工作目录下，路径使用普通相对路径，拒绝 URL、盘符、上级路径和符号链接。只在可信的本地目录使用，不使用网络挂载或同步目录。

```powershell
New-Item -ItemType Directory -Force dist/build-temp/component-demo
go run ./cmd/sahara-component check internal/atomicview/components/factory-production-output.json
go run ./cmd/sahara-component import internal/atomicview/components/factory-production-output.json dist/build-temp/component-demo
go run ./cmd/sahara-component preview dist/build-temp/component-demo/factory-production-output.json dist/build-temp/component-demo/factory.html
go run ./cmd/sahara-component preview cmd/sahara-component/examples/room-card.json dist/build-temp/component-demo/rooms.html
```

在浏览器本地打开生成的 HTML。展开底部的布局与映射，核对节点顺序、分栏和数据槽。左侧保留上一步，右侧可操作，演练动作显示预置参数。生产示例按质检、返工、复检、入库、发货、发货走完。12 件中有 2 件不合格，修复 1 件、报废 1 件，11 件入库后分 5 件、6 件发完。客房示例可比较取消预订和分房入住两条分支。

预览在生成文件时用独立的 `bizsim.Workspace` 执行内置合成命令，页面只回放这些结果。异常、续住等循环受到限制。浏览器禁止网络连接，使用带内容哈希的内置脚本和样式。预览不接入真实模型、工作区或账本。

## 接入业务页

下列命令将独立客房示例加入本地构建。导入只会在指定的已有目录新建 `<资源ID>.json`，不会覆盖已有文件。切换既有组件时先导入独立目录，审查对比后在自己的授权构建副本中替换对应文件。仅将审核后的标准化输出放进 `internal/atomicview/components`，此目录的 JSON 会编入程序。保留至少一个组件。不要把私有定制包提交到公共仓库。

```powershell
go run ./cmd/sahara-component import cmd/sahara-component/examples/room-card.json internal/atomicview/components
go test -p 1 ./internal/atomicview ./cmd/sahara-component
go build -p 1 -o dist/build-temp/component-demo/sahara.exe ./cmd/sahara
```

按既有隔离演练流程使用重建后的探针。已发布的 `/factory/v1/production-output` 自带生产样例，`/hospitality/v1/room-inventory` 在导入上述示例后显示客房组件。进入 HTML 业务页，选择已有或新建的演练记录查看详情。组件按请求资源 ID 精确匹配，别名共享业务规则，单独决定使用哪个组件。未配置、无效或文件名不匹配时保留原页面。

字段由当前记录通过 `textContent` 填充，缺值显示“—”。只显示 `next_actions` 中允许的按钮，点击后打开既有受控表单，确认后由原业务接口校验版本、工作区和操作。组件无法自行发出命令。已有详情与操作保留。页面请求只走原行业接口。

## 结构与边界

- 严格 UTF-8 JSON，输入和标准化输出均不超过 16 KiB。拒绝重复键、未知属性、大小写变体及空值。`version` 为 1，`authorized` 和 `synthetic` 均为 `true`。模拟标记始终显示。
- `palette` 可选 `teal cobalt ochre slate`，`density` 可选 `compact normal airy`，`radius` 可选 `square soft round`。图标取自内置字符集。禁止上传 CSS、脚本、HTML、模板表达式、图片和字体。
- `layout` 以 `stack` 为根，最多 48 节点、6 层。容器 `stack row grid2 grid3` 分别纵排、横排、两栏、三栏，按 `children` 顺序组合，`tone` 可省略或为 `tint outline`。窄容器自动折列。`heading divider` 为内置标题和分隔线。
- `value metric badge` 通过 `slot` 选用 `f1` 到 `f32`，`action` 选用 `a1` 到 `a32`。每个绑定槽用一次，至少一个字段。`bindings` 的字段值可为 `id state quantity revision tick`，行业字段使用 `fields.` 前缀，例如 `fields.on_hand`。动作名使用下表内的固定值。
- 资源以 [业务注册表](../../internal/bizsim/common.go) 为准。当前 27 个资源经 `bizsim.Canonical` 共用下列目录，具体字段与按钮标题见 [catalog.go](../../internal/atomicview/catalog.go)。

| 场景 | 可用行业字段（省略 `fields.`） | 动作 |
| --- | --- | --- |
| 生产 | product line first_pass defects recovered scrap on_hand shipped | inspect rework reinspect stock ship |
| 运输 | route vehicle capacity loaded signed returned reason | allocate depart handover sign exception resolve |
| 客房 | room_type room due_tick stay_status capacity available reserved assigned occupied dirty | assign cancel checkin extend checkout clean |
| 工单 | priority agent team sla due_tick queue_position free_agents | assign escalate resolve followup reopen |

本工具复用明确授权且能由上述节点表达的局部业务结构。没有网站抓取、整站复制、登录、支付或个人资料收集能力。未提供客户源组件时只能对照内置虚构样例，无法验证客户页面的像素一致性。
