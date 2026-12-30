# 离线核对来源归属和 IP 情报

适用范围是独立部署的控制中心。默认关闭。管理人员须从有权使用的数据源自行取得本机 MMDB 文件或经审核的 IP 情报名单并核实来源、许可、更新日期和完整性。Sahara 不提供数据库、不自动下载更新，也不会向数据库供应方发送站点地址或证据。受管回环站点、节点和整站快照不接受这些配置。

## 配置

将数据文件放在运行目录及受管站点之外的私有本地目录，使用独立控制中心的进程环境或私有 `.env` 设置。两个变量可单独使用。下例是 Linux 的路径示例。

```ini
TRAP_GEOIP_COUNTRY_DB=/srv/sahara-reference/GeoLite2-Country.mmdb
TRAP_GEOIP_ASN_DB=/srv/sahara-reference/GeoLite2-ASN.mmdb
```

- 仅允许绝对本机路径，两个文件必须分开。Linux 和 macOS 目录使用 0700，文件使用 0600。Windows 仅允许 Sahara 认可的私有 ACL。不要使用符号链接、重解析点、硬链接、网络共享路径或运行数据库目录。
- 国家库只接收类型为 `GeoLite2-Country` 或 `GeoIP2-Country` 的文件。ASN 库接收 `GeoLite2-ASN` 或 `GeoIP2-ASN`。每库上限 64 MiB。启动时读取到内存并校验结构，保留经校验的只读版本。更新后重启控制中心加载新库。两个库同时启用时，须为文件内容和启动校验开销预留额外内存。
- 驱动使用 [MaxMind DB Go 读取库](https://pkg.go.dev/github.com/oschwald/maxminddb-golang/v2@v2.10.1)。结构校验不能替代发行来源认证。不能读取、结构无效、类型不符或构建时间异常时，相应字段显示不可用。构建时间超过 90 天时停止展示该库的结果，另一份有效数据库仍可独立使用。
- 配置格式错误会阻止启动。已配置的文件读取失败不会阻断原有采集。检查私有权限、文件类型、文件大小、系统时钟和数据更新状态后重启复核。

## 查询与权限

在会话详情中读取来源，只有启用离线库且当前留存证据恰有一个可核验来源时才显示“查询离线网络归属”。配置 IP 情报后按钮改为“查询离线来源情报”，可同时核对所有已配置的库。必须显式点击查询。结果随证据隐藏、切换会话、退出或页面进入后台清除。

- 默认管理员按原有条件读取。启用 `TRAP_REQUIRE_EVIDENCE_APPROVAL=true` 后，管理员令牌不能直接读取来源。具名证据员必须通过原有[逐会话双人审批](operator-access.zh-CN.md)，再次查询仍检查当前登录、对象授权、期限及撤销状态。
- 调用既有 `POST /api/v1/sessions/{session_id}/source-identity` 获得授权的来源及代表事件。启用时响应附加 `offline_context_enabled`。配置 IP 名单时另有 `offline_indicators_enabled`。单次手动查询沿用同一路由，加 `?context=offline` 及 JSON 请求体 `{"event_id":"已读取来源的代表事件 UUID"}`。不接受 IP 地址、网段、批量事件或其他查询参数。未配置时不进行查库。
- 读取前再次检查代表事件仍属于该会话且是当前唯一来源，先写入 `source_identity_accessed` 审计，再解开所需证据，核对事件、节点、传感器、协议和来源摘要。审计只增加 `offline_context` 标记，保留原有操作者及审批关联，查询结果和对端地址不会写入这条审计。
- 网络归属字段只包括状态、可用的国家或地区两位代码、ASN、组织及库构建时间。`indicator` 另有下文所列的有限字段。不会返回城市、坐标、原始数据库记录或再次返回来源 IP。不会写入事件、案件、导出、外发通知或结果缓存。

## 结果边界

`checked` 表示已检查，需分别查看 `country` 和 `asn` 的状态。未配置的字段不出现。`available` 表示取到了投影值，`not_found` 表示没有匹配记录，`stale` 表示数据过期，`unavailable` 表示当前不可用。地址属于私有、回环或所排除的特殊用途网络时返回 `non_public`。多个来源、来源已变化、无可用来源分别返回 `multiple_sources`、`source_changed`、`unavailable`，均不查库。

该信息描述数据库版本对连接出口地址的归属判断。网络代理、运营商地址转换、云服务及共享出口都会影响结果。ASN 组织是网络登记相关信息，不能据此推断行为主体、所在地或真实身份。查询使用当前装载的数据，历史事件的网络归属可能已经变化，不能将其视作事件发生时的确定事实。

## 配置离线 IP 情报

适用于希望在授权调查中比对本地名单的独立控制中心。只支持逐个地址精确比对，不向外部发起查询、不更新站点风险分数和封禁规则。它不处理请求正文提取的字符串、域名、网址或文件散列。列表可以独立于两个 MMDB 启用。

### 交付与预检

1. 在站点外核对资料来源、用途、更新周期、撤回和保存要求。每份名单是完整快照。分发方另行提供受信的整文件 SHA-256。仅在本地计算一个摘要不能核实提供者。
2. 用独立私有目录存放新的 `*.indicators.json` 文件。`DIR` 指已有的独立控制数据目录。`FILE` 是名单的本机绝对路径，目录和文件权限要求与前述 MMDB 相同。`DIGEST` 为 64 位小写十六进制数。使用与控制进程相同的系统账号执行预检。

```text
sahara source-indicators --state-dir DIR --file FILE --sha256 DIGEST
```

命令先检查摘要格式，再检查名单、文件权限及目录关系，不启动控制服务或读取事件。成功返回发布、到期、核验时间（Unix 秒）、摘要与总量、有效、过期、撤回数量。撤回优先计数，整份名单尚未生效或已经到期时拒绝预检。没有按地址查询的命令行参数。非零退出时请先排查配置、权限、文件格式、摘要和时钟，不要修改原始记录以通过检查。

3. 仅在核对通过后，在独立中心的私有配置中同时设置以下两行，替换文件路径和摘要。保留前一版已核准文件及其有效期，按变更流程重启中心。当前进程只使用启动时校验过的内存副本。

```ini
TRAP_SOURCE_INDICATORS_FILE=/srv/sahara-reference/approved.indicators.json
TRAP_SOURCE_INDICATORS_SHA256=DIGEST
```

4. 使用已有的获批会话确认结果。缺一项、路径或摘要格式错误将阻止启动。文件不可读、内容不合法或摘要不匹配时显示情报不可用，采集和其他参考库独立工作。更换或撤回时请同时更新两项并重启。紧急停用则同时移除两项并重启。不会自动回滚到旧名单。独立中心恢复时，须另行核实这份外部参考资料及授权，不能将旧快照当作当前版本。

### 名单格式

这是 Sahara 的受限导入格式。下例为空名单的结构示意，使用时需由分发方填入实际时间并重新生成可信摘要。空名单允许明确撤下全部旧记录。

```json
{
  "format": "sahara-source-indicators-v1",
  "published_at": "2026-12-24T00:00:00Z",
  "expires_at": "2026-12-31T00:00:00Z",
  "entries": []
}
```

文件为 UTF-8 JSON，最大 4 MiB、10,000 条记录。拒绝重复键、额外字段、字段别名和重复地址。时间统一为 2000 至 2099 年之间的 UTC 整秒，格式与上例一致。所有区间左闭右开。名单有效期最多 30 天。每个 `entries` 成员恰有以下六个字符串字段。

| 字段 | 取值和用途 |
| --- | --- |
| `address` | 单个规范 IPv4 或压缩小写 IPv6，遵循 Go `netip.Addr.String()` 表示。拒绝网段、域名、端口、区域、映射写法及站点排除的非公网网段。 |
| `category` | `automation` 表示自动化流量，`abuse_report` 表示滥用报告，`shared_egress` 表示共享出口。分类由名单提供者给出。 |
| `confidence` | `low`、`moderate`、`high`。这是提供者的判断等级，没有经过站点的概率校准。 |
| `valid_from`、`valid_until` | 单条记录标注期，起点不得晚于发布，终点须晚于起点，全长最多 90 天。名单本身先过期时整份停用。 |
| `status` | `active` 或 `withdrawn`。后者明确撤回，不展示原分类和等级。 |

### 核对命中与事件先后

`indicator.status` 有六种结果。整份名单过期为 `stale`，名单不可用或发布时刻仍在将来为 `unavailable`。当前版本中记录已撤回为 `withdrawn`，单项到期为 `expired`，无记录为 `not_found`。仅 `matched` 返回分类、等级、记录标注期及代表事件的时间判断。未命中也不能据此认定正常。

- `before_validity` 表示事件早于记录生效，不能用这条名单记录解释当次访问。
- `before_publication` 表示事件落在记录的标注期内，但早于这个版本发布。只供事后复核。
- `within_window` 表示采证时间落在当前名单和记录的标注期内。本站当时是否获得同一版本，需要另查变更记录。
- `unknown` 表示代表事件的采证时间不可用或晚于当前中心时间。先核对时钟。

判断只关联当前授权会话的代表事件，不能外推到同一来源的全部历史。名单更新、共享出口、分配变化都可能影响解释。应结合其他独立证据复核，遵循 [RFC 9424 关于指标生命周期与误报的讨论](https://www.rfc-editor.org/rfc/rfc9424.html)。特殊用途地址筛选可对照 [IANA IPv4 登记](https://www.iana.org/assignments/iana-ipv4-special-registry/iana-ipv4-special-registry.xhtml) 与 [IANA IPv6 登记](https://www.iana.org/assignments/iana-ipv6-special-registry/iana-ipv6-special-registry.xhtml)。程序使用内置的保守范围，不会联网动态同步。

运行本机 `go test ./internal/control -run TestOfflineSourceIndicatorPublicationReplacement -count=1 -v`，用同一留存普通合成观察及四份独立固定摘要的私有名单重启控制中心。分别核对有效标注、到期且已撤回记录、冲突重复地址和无匹配记录，确认旧版本分类不会穿越重启、合法查询保留审计、事件计数保持一致。
