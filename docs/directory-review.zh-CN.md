# 组织目录与 Sahara 授权的离线复核

当企业目录的应用授权状态变化或账号到期时，Sahara 中的本地组织授权可能仍然有效。`directory-review` 帮助维护人找出这类差异。**本命令只读，差异由负责人另行批准和处理。** 支持原有停机离线最小清单复核，以及独立签收的单一明确主体 LDAPS 核对。没有目录全量同步、LDAP 用户登录或自动撤权。

## 单主体 LDAPS 核对

此模式沿用站点停机、独立HTTPS中心、私有配置、现有OIDC主体及本地授权历史检查。目录负责人从已批准的对应关系创建私有 `.ldap-map.json`，完整指定 `format=sahara-ldap-review-plan-v1`、`site`、`issuer`、`client_id`、`operator_id`、发行时本地授权 `revision` 与 `role`、实际 OIDC `sub`、`ldaps_endpoint`（唯一指定的 LDAPS 主机及端口）、独立可信CA文件的 `ca_sha256`、只读服务 `service_dn`、目标 `entry_dn` 与 `entry_uuid`、固定角色 `group_dn` 与 `group_entry_uuid`、`status_contract=application-employeeType-active-disabled-v1` 和 UTC 整秒的 `valid_from` / `valid_until`。方案有效期最长24小时。当前本地 OIDC 身份、角色、授权修订必须对应核准方案，任何缺件、修订变化或状态不明都在接入目录前拒绝。

目录负责人独立签收方案原始字节的 SHA-256。签收格式 `sahara-ldap-review-receipt-v1` 有 `format`、`site`、`plan_sha256`、`approved_at`、`signature`，Ed25519 签名输入是 UTF-8 前缀 `sahara:ldap-review-receipt:v1`、NUL 字节和前四字段按键排序的紧凑 JSON。公钥和方案摘要仍由独立渠道固定。证书信任仅使用方案摘要所固定的专用 CA PEM，主机名/IP及证书链均须通过TLS验证。只读服务口令通过另一私有普通文件提供，使用文件的完整值，禁止附加行结束符。所有输入位于站点状态目录之外，并在复核前后验证文件及本地状态未变。

示例命令（路径和独立核准的摘要、公钥均由负责人提供）

```sh
sahara directory-review --state-dir /private/site --ldap-map /private/approved/subject.ldap-map.json \
  --sha256 "$APPROVED_PLAN_SHA256" --receipt /private/approved/subject.receipt.json \
  --receipt-key "$APPROVED_RECEIPT_KEY" --ldap-ca /private/approved/ldap-ca.pem \
  --ldap-bind-secret /private/approved/service.key --json
```

方案只能核对一个确定的目录主体。经服务认证后按固定对象读取 `entryUUID` 和 `employeeType`，校验稳定标识，再对固定角色组的 `entryUUID` 和 `member` 做比较。目录负责人签署的 `employeeType` 值 `active` / `disabled` 表示此应用的目录授权声明，无法辨明的值保持未知。映射不代表通用 LDAP 或 AD 账号是否启用、账号到期、用户口令是否可登录。报告区分签收、本地授权、TLS、服务认证、对象稳定身份、目录声明、角色组身份和成员关系，范围固定为 `one_approved_subject`，不输出主体、DN、UUID、凭据、地址或全目录计数。目录无权读取、身份漂移、缺组或连接错误时保留未知。目录声明停用或固定角色组比较不匹配时必须另行复核。目录主张与现有本地账户权限保持各自独立，任何本地停用均需原管理审批流程，由现有 OIDC 本地授权再次核对。

CI 的 `directory-ldaps` 作业使用独立临时的回环 OpenLDAP、合成主体、只读服务身份、独立证书和真实目录生成的稳定 UUID。它验证真实 LDAPS、固定对象读取及 Compare，并核对签收时效、TLS失败、服务密码错误、稳定标识不符、缺组、无权限读取及既有本地批准撤权状态。正式环境的 AD 特有属性、用户直登及现场部署仍需独立验收。

