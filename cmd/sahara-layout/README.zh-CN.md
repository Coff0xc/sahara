# 在本机重排模拟业务页

`sahara-layout` 从已获授权的静态业务 HTML 识别嵌套分区、导航、摘要、侧栏、列表和表格，生成可离线打开的编辑器。页面标识、业务数据、操作、权限、重试和自愿检查仍由内置模拟应用提供。编辑器只用固定的虚构批次演示排版。它不启动服务，也不会访问业务接口。

## 从样例开始

在仓库根目录构建 `go build -o sahara-layout.exe ./cmd/sahara-layout`。将工具和 [workbench.html](examples/workbench.html) 放到独立的本机私有工作目录，在该目录用 PowerShell 执行以下命令。工具只接受当前目录下的相对路径，拒绝路径跳转、链接和覆盖已有文件。

```powershell
./sahara-layout.exe edit --authorized factory-production-output workbench.html editor.html
```

打开 `editor.html`。示例没有专用标注。对照图应显示标题与工具条占 8 和 4 列，侧栏与主区占 3 和 9 列，表格三列占 6、3、3。浅橙色表示为保留业务操作而补齐的区块。对照图只保留识别结果，不保存原网页与源文本。

在左侧选择另一种区块用途即可交换两者，箭头调整同组顺序。修改配色、间距、表格比例后，用「窄屏预览」检查换行。点「导出布局文件」并保存到工作目录。还可以使用原版 [dispatch.html](examples/dispatch.html) 和对应的[标准文件](examples/factory-production-output.page.json)。重新微调已导出的文件可使用 `./sahara-layout.exe edit factory-production-output.page.json next.html`。

```powershell
./sahara-layout.exe check factory-production-output.page.json
New-Item -ItemType Directory -Path private-views
./sahara-layout.exe install factory-production-output.page.json private-views
```

为隔离模拟进程配置 `SAHARA_COMPONENT_DIR`，值为 `private-views` 的本机绝对路径。使用专用、非同步、无链接目录，仅授权维护者可写。首次设置进程环境需要由管理方在启动时传入。已配置的进程每次重新加载业务页都重新校验文件，无需重新构建。`install` 只新建 `<资源名>.page.json`，更新时请先在单独目录校验新文件，再由维护者替换对应文件。移出该文件即可恢复默认排版。别名需要自己的文件，配置不跨资源共享。

同目录中的 `<资源名>.json` 仍由 [sahara-component](../sahara-component/README.zh-CN.md) 提供卡片与详情。页面布局和组件互相独立。缺失、格式错误、超过 16 KiB 或资源不匹配的页面文件均回退默认布局，脚本和样式的 CSP 哈希保持不变。

## 可导入的布局

使用自己有权处理的合成静态页面或片段。不要提供生产原文、凭据、登录表单或真实用户数据。`--authorized` 表示操作者已确认授权。页面和组件共用受限 HTML 解析器，输入上限 64 KiB、512 个元素和 20 层。脚本、样式表、外链、事件属性、表单、图片等不受支持。仅提取结构和固定外观选项，丢弃原始文本、注释、样式和标识名。

| 区域 | 对应内置内容 | 最小列宽 |
| --- | --- | --- |
| title | 应用标题 | 3 |
| toolbar | 新建与刷新 | 3 |
| navigation | 单独的筛选导航，可选 | 3 |
| filters | 状态筛选与搜索 | 4 |
| summary | 统计、阶段和已发布关联 | 3 |
| history | 操作记录与变更 | 3 |
| board | 业务看板或分组列表 | 6 |

- 至少需要能识别的业务记录区，如 `table`、记录列表或一组 `article`。识别时优先使用明确的 `data-area` 标注，再综合标题、导航、侧栏、指标、列表与常见类名。多个候选区只选一个，缺失的内置操作自动补齐。最多保留三层分组，更深层的结构合并。请核对并修正识别结果。
- 使用 `data-span="8"`、`class="col-8"`、`style="grid-column:span 8"` 或整数百分比 `style="width:75%"`。未指定时占 12 列。窄屏按导入顺序纵排。
- `grid-template-columns` 支持 2 至 4 列的正整数 fr 或百分比；横向 flex 默认均分。表格映射为「业务记录、状态与数量、办理」三组，三列宽度可从表头或列定义的百分比识别。其他列数使用内置比例，窄屏自动纵排。
- `main` 可用 `data-view` 指定 board、list、table，`data-gap` 可选 8、16、24，`data-palette` 可选 teal、cobalt、forest、ochre、plum。根元素的 4 至 32 像素整数 `gap`、六位十六进制 `color` 或 `--accent` 会归入相近的预设档位。
- 标准 JSON 保留版本 1。版本 2 支持分组、侧栏、独立导航和表格。每个必需业务区块恰好一次，不允许原始 HTML、外部依赖、自定义文本或脚本。
