# 冻结副本的区域联测与离线复核

## 第五次冻结的七组结果

源清单为 `bb348483b9151e517098f3765102023b0d752821f8a68b7c29c6bff8a9ab8d42`。在 Windows amd64 临时环境验证 SQLite 与 PostgreSQL 16.2 的六组独立双后端演练，再做单站物理主备。每组使用独立新库，不能将六站逻辑分区的结果解释成六站同时物理切换。检查点、回执、退出状态和清理记录均保留。启动器和 Go 用例来自固定副本，调用入口和复核模块使用执行目录下的配套版本，需另存其摘要。

```powershell
python -B -X utf8 scripts/enterprise_regional_check.py verify dist/_enterprise-lab-02/regional-chain-05 --sha256 33e79f53e23231b8a167cb623a317524a0acbdd8c3a5605a66fe4ee9fbfeaeda
python -B scripts/verify_regional_receipts.py dist/_enterprise-lab-02/regional-chain-05/ha.log --sha256 eb97c392ec8a9b6020ce6951276c15b92bd5ae5790ded9129532c1bfee91710e
```

三次接管 1516、2000、1922 毫秒，回迁 1407、1781、2735 毫秒。三轮核对 15 条回执、18 个切点。120 秒仅判定接管时间。旧主停写前已核对 WAL 追平，计时不包含初次追平和重建。回迁在新目录完成。未在独立故障域验证仲裁、广域断联、未追平时的丢失上限或真正外送。重做时将下文示例的源摘要替换为目标包的独立摘要，使用新目录。

## 第四次冻结的六组历史结果

在已核准的本机隔离实验环境使用。没有任何远端连接串参数，也不操作正在使用的客户数据库。工具按同一份源清单顺序启动六组独立演练，分别使用新建的临时 PostgreSQL 实例。报告中的六组演练各自有数据库。主备故障、接管后的新增业务和回迁则在每轮同一条历史上执行。

## 复算本次证据

在工作树根目录执行以下命令。原始六份日志和报告放在同一目录，复算不启动数据库。独立摘要包含原始字节的行尾信息。目录改变、多出日志、缺少后端或清理记录、出现跳过、任一指标或校验码不符均阻断。

```powershell
python -B -X utf8 scripts/enterprise_regional_check.py verify dist/_enterprise-lab-02/regional-chain-01 --sha256 dff33e1c3170c52a1b3ab4f318135b0e0ab0de7bff3a463f8d43d65bc45ccc5f
python -B scripts/verify_regional_receipts.py dist/_enterprise-lab-02/regional-chain-01/ha.log --sha256 2699d88fc631975fe4d91eab64468326a002acac9125e4d4c002269e7e2d503c
python -B -X utf8 -m unittest -v scripts.test_enterprise_regional_check scripts.test_verify_regional_receipts scripts.test_regional_ha_test
```

## 从源码重做

使用最新的配套 Python 工具。先验证 [开发构建清单](wave4-comparison.json) 及源包摘要。把 `source.zip` 解到新的私有目录 `$stage`，其中要有 `source`、`capture.json` 和 `SOURCE-SHA256SUMS`。按[区域库手册](regional-integration.zh-CN.md)准备受信的本地 PostgreSQL 16 工具目录 `$pgBin`、Go 工具链和锁定依赖的本机缓存。将 `$fresh` 设为冻结目录外的新证据目录。

```powershell
python -B scripts/enterprise_regional_check.py run --stage $stage --source-sha256 2ec38a02ed213736a01d830d5dd28d50678fb6d6896ff2f3e4672ebd13e7b9d5 --bin $pgBin --out $fresh
```

任一步退出非零即停止。成功时输出本次 `summary_sha256`，应另行保存。再以该摘要调用 `verify`。每次租约、耗时及 WAL 位置均可能不同，禁止复用旧摘要。切勿把公开摘要或程序自身生成的校验值当作客户签字。

| 检查项 | 冻结版实测 |
|---|---|
| 空库与提交 | 两后端各 24 路重复请求只生效一次，事件链头一致 |
| v23 历史 | 两后端各复核 60 表 54 行及 86 表 87 行，后者含两条审计和两条回复 |
| 工作进程 | 两处退出分别为 41、42，恢复从位置 2 继续，旧工作进程新增写入为 0 |
| 两个 TLS API 进程 | 48 次提交中 2 次生效、46 次重放。丢回复进程退出 44，旧代次返回 409 |
| 两个 API 加两个工作进程 | 回执代次 3、4、7、7。最终 4 个事件、1 个案件、位置 4、0 积压 |
| 主备与回迁 | 三次接管 1234、1218、1360 毫秒，回迁 1141、1172、1110 毫秒，15 条回执与 18 个切点全部吻合 |

独立复算固定了演练站点、事件号、事件审计摘要以及回执代次 2、5、5、5、8。从摘要不能恢复事件正文。上述接管仅覆盖 WAL 已追平后停止旧主的范围，计时不含初次追平和物理重建。同机进程不能验证独立故障域、外部仲裁、区域断网时延和实际接收端效果。

复核工具只读，回退可停用工具并保留带摘要原记录。演练失败时保存诊断，按临时实例自己的进程与目录身份核对停机。对实际迁移仍须按[停止与回退手册](regional-integration.zh-CN.md)处理新增数据和唯一写权。

## 新版本的第七组演练

包含 `internal/regional/partitions_test.go` 的固定源码在物理主备之前自动增加[三区六站分区演练](regional-partitions.zh-CN.md)，生成 v2 报告。不能从命令行关闭这一步。旧版六步报告仍可按原始独立摘要复核。固定源清单约束启动器和被测程序。调用目录的复核代码须单独核对。复验要求各自原始日志、独立提供的摘要和对应版本，不能混合。