适用范围为已登记 [OIDC 组织操作员](operator-sso.zh-CN.md)的独立 HTTPS 控制中心。可以在启用强制组织登录之前或之后使用。只检查本站当前有效的组织授权，本地口令账号、服务账号、节点身份及身份平台上未授予本应用的人员不在范围内。目录状态不等于实际在职状态。

## 一、准备最小清单

1. 由目录和身份平台负责人共同确认**单一发行方、单一客户端、仅本站授权范围**。导出时保留本次复核需要的停用与过期对象。全组织通讯录、所有员工清单和仅含最近一次变更的增量文件都不适用。
2. 用企业已经批准的身份管理对照记录，将目录稳定标识与本站客户端的实际 `sub` 逐个核对。不得根据姓名、邮箱、登录名、UPN、DN 或外部群组猜测。缺少权威映射就停止相关判断，并记录待核实范围。
3. 在控制中心状态目录外准备一个[私有目录](private-dir.zh-CN.md)。清单目录也必须位于其他中心、站点、设备、批次及角色状态目录之外。由授权工具生成 UTF-8、无 BOM、单个 JSON 对象，后缀 `.directory.json`，最大 1 MiB，最多 512 行。请勿提交到仓库、粘贴进工单、放到站点内或直接以电子表格打开。不要附加密码、口令散列、访问令牌、身份断言、地址或联系方式。
4. 由交付人确认来源系统、授权范围、采集时间、记录总数和文件原始字节的 SHA-256，使用独立的受信渠道签收这些信息。**文件摘要只用于比对字节，无法验证发布者身份。** 两个文件一起被替换时，同目录的一份摘要不能提供独立保证。未取得独立签收或不能确认来源时，不做放行判断。

具有明确 `TRAP_ENTERPRISE_SITE` 绑定的独立中心还可以使用 `--receipt /private/staff.receipt.json --receipt-key HEX` 核验目录负责人签收。由身份与目录负责人核实完整本站授权范围和主体映射后，使用独立保管的 Ed25519 私钥签发。操作者从已批准的独立渠道取得该公钥的 32 字节小写十六进制值，同时保留独立取得的清单 SHA-256。签收 JSON 包含五个必填字段 `format`（`sahara-directory-receipt-v1`）、`site`（完整站点绑定）、`snapshot_sha256`（清单原始字节摘要）、`approved_at`（UTC 整秒，清单采集之后）和 `signature`（64 字节小写十六进制）。签名输入为 UTF-8 字节 `sahara:directory-receipt:v1`、一个 NUL 字节、其余四个字段的排序键紧凑 JSON。两个参数必须同时提供，签收文件仍须位于站点外私有目录。签收成功以 JSON `receipt_verified:true` 表明签名和范围已核验，原清单时效和本地授权逐项对照仍适用。旧的独立摘要工作流保持可用。

可把[清单格式定义](directory-review.schema.json)导入现有导出工具做格式检查。程序还会校验重复字段、有效日期、重复映射、文件权限、授权记录以及实际采集时间。示例内容全部虚构，时间固定，只用于解释格式。不要通过改写旧清单时间使检查通过。

```json
{
  "format": "sahara-directory-snapshot-v1",
  "source": "ad",
  "captured_at": "2026-12-27T10:20:00Z",
  "issuer": "https://identity.example.invalid/realm",
  "client_id": "sahara-demo",
  "rows": [
    {
      "entry_uuid": "aba765c5-7c41-43b3-80a8-6bf18e3a8b9d",
      "sub": "opaque-synthetic-subject-A",
      "enabled": false,
      "expires_at": "never"
    },
    {
      "entry_uuid": "9fe5ac98-dda6-4730-8ff1-3638a719e875",
      "sub": "opaque-synthetic-subject-B",
      "enabled": true,
      "expires_at": "2026-12-27T09:00:00Z"
    }
  ]
}
```

所有字段必填，名称区分大小写。不接受额外字段、重复键、注释、空白占位、CSV 或原始 LDIF。

