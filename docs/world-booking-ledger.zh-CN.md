# 本地合成酒店住宿账本

住宿账本提供结构不同于采购和设施维护的可运行合成业务。客房、匿名客户编号、信用、住宿日期、工单、人员和价格全部为虚构数据。信用是内部记账额度，业务不连接银行、支付、结算网络、真实酒店或客户系统。

## 建立本地住宿世界

在私有本机目录内创建 `spec.json`。时间使用 UTC Unix 秒，价格、合成信用及收费使用整数分。以下房间的 `nightly_rate_cents` 是每晚固定价格，`capacity` 是最大模拟入住人数。

```json
{
  "version": 1,
  "world_id": "world-lodging",
  "site": "synthetic-lodging",
  "clock_unix_seconds": 1800000000,
  "rooms": [
    {"id":"room-standard","class":"standard","capacity":2,"nightly_rate_cents":2000},
    {"id":"room-suite","class":"suite","capacity":4,"nightly_rate_cents":3500}
  ],
  "actors": [
    {"id":"actor-guest","role":"guest","credit_cents":20000},
    {"id":"actor-reservation","role":"reservation"},
    {"id":"actor-frontdesk","role":"frontdesk"},
    {"id":"actor-housekeeping","role":"housekeeping"},
    {"id":"actor-scheduler","role":"scheduler"},
    {"id":"actor-administrator","role":"administrator"},
    {"id":"actor-auditor","role":"auditor"}
  ]
}
```

每个匿名角色使用独立生成的 32 字节随机令牌，以无填充 base64url 编码。`tokens.json` 是 actor ID 到其私有令牌的映射，角色凭证文件为 `{"actor":"actor-guest","token":"<生成值>"}`。所有令牌及权威数据库存放于私有本机目录。

```text
sahara world booking init --state-dir state --spec spec.json --tokens tokens.json
sahara world booking snapshot --state-dir state --credential auditor.json
```

数据库 `booking-ledger.db` 仅支持其自身固定 SQLite 应用标识和表布局。初始化不覆盖既有数据；重新启动使用同一权威记录。采购、设施维护和住宿的 SQLite 事务、凭证和历史回放使用共享实现，各领域的业务对象、事件格式和状态机保持独立。

## 正常业务操作

每条命令携带唯一 `cmd-` ID、动作和当前 `expected_world_revision`；修改已存在预约需同时提供 `booking_id` 与 `expected_booking_revision`，清洁需提供 `room_id` 与 `expected_room_revision`。预约为 1 到 30 个整晚，住宿间隔使用秒数、每晚 86400 秒，容量和价格严格按房间约束。模型使用统一的未来到达时点和退房日期，不模拟跨时区、夏令时或实际酒店政策的例外。

| 动作 | 正常业务和凭证角色 |
| --- | --- |
| `request` | guest 请求客房、合成入住人数和未来日期，生成 requested 状态；此时不占用房间日期或信用 |
| `confirm` | reservation 核对客房日期不重叠以及 guest 的可用信用，冻结整笔预订价格后确认；同一房间的日期区间按半开区间计算 |
| `decline` | reservation 拒绝未确认预订，不产生收费 |
| `cancel` | 本人 guest 或 reservation 取消未确认/已确认预订；冻结信用释放，未确认及到达至少 24 小时前取消免费，已确认临期取消扣一晚 |
| `check-in` | frontdesk 在确认预约的到达时点到两小时宽限期内执行，房间必须清洁且实际无人居住，guest 仍有效；成功后房间为 occupied |
| `check-out` | frontdesk 对实际已入住且经过正逻辑时长的客户办理退房，结算全部原预订金额，房间变为 dirty |
| `clean-room` | housekeeping 对未被占用的 dirty 客房完成清洁，使之回到 clean 并保存清洁事件及房间修订 |
| `advance-clock` | scheduler 单调推进时间；未确认预约到达即 expired 无收费，确认预约超过两小时宽限仍未入住则 no_show 并扣一晚、释放剩余冻结信用 |
| `revoke-actor` | administrator 撤销另一身份；该身份不能读取、入住、确认或重试等授权动作；已实际入住的房态仍须由有权 frontdesk 正常结算退房 |

