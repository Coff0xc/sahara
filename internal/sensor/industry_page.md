# 行业看板的上游与适配

采用 [Tabler v1.0.0-beta20](https://github.com/tabler/tabler/commit/93d9718c33cb7f9b1fed8f28760446bf9a6c12e6) 的 Tasks 页面。固定版本的 [MIT 许可](https://github.com/tabler/tabler/blob/93d9718c33cb7f9b1fed8f28760446bf9a6c12e6/LICENSE) 和发布文件中的版权署名随 industry_page.LICENSE 分发，由 Go 嵌入每个 HTML 响应的注释中。

| 上游文件 | 本地对应部分 | 修改 |
| --- | --- | --- |
| [任务页](https://github.com/tabler/tabler/blob/93d9718c33cb7f9b1fed8f28760446bf9a6c12e6/src/pages/tasks.html) | industry_page.html 的 nav-bordered、nav-item、nav-link | 按全部、可办理和本页关注筛选，使用键盘可操作的按钮 |
| [任务列与卡片](https://github.com/tabler/tabler/blob/93d9718c33cb7f9b1fed8f28760446bf9a6c12e6/src/pages/_includes/parts/tasks.html) | industry_page.html 的 column 与 task 模板，industry_page.js 的 render 和 card | 将 Liquid 双层循环改为浏览器克隆模板。保留标题、分栏、小卡、状态色条、辅助信息行、关注切换和子任务区，去掉图片、头像、点赞数和社交入口。子任务区根据服务端允许动作打开操作表单 |
| [发布样例](https://github.com/tabler/tabler/blob/93d9718c33cb7f9b1fed8f28760446bf9a6c12e6/demo/tasks.html) | page-wrapper、page-header、page-body 和新建入口 | 按主资源切换工作流，按当前发布地址读写，操作详情接入可选的离线组件 |
| [发布样式](https://github.com/tabler/tabler/blob/93d9718c33cb7f9b1fed8f28760446bf9a6c12e6/dist/css/tabler.css) | industry_page_tabler.css | 直接摘取卡片、状态条、任务行、导航及 switch-icon-scale 相关规则，保留原文件头。行业配色、布局和窄屏适配单独放在 industry_page.css |

运行时无需下载上游依赖。上游只提供页面和交互结构。筛选、状态分组、动作、回执、续办与业务限制均由本项目接入。关注标记只保留在当前页面内存中，工作区切换后清除。
