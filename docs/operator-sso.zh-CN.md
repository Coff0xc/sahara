# 组织身份登录与多因素验证

Sahara 支持在**独立的 HTTPS 控制中心**启用一个预先配置的 OpenID Connect 身份提供方。只覆盖已经在本站登记的操作员，不按姓名、邮箱、域名或外部组自动授权。受管的 `setup` 站点、HTTP 入口和现有 `serve access` 网关不启用此流程。网关会去除 Cookie，不能透传本流程。此版本尚未直接对接 LDAP、AD 或 SAML。

身份平台负责认证和多因素验证，Sahara 核对签名断言后再检查[本地角色与审批](operator-access.zh-CN.md)。组织登录与个人密钥账号类型互斥，不能为组织账号重设本地口令。**默认允许并行使用原有的登录方式。** 要求所有人员经组织登录访问管理接口，请完成第 4 节的启用步骤。团队如需双人取证，另设 `TRAP_REQUIRE_EVIDENCE_APPROVAL=true`。

## 1. 准备身份提供方

1. 为控制中心配置独立 TLS 证书和私钥，登记一个机密 Web 客户端。控制台与身份平台使用不同的主机名。将回调登记为管理 origin 加 `/api/v1/operator/oidc/callback`，例如 `https://console.example.invalid/api/v1/operator/oidc/callback`。只允许精确匹配。
2. 使用授权码流程、PKCE S256、`client_secret_basic`、`openid` 范围，授权结果以查询参数返回。控制台网址仅含方案、主机、可选端口，不带末尾斜杠。身份平台的授权、令牌及公钥端点均须与发行方同源，不得含凭据、查询、片段或重定向。
3. 提供方须在 RS256 或 ES256 签名的 ID Token 中返回准确的 `iss`、唯一的受众 `aud`、稳定的 `sub`、`iat`、`exp`、`nonce` 和 `auth_time`。若有 `azp` 须与本客户端匹配。要求 `max_age=3600`。Sahara 限制登录时间和签发时间，务必校准系统时钟。
4. 默认检查签名 `amr` 数组包含 `mfa`。如果同时配置 `required_acr`，签名 `acr` 还必须与指定值完全一致。只有在身份提供方有明确的多因素认证等级契约时，才可设置 `require_amr_mfa=false` 并配置非空的 `required_acr`。关闭两项检查会使配置无效。不同组织对 `acr` 的含义可能不同，请按自己的身份平台验证。

