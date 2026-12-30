# 授权业务组件的离线导入

工具将已获授权、完成去标识的静态 HTML 片段转换成受限的 JSON 组件。也可继续使用已有 JSON 布局树。列表卡片与详情可分别布局，演练按钮打开原业务表单。`--authorized` 代表使用方的授权声明，授权文件应在本地另行留存。只用独立的虚构业务素材，请勿将客户页面、授权文件、凭据或业务原文放入项目或组件包。

## 普通 HTML 的离线校对

已获授权的普通静态业务片段可以直接打开校对工具，无需添加私有标记。[本地样例](examples/ordinary.html) 包含生产批次表、卡片和详情。仅在专用本地目录使用已经去标识的虚构材料。转换命令不连接网站，浏览器只打开工具生成的校对页，不要直接打开原始素材。

```powershell
New-Item -ItemType Directory -Force dist/build-temp/review/views
go run ./cmd/sahara-component map --authorized factory-production-output cmd/sahara-component/examples/ordinary.html dist/build-temp/review/editor.html
```

1. 本地打开 `editor.html`。左侧列出分组及原始位置。候选依据为业务目录标签、注册字段名、常用同义词或结构标识。没有可靠名称时只列位置，必须手工选择或忽略。工具不根据数字大小猜测字段。
2. 在样例中将第 2 组设为“不导入”，避免和表格重复。第 3 组第 4 个定义项手动选“修复 · fields.recovered”。可修改列数、区域和色板。右侧预览会同步变化。
3. 点预览中的业务按钮，或选下方演练动作，检查当前版本的数量、状态和下一步。引擎在生成校对页时使用独立内存工作区计算有限的完整分支。只回放实际成功的操作，未覆盖路径不会冒充已完成。离线示例不会提交到运行中的业务页。
4. 检查导出内容，点击“导出组件 JSON”。将下载的 `factory-production-output.json` 存入 `dist/build-temp/review`，再执行下列命令。浏览器下载权限受限时，可从“检查导出内容”复制标准 JSON。

```powershell
go run ./cmd/sahara-component check dist/build-temp/review/factory-production-output.json
go run ./cmd/sahara-component import dist/build-temp/review/factory-production-output.json dist/build-temp/review/views
$env:SAHARA_COMPONENT_DIR = (Resolve-Path dist/build-temp/review/views).Path
```

若还需重排整页，使用[页面布局工具](../sahara-layout/README.zh-CN.md)处理同一份普通 HTML，将审核后的 `<资源ID>.page.json` 与组件文件放入同一专用目录。只影响本机已授权的对应资源。运行时逐次读取，每个资源仅缓存一份已验证的渲染结果，按文件内容摘要命中，移除或损坏立即回退。

识别使用标准 HTML 结构，支持常见省略结束标签的表格、纵向表头、定义列表、卡片、键值标签和业务按钮。横向表格按列提取单条记录，跨行合并动作位置，重复列表卡片取首项结构。无需导入实际行数据。嵌套分组会简化，复杂跨行跨列、图标语义、依赖脚本生成的内容和外部样式不会还原。请核对每一处建议，尤其是同名动作。

输入仅限 UTF-8，最大 64 KiB、512 个元素、20 层结构。脚本、表单、输入框、含地址的链接、图片、事件属性、登录类提示和不支持的样式会拒绝导入。文本只在本机内存中与词典匹配，校对文件只包含安全布局、位置编号、注册词汇及仿真结果。原始 HTML 不进入运行时。输出仍受下方 JSON 容量、槽位数与节点数限制。

## 已标注 HTML 到本地热载

在项目根目录执行。第一次可用 [逆向物流双区域示例](examples/return-panel.html) 验证新配方。转换输出只保留布局、样式枚举和绑定。预览确认后再导入只存标准化 JSON 的专用目录。

```powershell
New-Item -ItemType Directory -Force dist/build-temp/component-demo/views
go run ./cmd/sahara-component bindings supply-returns
go run ./cmd/sahara-component convert --authorized supply-returns cmd/sahara-component/examples/return-panel.html dist/build-temp/component-demo/returns.json
go run ./cmd/sahara-component check dist/build-temp/component-demo/returns.json
go run ./cmd/sahara-component preview dist/build-temp/component-demo/returns.json dist/build-temp/component-demo/returns.html
go run ./cmd/sahara-component import dist/build-temp/component-demo/returns.json dist/build-temp/component-demo/views
$env:SAHARA_COMPONENT_DIR = (Resolve-Path dist/build-temp/component-demo/views).Path
```

设置环境变量后启动含本功能的隔离演练进程。进程仅在加载已发布业务页时，从该绝对本地目录读取与请求 ID 同名的 `<资源ID>.json`。原始 HTML 永不进入运行时。只允许本机授权维护者写目录，每个需要独立样式的演练环境使用独立目录。不要用软链接、网络挂载或同步目录。不同主机需要各自配置。页面级布局可在同一目录单独放 `<资源ID>.page.json`。

