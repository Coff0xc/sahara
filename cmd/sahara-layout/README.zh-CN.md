# 在本机重排模拟业务页

`sahara-layout` 从已获授权的静态布局提取六个区域的顺序和宽度，并生成可离线打开的编辑器。页面标识、业务数据、操作、权限、重试和自愿检查仍由内置模拟应用提供。编辑器只用固定的虚构批次演示排版。它不启动服务，也不会访问业务接口。

## 从样例开始

在仓库根目录构建 `go build -o sahara-layout.exe ./cmd/sahara-layout`。将工具和 [dispatch.html](examples/dispatch.html) 放到独立的本机私有工作目录，在该目录用 PowerShell 执行以下命令。工具只接受当前目录下的相对路径，拒绝路径跳转、链接和覆盖已有文件。

```powershell
./sahara-layout.exe edit --authorized factory-production-output dispatch.html editor.html
```

打开 `editor.html`，用上下箭头重排区块，选择列宽、配色、间距和看板或列表。点「导出布局文件」，保存到上述工作目录。也可以直接使用[样例标准文件](examples/factory-production-output.page.json)。对已导出的文件重新微调可使用 `./sahara-layout.exe edit factory-production-output.page.json next.html`。

```powershell
./sahara-layout.exe check factory-production-output.page.json
New-Item -ItemType Directory -Path private-views
./sahara-layout.exe install factory-production-output.page.json private-views
```

为隔离模拟进程配置 `SAHARA_COMPONENT_DIR`，值为 `private-views` 的本机绝对路径。使用专用、非同步、无链接目录，仅授权维护者可写。首次设置进程环境需要由管理方在启动时传入。已配置的进程每次重新加载业务页都重新校验文件，无需重新构建。`install` 只新建 `<资源名>.page.json`，更新时请先在单独目录校验新文件，再由维护者替换对应文件。移出该文件即可恢复默认排版。别名需要自己的文件，配置不跨资源共享。

同目录中的 `<资源名>.json` 仍由 [sahara-component](../sahara-component/README.zh-CN.md) 提供卡片与详情。页面布局和组件互相独立。缺失、格式错误、超过 16 KiB 或资源不匹配的页面文件均回退默认布局，脚本和样式的 CSP 哈希保持不变。

## 可导入的布局

使用自己有权处理的合成结构片段。不要提供生产原文、凭据、登录表单或真实用户数据。`--authorized` 表示操作者已确认授权。工具只解析单个 `main` 根的 UTF-8 片段，最大 64 KiB、256 个元素、12 层，使用小写标签、引号属性和配对闭合标签。可以手动从静态页面保留所需的结构，省略文档头、样式表、脚本、图片和链接。工具不执行源代码，丢弃源文本、注释和任意标识名。

| 区域 | 对应内置内容 | 最小列宽 |
| --- | --- | --- |
| title | 应用标题 | 3 |
| toolbar | 新建与刷新 | 3 |
| filters | 状态筛选与搜索 | 4 |
| summary | 统计、阶段和已发布关联 | 3 |
| history | 操作记录与变更 | 3 |
| board | 业务看板或分组列表 | 6 |

- 六个区域必须各出现一次，按文档顺序排列。使用 `data-area` 指定区域，或使用同名 `id`、`class`。`h1`、`nav`、`aside`、`table` 也可分别映射到标题、筛选、历史和列表。区域中的静态内容不会迁移到业务页。
- 使用 `data-span="8"`、`class="col-8"`、`style="grid-column:span 8"` 或整数百分比 `style="width:75%"`。未指定时占 12 列。窄屏按导入顺序纵排。
- `main` 可用 `data-view="board"` 或 `list`，`data-gap` 可选 8、16、24，`data-palette` 可选 teal、cobalt、forest、ochre、plum。内联声明仅支持根元素的 `display:grid`、4 至 32 像素整数 `gap`、六位十六进制 `color` 或 `--accent`，以及上述区域宽度。源色与间距会归入最接近的预设档位。
- 标准 JSON 仅接受版本 1、授权与合成标识、已注册资源、固定外观选项和六个区块。文件不能插入原始 HTML、外部依赖、自定义文本或脚本。