实现依据包括 [OpenID Connect Core 的 ID Token 校验](https://openid.net/specs/openid-connect-core-1_0.html#IDTokenValidation)、[OAuth 2.0 安全最佳实践](https://www.rfc-editor.org/rfc/rfc9700.html)和[认证方法参考值](https://www.rfc-editor.org/rfc/rfc8176.html)。签名及授权码交换使用 [Go OIDC](https://pkg.go.dev/github.com/coreos/go-oidc/v3/oidc) 和 [Go OAuth2](https://pkg.go.dev/golang.org/x/oauth2)。

## 2. 控制中心配置

在受保护的本机目录新建 `staff.oidc.json`。以下均是无效示例，须替换成本站配置。私有目录和文件只允许相应服务身份及系统管理身份访问。禁止将客户端秘密提交到代码仓库、记录进工单或传给采集器。

```json
{
  "origin": "https://console.example.invalid",
  "issuer": "https://identity.example.invalid/realm",
  "authorization_endpoint": "https://identity.example.invalid/realm/authorize",
  "token_endpoint": "https://identity.example.invalid/realm/token",
  "jwks_uri": "https://identity.example.invalid/realm/keys",
  "client_id": "sahara-control",
  "client_secret": "replace-with-provider-secret",
  "require_amr_mfa": true
}
```

- 可选 `issuer_ca_file` 指向本地私有 PEM 文件的绝对路径。指定后回程只信任这组根证书。默认使用系统根证书。浏览器需要独立信任两个站点的 HTTPS 证书。
- 标识符、端点和客户端秘密限不含空格的可打印 ASCII，秘密至少 16 个字符。配置文件限 16 KiB，严格拒绝重复字段、未知字段、缺少必填项和非预期类型。
- 控制中心 `.env` 新增 `TRAP_OPERATOR_OIDC_FILE=/srv/sahara-identity/staff.oidc.json`，Windows 可使用 `D:\SaharaIdentity\staff.oidc.json`。确保已设置 `TRAP_CONTROL_TLS_CERT` 和 `TRAP_CONTROL_TLS_KEY`。仅指定这一个固定提供方，不从用户输入获取配置。修改文件后重启中心，现有会话失效。
- 控制中心只在登录回调时请求固定的令牌和公钥端点，不使用系统代理，不跟随跳转。后端请求超时 7 秒，回调验证总超时 12 秒，响应体上限 512 KiB。访问日志、入口代理和监控系统应避免记录回调查询参数、请求体、Cookie 和 Authorization 头。

## 3. 登记和撤销

在已经初始化的控制中心状态目录之外准备一个受保护的输入文件，仅含身份平台为**此客户端**登记的确切 `sub` 值。也可以从受控的目录工具直接通过管道提供。该输入流限一行、1 至 255 个可打印非空白 ASCII 字节，不能把邮箱作为推测的主体标识。下例使用 Unix shell 表示输入重定向。

```sh
sahara operator enroll --state-dir /srv/sahara/control --id staff-a --role auditor --ttl 720h --subject-stdin < /secure/staff-a.subject
sahara operator list --state-dir /srv/sahara/control
sahara operator history --state-dir /srv/sahara/control --id staff-a
sahara operator renew --state-dir /srv/sahara/control --id staff-a --revision 1 --ttl 720h
```

PowerShell 可用 `Get-Content -Raw -LiteralPath 'D:\Protected\staff-a.subject' | .\sahara.exe operator enroll --state-dir D:\Sahara\control --id staff-a --role auditor --subject-stdin`。凭据目录和标识文件应放在仓库外。登记记录只保存发行方、客户端及主体三者绑定的认证摘要。相同绑定不能重复登记，永久撤销后也不能重新使用。变更客户端或发行方前，需规划新绑定与旧授权撤销。

账号停用、角色调整与永久撤销沿用 `operator suspend`、`operator role` 和 `operator revoke`，必须指定当前 `--revision`。身份提供方会话和 Sahara 会话独立。仅在身份平台注销无法即时撤回已签发的 Sahara 会话，需要即时阻断时同时停用本地账号。退出 Sahara 不会注销组织内其他应用。

## 4. 可选的强制组织登录

仅适用于独立 HTTPS 控制中心。启用后，管理及审批接口拒绝共享令牌、本地个人登录和本地会话。控制台只显示组织登录入口。访问错误的域名或端口时，浏览器提示使用已登记的控制台地址，不会开放备用令牌输入框。旧令牌与本地账号记录不会自动删除。请继续保护原密钥，停机取消强制后它们可能重新有效。

| 身份 | 启用后的边界 |
| --- | --- |
| `administrator` 组织管理员 | 只能由已登记的 OIDC 身份担任。可查看运行状态、管理节点和策略、处理告警及案件、管理场景与通知、查询和结束其他有效登录。操作记在本人名下。不能审批、读取原始证据或来源 IP、导出含原始证据的会话报告。 |
| 其他组织操作员 | 仍按各自角色授权。读取原始证据需有独立的 `evidence` 和 `approver`。分派案件时只能指定有效的组织调查员。 |
| [服务账号](service-accounts.zh-CN.md)和已登记节点 | 继续在原有监控、SIEM 或节点专用入口认证，不能据此打开人员管理功能。公开存活检查保持原样。依赖旧管理令牌的脚本需要提前调整。 |
| 受信控制主机维护人 | 仍能在本机登记、续期、撤销账号和更换配置。应限制主机与密钥访问，并在操作系统侧记录维护人。 |

### 启用步骤

1. 确认可以从控制主机本地终端维护。先按第 2 节配置 HTTPS 和组织登录，保留兼容模式。管理员、证据员、审批员分别准备独立主体。建议至少两名可值班的组织管理员。
2. 在控制中心本机登记管理员。也可在核对当前修订后对已登记的组织账号执行 `operator role`。本地口令账号不允许提升为组织管理员。

```sh
sahara operator enroll --state-dir /srv/sahara/control --id duty-admin --role administrator --ttl 720h --subject-stdin < /secure/duty-admin.subject
```

3. 让各负责人用组织账号在登记的 HTTPS 地址完成一次实际登录。管理员应看到本人编号和“组织管理员”，可以打开“人员权限”和“运营报告”。核实独立审批员能正常工作。只有完成身份验证、兑换本站会话并成功写入审计的登录才计入检查。单纯登记或填写账号 ID 不会通过。
4. 停止控制中心、网关和其他写入进程，保管好当前备份。用私有状态目录的绝对路径运行只读检查，须有 `.env`、绝对路径的 HTTPS 证书和私钥、匹配版本的安静控制库与授权库。存在 SQLite 日志或写入者时先正常关闭并确认数据完整性，不要删除 WAL、SHM 或日志。预检仅读取指定目录的 `.env`，启动时也要核对外部环境和工作目录没有覆盖其中的设置。

```sh
sahara operator oidc-check --state-dir /srv/sahara/control
```

5. 检查退出码为零、`candidate=false`、`ready=true`，并对照下表检查值班人员覆盖。将控制中心私有 `.env` 中的 `TRAP_REQUIRE_OPERATOR_OIDC` 设为唯一一行 `TRAP_REQUIRE_OPERATOR_OIDC=true`。再次运行上面的检查，此时还应有 `required=true`。正常启动中心并复核组织登录和管理操作。节点不需要此选项。

| JSON 字段 | 解释 |
| --- | --- |
| `required`、`previously_required` | 当前预检配置的要求，与控制库最近一次已登记的要求。新旧策略不同可能表示正在切换。 |
| `profile_checked`、`candidate` | 本地提供方配置、控制证书与 origin 确认完成，以及本次是否额外指定候选配置。预检不向身份平台发送请求，不检查浏览器信任、网络可达性或外部人员状态。 |
| `active_oidc_administrators`、`verified_administrators` | 当前有效的本地组织管理员授权数，以及其中使用当前提供方配置和同一授权修订完成过实际登录的数量。只有后者至少为 1 才满足启用条件。 |
| `verified_admins_expiring_within_72h`、`verified_approvers`、`verified_evidence` | 三日内到期的已验证管理员数、已按当前配置实登的有效审批员数及证据员数。后两项为零时需先补齐相关权限才能交付需要审批的工作。 |
| `ready` | 此次本地检查结论。出现错误、缺失结果或非零退出码时先排查，不切换。 |

中心用已有审计链校验 `operator_sso_login` 中的授权校验值，绑定本地授权修订、身份提供方、管理 origin、客户端、端点、多因素要求及专用 CA 内容。校验值不能用来登录。Sahara 不把身份断言、真实主体或客户端秘密写入审计。授权轮换、续期、停用后恢复、调整角色或切换提供方配置后，请在再次停机前安排实登复核。旧程序留下的登录事件缺少该校验值，需要重新登录。启用和取消时会记录 `operator_login_policy`。需要扫描本地审计链，检查时间会随记录量增长。

### 更换身份平台证书或配置

在独立私有路径准备新配置和必要的 CA 文件。**不要覆盖现用配置。** 先停机，分别核对现用配置和候选配置。

```sh
sahara operator oidc-check --state-dir /srv/sahara/control
sahara operator oidc-check --state-dir /srv/sahara/control --oidc-file /srv/sahara-identity/next.oidc.json
```

第二条命令只对本次检查使用候选文件，`candidate=true`。身份服务仅更换叶证书、现用 CA 和配置内容不变时，原授权校验值仍可匹配，切换后仍要验证证书链和实登。若专用 CA 文件内容变更，哪怕同一份证书被重新编码，也要重新验证。`profile_checked=true` 但 `verified_administrators=0` 会返回非零，表示本地配置已读、仍缺匹配登录。新发行方或客户端需要核实新的主体绑定，不能复用同名人员猜测授权。

发生这种情况时，保留旧配置和旧 CA 作为回退依据。在批准的维护窗口限制管理入口访问，停止所有相关进程。明确设 `TRAP_REQUIRE_OPERATOR_OIDC=false` 并把 `TRAP_OPERATOR_OIDC_FILE` 指向核过的候选路径。仅在受控维护范围内启动中心，核对实际 HTTPS 和多因素登录。重新执行启用步骤 3 至 5，使用当前配置做最终检查。测试失败时保持隔离，停机恢复原配置、原 CA 和原策略，再核实旧管理员的授权及登录记录。若不能接受临时开放本地登录，先不要切换。

### 失去组织登录后的处置

运行中的账号停用或到期将使其后续请求被拒绝。身份平台不可用时没有自动本地回退，已签发的会话仍受本站到期和停用检查约束。强制模式下若没有符合条件的管理员，下次启动会被拒绝。控制库已记为强制时，直接删去开关也无法启动。不能通过恢复旧库或更改系统时钟处理。

先由另一名已授权管理员核实情况。需要本机恢复时，隔离管理入口并停机，检查 `operator list`、授权历史、控制证书和提供方配置。优先修复原有配置。若需补登记或实登，按上述维护步骤显式设为 `false`，只有在本地账号和旧令牌仍由可信负责人控制时才重新启动。恢复后检查审计、重新启用并再次验证。控制库与所有外部见证一起退回旧版本、主机管理员修改文件及旧程序不执行该策略等情形超出本地保护范围。

## 5. 验收与排查

在配置的 HTTPS 域名打开控制台，使用“使用组织账号登录”。登录完成后检查显示的本地 ID 和角色，由审计员查 `operator_sso_login` 和后续操作。未配置、证书错误、主机名不匹配或身份平台断言未达要求时，不应获得组织身份会话。请使用独立账号分别核对权限和审批，不要在测试工单中粘贴断言或验证码。

- 初次请求和最终兑换要求同源 POST。浏览器通过短时、仅 HTTPS、仅服务端可读的 Cookie 绑定登录流程，授权码需对应一次性状态和 PKCE。开始到回调限 5 分钟，回调完成后 30 秒内只能兑换一次。临时请求与待兑换记录各限 128 个。
- 回调仅跳到站点固定位置。浏览器不会拿到身份平台访问令牌、刷新令牌或 ID Token。签发 Sahara 会话前再次检查本地修订并写入审计。短期会话上限 15 分钟，还受到 ID Token 到期时间、最近认证的一小时时限和本地账号到期时间约束。
- 当前测试使用两个临时回环 HTTPS 服务、临时密钥和真实 Chrome。测试浏览器仅对这两个临时站点容忍本地测试证书，中心到模拟身份平台使用明确的测试 CA 验证。已验证成功、无 MFA、错误认证等级、未知主体、重复回调、撤销、审计不可用等路径。真实企业身份平台、证书轮换、故障恢复和离岗联动仍需在目标部署上验收。
