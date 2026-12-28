# 源码、兼容基线与发布范围

当前运行入口是 Go `cmd/sahara`，Docker 构建上下文采用允许列表，仅包含 Go 构建所需文件。Python 1.2 的 `src/sahara`、`tests`、`pyproject.toml`、`uv.lock` 和 `requirements.lock` 保留为数据、协议与回滚兼容基线：CI 使用锁定环境运行它们，`tests/test_go_migration.py` 会实际启动 Python 中心，验证旧数据库、凭据、证据、审计链和节点补传。不能因为这些文件不进入当前镜像就删除。

`cowrie-requirements.lock` 是原 1.1 依赖解析记录，生成源 `upstream/cowrie` 已不由仓库跟踪，当前构建、CI 与运行代码没有引用它。保留它供历史制品核查，不用于安装当前版本依赖。被 Git 忽略的本地研究副本、缓存和 `.local/` 运维材料不属于发布源码，也不是可据此删除的仓库代码。

## Go 部署源码包

在 Git 工作副本中运行：

```sh
python scripts/package-source.py --output /restricted/releases/sahara-source.tar.gz
```

打包使用 Git 跟踪清单和明确目录范围，读取这些文件当前工作副本的内容。新源码须先纳入 Git 跟踪，否则不会进入发布包。未跟踪配置和其他本地文件不会因为放在 `deploy/`、`scripts/` 等目录而进入归档；常见密钥、环境文件、数据库和缓存路径即使误入跟踪清单也会被拒绝。仍需审查拟提交文件的内容，文件名检查不等于秘密扫描。

该包包含 Go 源码、第三方许可、部署与运维脚本、操作手册及公开合成样例，还包括明确允许的离线验收工具。`docs/evidence`、Python 兼容基线及其测试依赖在包外。部署人员可用它构建 Go 镜像，完整开发与 CI 仍需 Git 仓库。

新增数据、截图、验收工具或离线页面前，先核对 `scripts/package-source.py` 中的 `GO_TEST_FIXTURES`、`ACCEPTANCE_FILES`、`PUBLIC_EXAMPLES`、`REVIEWED_MEDIA` 和 `WEB_PAGES`。只列出已审核的相对文件名，避免整批加入实验目录。更新手册与配套的合成回归时同步检查 `REQUIRED_RELEASE_FILES`。额外的运行报告、现场导出、未审核样例或受限材料应保存在仓库外。允许清单只能限制路径，请另行审核文件内容。

归档拒绝符号链接、Windows 重解析点、硬链接、缺失跟踪文件和未解决的 Git 合并条目。上述单独打包命令输出归档及旁边的 `.json` 清单，两者都必须是新文件。清单的 SHA-256 对应实际写入归档的内容。Git 的可执行位会保留到归档，Windows 打包不会使启动脚本丢失可执行位。

[正式发布流程](production-acceptance.md)会从干净检出目录调用 `package-source.py --release`，强制核对安装与恢复手册、公开样例、控制台及向导页面直接引用的脚本和样式。离线场景编辑器和状态模板编辑器必须自带脚本和样式。逐文件摘要以 `SOURCE-SHA256SUMS` 存在源码包根目录，构建前先在新解压目录核验。这个模式不额外生成外置清单，也不签名或发布。

## 静态检查范围

CI 对 Go 运行 `go vet` 和固定版本的 Staticcheck，对 Python 兼容基线执行完整 Ruff 规则及 mypy。运维脚本的附加 Ruff `F` 检查覆盖 `scripts`、`deploy` 和 `.github/scripts`，用于发现无效引用、未使用导入等问题；该检查不是所有 Ruff 风格及安全规则均已通过的声明。

源码打包回归、备份与场景校验器单测在临时本地目录运行，不接触生产。管理台敏感详情的独立回归由 `node --test scripts/test-aidecoy-ui.cjs` 执行；它使用 Node 内置模块，不需要 npm 依赖。部署检查自测、语法检查和这些离线回归均不能代替目标机器的部署验收。