日历预约与实际入住是两类不同状态。可以确认相邻日期的客房预订；如果上一位客户逾期未退房，后续客户实际入住被拒绝，直到有权角色完成退房和清洁。客户提前正常退房仍按原预订总价记账。每项收费由固定价格、日期及状态推导，不接收客户端提交的费用值。

以下是一个正常申请文件示例。

```json
{
  "id":"cmd-booking-first",
  "action":"request",
  "expected_world_revision":0,
  "booking_id":"booking-first",
  "room_id":"room-standard",
  "arrival_unix_seconds":1800172800,
  "departure_unix_seconds":1800259200,
  "occupants":1
}
```

```text
sahara world booking preview --state-dir state --credential guest.json --command request.json
sahara world booking apply --state-dir state --credential guest.json --command request.json
```

`preview` 使用独立的授权事务检查当前真实状态和规则，推导预计状态，不写入数据库。`apply` 重新校验版本和权限，提交事件和实际状态，精确重试返回原回执。`advance-clock` 另带 `advance_to_unix_seconds`，`revoke-actor` 另带 `target_actor`。请求、身份和命令的 JSON 拒绝未知拼写、重复键、`null` 及动作不适用的额外字段，即使其值为零。

## 本机服务及角色视图

```text
sahara world booking serve --state-dir state --bind 127.0.0.1:0
```

就绪回执包含字面回环 `address` 和 `mode=local_synthetic_hospitality`。HTTP 与 CLI 读取同一事务权威，用户凭证通过请求头 `X-World-Actor`、`Authorization: Bearer ...` 提供，令牌不出现在响应、命令记录和历史中。服务仅接受明确的 `127.0.0.1` 或 `::1` 地址，严格校验本地来源、Host、内容类型、请求体大小与跨站请求边界。

| 入口 | 方法 |
| --- | --- |
| `/v1/snapshot` | GET |
| `/v1/preview` | POST |
| `/v1/apply` | POST |
| `/v1/history?after=0&limit=100` | GET，审计员或管理员 |
| `/v1/verify` | GET，审计员或管理员 |

guest 角色的 Snapshot 和 Preview.NextState 仅包含本人预约及本人信用账户。客房公开字段、条件和版本仍可见；他人的入住预约标识不显示，清洁记录为空数组，不显示清洁人员身份。尝试修改他人或不存在预约以获取其存在性、状态和版本均拒绝。运维及独立审计角色保留完整合成权威状态。应用事件和 Preview 的 `before_sha256`、`after_sha256` 均绑定完整权威状态，guest 角色的 `next_state` 则是经过授权的最小投影视图，不能直接作为完整状态复算输入。

```text
sahara world booking history --state-dir state --credential auditor.json --after 0 --limit 100
sahara world booking verify --state-dir state --credential auditor.json
```

审计使用规范化 genesis 和实际提交命令重建所有预约、余额、房态与版本。独立不变量逐一复核确认日期段的互斥关系、guest 冻结和已收费余额、实际入住与退房状态以及后续清洁记录。日常事务另外检查固定数据库布局、凭证条目、全部命令索引与连续序列。凭证哈希和业务事件的私有本机保护不构成外部签名或生产现场证明。

## 实测范围

```text
go test ./internal/world -run '^TestBooking' -count=1 -v
go test ./internal/app -run '^TestWorldBookingCLI$' -count=1 -v
```

本地持久化测试覆盖真实预约、确认、入住、退房、清洁、提前/临期取消不同收费、未确认过期、逾期未到、相邻日期和迟退阻塞、人员权限、超人数、信用不足、并发争用仅一方确认、精确重试以及重新打开数据库后的完整回放。有不同匿名客户的实际回环 HTTP 客户端测试检查本人视图、他人订单拒绝、独立审核视图、角色撤销、预览不写入和摘要一致性；重哈希旧事件后执行独立历史复算仍拒绝篡改。

这是新的真实本机合成住宿业务应用。模型政策属于明确的可复核合成业务契约，未进行独立酒店行业专家评审、真实工作负载宿主验证或完整 v3 高交互资源认证。不能将其计作已完整通过 v3 资格的新增资源。
