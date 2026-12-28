# 为监控和 SIEM 分配独立的服务账号

在本机控制中心上用操作系统服务账号管理集成。监控与 SIEM 的 API 身份独立于[人员角色与审批](operator-access.zh-CN.md)、[组织身份登录](operator-sso.zh-CN.md)及节点注册。导出密钥须保存在站点和状态目录之外，指定新目录时会自动创建私有目录。

| 角色 | 允许的请求 |
|---|---|
| `monitor` | `GET /metrics`、`GET /api/v1/health` |
| `siem` | `GET /api/v1/events/siem`，含原有分页和游标 |

两者都不能通过这些身份管理节点、读取原始证据、更改策略、审批或提交内部事件。现有管理员仍可访问这三个接口。接口的授权范围按请求检查，设计参考 [OWASP 授权指南](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)。

## 签发和更新

以下命令在已创建的本地站点上操作。选择私有工作目录，并使用尚不存在的输出文件。常规部署可将 `--site sahara-local` 换为 `--state-dir DIR` 并提供原控制中心配置。账号绑定原审计密钥，签发前确认配置属于目标站点。

```text
sahara service-account issue --site sahara-local --id metrics-01 --role monitor --ttl 720h --output metrics-01.token
sahara service-account issue --site sahara-local --id export-01 --role siem --ttl 168h --output export-01.token
sahara service-account list --site sahara-local
sahara service-account revoke --site sahara-local --id metrics-01
```

- ID 长 1 至 32 字符，以小写字母开头，其余可含小写字母、数字和连字符。有效期从 1 分钟到 365 天，默认 30 天。过期会停止接受新请求。
- 令牌只写入新建文件，标准输出仅含账号信息。集成客户端从受控文件读取并去掉行尾换行后，用作 HTTP Bearer 令牌。不要把令牌放入 URL、命令行、日志或工单。远端集成使用经验证的 TLS。
- 轮换时先签发新 ID，切换客户端并确认采集，再撤销旧 ID。撤销可重复执行。新请求即时重查身份和撤销状态，已经开始的请求仍可能完成。原 ID 不能复用。撤销不会清除客户端保存的文件。
- 服务端在中心目录的 `service-accounts/` 保存令牌摘要、认证信息和撤销标记。仅私有目录和私有记录可用。此目录独立于数据库，不能靠回滚 `control.db` 取消撤销。不要将旧账号目录复制到恢复站点，以免恢复已撤销权限。重新签发并保留原审批记录。
- 获准请求在运行日志留下账号 ID、角色和路由。包含事件或留存缺口的 SIEM 导出还将 `service_account` 写入既有 `siem_events_exported` 审计记录。监控采样不向中心写审计事务，副本故障时仍能诊断。签发、撤销由本地文件权限控制，需另行保存命令返回的管理记录。