热更新时先在暂存目录转换、预览并审查，确认后用本机原子替换同名 JSON，再刷新业务页。无需重新编译或重启已配置的进程。移走组件、校验失败、资源不匹配均回退至内置视图。更换环境变量需重新启动进程。导入命令只创建新文件，避免意外覆盖。

选择列表卡片上的分拣操作。示例中 3 件全部归库时，详情显示移交归库。实际表单若选择部分隔离，下一步须选择隔离去向。预览只回放固定合成参数，流程中没有生成样例的分支会禁用。也可将上面的 ID 和输入文件换成 `factory-production-output` 和 [生产双区域示例](examples/production-panel.html)，使用新的输出文件名。

### 支持的片段

使用小写、属性加引号且完整闭合的 HTML 子集，包括 `<hr/>`。只提供一个 `data-region="detail"` 和可选的同级 `data-region="card"`。两个根节点均为纵排，每区至少绑定一个字段。转换时丢弃叶节点原文和注释，标题与按钮从业务目录生成。其余未知元素、属性、事件、脚本、表单、图片、外链和未支持的样式会使整个导入失败。

| 可用元素 | 转换结果 |
| --- | --- |
| `section article div aside main ul li table tbody` | 按原顺序保留分组，默认纵排 |
| `header footer tr` | 默认横排 |
| `h2 h3 h4 hr` | 业务对象标题或分隔线 |
| `span b strong em small p data td` | 必须有 `data-field`，可用 `class="value"`、`metric` 或 `badge` |
| `button` | 必须有 `type="button"` 与 `data-action`，只接受当前资源的记录操作 |

容器的 `class` 可选一种布局及一种装饰。`style` 只解析 `gap padding border-radius` 单值整数 0–32px、`align-items` 的 `start center end stretch`、`display` 的 `grid flex block`、`flex-direction` 的 `row column` 和有限的 `grid-template-columns`（2–4 个 `1fr` 或 `2fr 1fr`、`1fr 2fr`）。转换结果只使用固定 CSS 类。详情根可指定 `data-palette` 或 `data-accent="#34622D"` 二选一，后者取 RGB 距离最近的内置色板。`data-density` 与 `data-radius` 调节整体密度和圆角。可在输出 JSON 中修改每组的 `gap padding radius` 整数再重新校验、预览。

## 直接预览原有 JSON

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

## 可选的内置打包

如需重排页面的工具栏、筛选、流程和列表，请使用 [页面布局工具](../sahara-layout/README.zh-CN.md)。以下打包方法仅适用于需要把卡片和详情随程序分发的场景。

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
- `palette` 可选 `teal cobalt ochre slate plum forest brick indigo`，`density` 可选 `compact normal airy`，`radius` 可选 `square soft round`。图标取自内置字符集。运行时禁止 HTML、脚本、模板表达式、外部 CSS、图片和字体。
- `layout`（详情）与可选 `card` 都以 `stack` 为根，合计最多 48 节点、6 层。容器 `stack row grid2 grid3 grid4 split side` 分别纵排、横排、两栏、三栏、四栏、左宽、右宽，按 `children` 顺序组合，`tone` 可省略或为 `tint outline`。窄容器自动折列。`heading divider` 为内置标题和分隔线。
- `value metric badge` 通过 `slot` 选用 `f1` 到 `f32`，`action` 选用 `a1` 到 `a32`。每个绑定槽用一次，至少一个字段。`bindings` 的字段值可为 `id state quantity revision tick`，行业字段使用 `fields.` 前缀，例如 `fields.on_hand`。动作名使用下表内的固定值。
- 资源以 [业务注册表](../../internal/bizsim/common.go) 为准。新资源从 `bizsim.Profile` 读取字段与步骤，使用 `bindings <资源ID>` 查可用名称。原有 27 个资源经 `bizsim.Canonical` 共用下列目录，具体字段与按钮标题见 [catalog.go](../../internal/atomicview/catalog.go)。

| 场景 | 可用行业字段（省略 `fields.`） | 动作 |
| --- | --- | --- |
| 生产 | product line first_pass defects recovered scrap on_hand shipped first_stock repaired_stock ship_qty dispatch_ref | inspect rework reinspect stock ship |
| 运输 | route vehicle capacity loaded signed returned reason | allocate depart handover sign exception resolve |
| 客房 | room_type room previous_room due_tick stay_status capacity available reserved assigned occupied dirty | assign cancel checkin extend checkout clean rework |
| 工单 | priority agent team sla due_tick queue_position free_agents，民生工单另含 previous_agent | assign escalate resolve followup reopen，民生工单另含 handover，酒店客服另含 depart |

本工具复用明确授权且能由上述节点表达的局部业务结构。没有网站抓取、整站复制、登录、支付或个人资料收集能力。未提供客户源组件时只能对照内置虚构样例，无法验证客户页面的像素一致性。
