# 通知与 SIEM 回环联调记录

本次在 Windows amd64、Go 1.27.5 开发工作树中启动临时控制中心与回环接收器。所有身份、业务事件、证书和回执均来自测试夹具。没有向外部租户投递，也未核验厂商搜索结果、真实邮件送达或人员处置。

## 真实控制中心到临时 TLS 接收器

`TestSIEMDeliveryThroughControl` 以注册节点写入两个正常 HTTP 事件，使用专用 SIEM 服务账号拉取，并分别通过 CLI 写入独立台账。接收器检查身份、事件 ID 和脱敏内容，重开台账后核对确认结果。

| 目标 | 确认结果 | 再次拉取并执行交付 |
| --- | --- | --- |
| Elastic Bulk 契约 | 两条记录的索引与文档 ID 匹配，逐项确认 2 条 | 0 次投递请求 |
| Splunk HEC 契约 | 接收 2 条，按原通道轮询 2 次并确认 2 条 | 0 次投递请求 |
| Wazuh 本地文件 | 两条记录生成一个文件，检查去标识及重复执行 | 仅确认本机发布，接收端采集未知 |

同一 HEC 通道重复返回已用编号时，系统将后一个事件标为 `ack_reused`，保留事件位置与人工复核编号，不会复用先前的肯定回执。测试中两次写入共轮询一次，第一条确认、第二条待核，重启后没有继续发送。旧版历史不含通道标识，升级时保守保留旧编号，待身份轮换并通过未决检查后再使用新编号空间。详见[SIEM 交付复核](siem-receivers.zh-CN.md)。

## 通知与失败验证

| 回环路径 | 通过的检查 |
| --- | --- |
| Webhook | 请求签名、同一事件去重、503 退避和重启续投、聚合冻结、原编号撤回。接收器按幂等键只提交一次 |
| Slack 文本 | 核对 HTTP 200 与 `ok`，异常正文、截断响应、发送中进程退出均转入死信，人工批准后才允许重放 |
| 企业微信 | 业务错误码、限频、重启保留冷却、回执未知和更正 |
| SMTP | 临时和永久错误、最终回执、重启、重试上限和更正 |
| 工单与 SOAR | 使用独立签名回执。暂时拒绝、签名重试和丢失回执后以相同交接键恢复，最终四次尝试只登记一次原交接，另一次更正保留原事件引用 |
| Elastic 与 Splunk | 逐项成功、忙碌和拒绝混合返回，核对永久失败、凭据绑定、传输中断、回执缺项、过期、丢失和重复编号 |

管理台的通知审批与运营报告浏览器用例在整合期间首次遇到窄屏溢出，当前工作树中已复测通过。更多操作见[通知策略](notification-policy.zh-CN.md)、[工单交接](notification-handoff.zh-CN.md)与[脱敏外部观察](swarm-business.zh-CN.md)。

## 复跑

在私有临时目录下运行，浏览器用例需按项目说明配置 `SAHARA_UI_PYTHON` 和 `SAHARA_UI_CHROMIUM`。

```text
go test ./internal/app -run '^TestSIEMDeliveryThroughControl$' -count=1 -v
go test ./internal/siemexport -run 'TestElastic|TestSplunk|TestUncertainReceipt|TestStaleHEC|TestInterruptedDelivery|TestWazuh' -count=1 -v
go test ./internal/notify -run 'TestNotification|TestWeCom|TestRateLimitedReceiver|TestSignedPersistent' -count=1 -v
go test ./internal/control -run 'TestOpsReportConsole|TestNotificationPolicyBrowser|TestProjectedObservationReferences' -count=1 -v
```