| 字段 | 约定 |
| --- | --- |
| `source` | `ad` 或 `ldap`，表示数据来源。两类均使用下面的统一字段。 |
| `captured_at` | UTC 整秒时间，仅接受示例形式的 `Z` 结尾。以本批状态实际采集时间为准，多次采集使用最早的有效时刻。复制、转码、上传或下载时间不能代替采集时间。 |
| `issuer`、`client_id` | 与当前私有 OIDC 配置逐字节匹配，分别不超过 1024、256 个无空格的可打印 ASCII 字符。 |
| `entry_uuid` | 来源对象的非零 UUID，使用标准带连字符文本。仅用于同一批次的重复检查，字母大小写不影响 UUID 比较。 |
| `sub` | 此 OIDC 客户端的确切主体，1 至 255 个无空格的可打印 ASCII 字符，区分大小写。不能留空、改写或推算。 |
| `enabled` | JSON 布尔值 `true` 或 `false`。无法确认时填写 `null`。 |
| `expires_at` | UTC 整秒时间，或明示不设到期的 `"never"`。无法确认时填写 `"unknown"`。检查时刻达到该时间即视为过期。 |

### AD 与 LDAP 字段如何转换

- **AD 对象。** 从已获授权的导出结果中使用系统分配的 `objectGUID`，先由目录工具正确转换成标准 GUID 文本。不要直接把二进制字节拼成字符串。[Microsoft 的 objectGUID 字段说明](https://learn.microsoft.com/en-us/windows/win32/adschema/a-objectguid)
- **AD 停用。** 取 `userAccountControl` 的 `ACCOUNTDISABLE` 位，掩码为 `0x0002`。该位置位则 `enabled=false`，未置位表示未设置此停用标志。不能把整个组合值只与数字 2 比较。临时锁定和密码规则有各自的含义，不作为离职证明。不可读时保留未知。[Microsoft 的 userAccountControl 标志表](https://learn.microsoft.com/en-us/troubleshoot/windows-server/active-directory/useraccountcontrol-manipulate-account-properties)
- **AD 过期。** `accountExpires` 以 UTC 1601 年 1 月 1 日起的 100 纳秒间隔计数。精确整数 `0` 和 `9223372036854775807` 均转成 `"never"`。其他有效正整数由受信导出工具转 UTC，以秒向下取整，可能提前不足一秒进入人工复核。不要用浮点数近似大整数。缺字段、无法解析、无权读取或越界时用 `"unknown"`。密码永不过期不能替代账号到期字段。[Microsoft 的 accountExpires 字段说明](https://learn.microsoft.com/en-us/windows/win32/adschema/a-accountexpires)
- **LDAP。** 实现 [RFC 4530](https://www.rfc-editor.org/rfc/rfc4530.html) 的目录可使用服务器生成的 `entryUUID`。需要由目录负责人确认停用和到期属性在该产品、部署和策略下的实际含义。其他身份管理服务的 `active` 字段也要按提供方契约核实。[RFC 7643 第 4.1.1 节](https://www.rfc-editor.org/rfc/rfc7643.html#section-4.1.1) 同样将该属性的最终语义交由服务提供方定义。没有稳定标识或明确映射时不要自行生成 UUID 补齐。
- **组织登录的主体。** [OpenID Connect Core 第 5.7 节](https://openid.net/specs/openid-connect-core-1_0.html#ClaimStability) 和[第 8 节](https://openid.net/specs/openid-connect-core-1_0.html#SubjectIDTypes)说明身份标识和成对主体的适用范围。[Microsoft Entra 的声明参考](https://learn.microsoft.com/en-us/entra/identity-platform/id-token-claims-reference)也区分 `oid` 与按应用区分的 `sub`。不得用 `objectGUID`、`entryUUID` 或 `oid` 直接替换 `sub`。Sahara 按登记时的发行方、客户端和主体核验本地授权。

## 二、停机运行

确认本站使用当前控制库版本。停止中心及所有相关写入者，保留现场，确认设备时钟正确。预检需要私有 `.env`、`control.db`、`operators.db`（最大 512 MiB）、本地 `*.oidc.json` 及其中引用的专用 CA。授权库须通过数据库完整性检查，并核实账号记录、变更历史和孤立历史。控制库与授权库均应正常关闭并且没有数据库辅助文件。复核前后会再次核对清单及 OIDC 配置引用的实际文件身份和内容。遇到残留 WAL、SHM 或回滚日志时按[恢复手册](recovery-operations.md)处理，切勿直接删除。此复核不验证控制台证书或身份平台是否可用。启用强制登录前仍需执行 `operator oidc-check` 并完成实登验收。

下面的 `RECEIPT_SHA256` 代表独立核准的 64 位小写十六进制摘要。参数中的文件路径须为本机绝对路径。命令只读取指定状态目录的配置，不继承其他目录或进程中的身份平台设置。

```sh
sahara help directory-review
sahara directory-review --state-dir /srv/sahara/control --input /vault/review.directory.json --sha256 "$RECEIPT_SHA256" --max-age 4h
```

```powershell
.\sahara.exe directory-review --state-dir "D:\Sahara\control" --input "D:\Private Review\staff.directory.json" --sha256 $RECEIPT_SHA256 --max-age 4h --json
```

- `--max-age` 默认为 24 小时，可收紧到 1 分钟至 24 小时的整秒时长。采集时间晚于本机、年龄达到或超过上限、核查期间跨过相关有效期边界，均不能通过。没有在线时间证明或自动跟踪前一份清单，请另行登记已签收的最新批次。
- 控制台和 JSON 默认只显示摘要。`--json` 包括检测与采集 UTC 时间、目录类型、有效期上限、状态和数量，不返回文件路径、主体、目录 UUID、账号名、密钥或输入摘要。分享前仍需评估组织规模和授权情况的敏感性。
- 需要查明具体对象时，在有人值守的私有交互终端重新运行，追加 `--local-details`。明细最多含从 1 开始的目录行号、已确认的本地账号 ID、当前修订和原因。拒绝与 `--json` 合用或重定向输出。请勿录屏或转发。

## 三、判读与人工复核

| 结果 | 操作 |
| --- | --- |
| `matched`，退出码零 | 每项当前有效组织授权都有唯一的已启用、未过期记录，范围内没有歧义或多余行。仍需核对签收范围和人数，本结论不能代替考勤、在职或身份平台实时认证。 |
| `review_required`，非零 | 唯一匹配的当前有效授权涉及目录停用或过期。交由身份负责人核对是否存在离职、调岗或数据延迟。 |
| `unknown`、无完整结果或其他非零退出 | 来源无法核验、资料过旧、映射异常、权限不足、站点在运行或本地状态不完整。先排查原因，不可据此授予、停用或恢复账号。 |

`compared=false` 表示没有可采信的比对结果，不要将零计数理解为无风险。`duplicate_rows` 包含 UUID 或主体重复的全部相关行，这些行不参与停用、过期判断。`unmatched_rows` 表示未能对应本站有效授权。本地登记接口对已停用、已撤销、已过期和尚未登记的主体均可能返回无法匹配，程序不会猜测具体原因。`missing_active_oidc` 表示清单遗漏的有效本地组织授权，不能单凭缺失判定离职。`disabled`、`expired`、`unknown_status` 可在同一条目上同时出现，不能相加得到人数。

存在异常时，先在原有审批渠道核实清单范围、目录状态及组织主体对照。需要调整访问权限时，由获授权的维护人按[操作员管理手册](operator-access.zh-CN.md)重新核实本地账号和当前修订，单独执行审批后的操作，并核对变更记录。最后一名组织管理员变更前，先确认其他负责人的登录可用性。仅修改目录或完成本次复核不会主动结束已经签发的 Sahara 会话。

## 四、本机验收

`go test -p 1 -count=1 -run "^TestDirectoryReview" ./internal/directoryreview ./internal/app` 使用临时私有文件和虚构身份覆盖停用、到期、重号、未知、漏行、错客户、时效、摘要、权限、停机占用和脱敏。额外设置 `SAHARA_DIRECTORY_REVIEW_EXECUTABLE=1` 可在构建环境用独立临时程序核验退出码和管道限制。测试没有连接任何真实企业目录。
