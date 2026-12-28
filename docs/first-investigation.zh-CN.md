# 从一条个人站点示例事件完成首次调查

适用于控制库 23 版的本机三角色站点。下面使用全新、自选目录的站点和回环地址。只发送一次内置的合成 HTTP 访问。该访问会按本地策略留存并计入统计，建案、分派、结案、取证决定和读取也会留下记录。建议用独立的练习站点，不要把演练记录混入正式数据。

## 准备练习站点

准备一个已有的[私有父目录](private-dir.zh-CN.md)。以下命令中的 `SITE_DIR` 指父目录下尚未创建的站点目录，`STAFF_DIR` 指站点外单独保管个人密钥的私有目录。两者都用完整路径。Windows PowerShell 将 `sahara` 换成 `.\sahara.exe`，Linux 和 macOS 在程序目录使用 `./sahara`。选择三个互不重复的空闲端口，下面使用默认值。

```text
sahara setup --site "SITE_DIR" --require-evidence-approval
sahara operator create --site "SITE_DIR" --id desk-analyst --role analyst --output "STAFF_DIR/desk-analyst.token"
sahara operator create --site "SITE_DIR" --id desk-evidence --role evidence --output "STAFF_DIR/desk-evidence.token"
sahara operator create --site "SITE_DIR" --id desk-approver --role approver --output "STAFF_DIR/desk-approver.token"
sahara doctor --site "SITE_DIR"
sahara start --site "SITE_DIR"
```

每个账号单独设置口令，按提示在终端中输入两次。不要把密钥、口令或整个配置文件发给他人。真实团队使用不同人员的账号，按[操作员与双人取证](operator-access.zh-CN.md)分别受控交付。若只核对建案与结案，可先只建调查员。严格模式缺少证据员或审批员时，取证授权无法完成。

看到“站点已启动”后保留这个终端。另开一个终端并从同一程序目录执行以下命令。

```text
sahara local --site "SITE_DIR" --status
sahara local --site "SITE_DIR" --sample
```

确认三个服务就绪。记录第二条命令返回的完整事件 ID。自选目录必须带上 `--site`。Windows 双击菜单 7 只用于默认个人站点。若请求结果未确认，先检查站点和事件留存，不要连续重发。

## 管理员定位和分派

1. 在本机浏览器打开启动窗口给出的控制台地址。默认是 `http://127.0.0.1:9000/`。只取本次站点 `control/.env` 中 `TRAP_ADMIN_TOKEN` 的值，在登录页输入。不要把令牌放入地址栏或事件检索框。
2. 在“总览”展开“从一次示例访问开始”。将终端返回的事件 ID 粘到“定位示例事件”，点“检索此事件”。检查只有一条结果，事件 ID 完全一致。仅检索不会创建案件。
3. 点“打开或新建案件”，核对案件修订为 1。点“查看案件队列”，记下案件编号。全新练习站点应只有一案，状态为待处理、未分配，分派版本为 0。
4. 返回“事件检索”，把同一编号输入“精确事件 ID”，点“检索”。再次打开案件并返回队列，案件编号和总数应不变。
5. 在该案选择 `desk-analyst`，点“转派”。核对负责人及分派版本 1。点击“退出”。

## 调查员复核与结案

使用 `desk-analyst` 的个人密钥和独立口令登录。在“案件队列”选择“我的案件”，核对案件编号、负责人和“变更历史”。用“查看案件”检查该事件。在“事件检索”选中同一事件，进入“查看会话”，核对对应会话的记录编号。调查员不能查看原始证据、来源地址，也不能导出原始会话调查包。取得案件分派不会改变这些权限。

完成复核后，在队列中点“结案”。选择“已结案”，应保留原负责人，分派版本为 2，证据修订仍为 1。结案只改变协作状态，不删除事件或停止采集。

## 可选的双人取证练习

只在本机练习数据上操作。依次使用两个独立的浏览器会话，保持证据员本次登录有效。

1. 证据员登录后在“会话”选择这个 HTTP 会话。核对记录编号，再点“查看原始证据”。将申请用途设为“案件复核”，提交后显示等待审批。此时不应显示证据内容。
2. 审批员在“待我审批”核对账号、对象和用途，决定批准或驳回。批准只针对申请人本次登录、这一个对象，有效期最长 10 分钟。驳回后不能读取。
3. 批准后，证据员可在“取证申请”查看状态。返回同一会话再次点“查看原始证据”才会读取。查看后点“隐藏取证数据”，不复制或外传内容。
4. 审批员点“撤销授权”并确认。证据员再次请求时应重新出现申请提示。先前已经看过的内容无法通过撤销收回。无需重复提交，取消申请窗口后分别退出。

## 重启核对

在原窗口按 Ctrl+C 正常停止练习站点。停止后执行以下命令，避免更换站点目录或重新执行 `setup`。

```text
sahara verify-audit --site "SITE_DIR"
sahara doctor --site "SITE_DIR"
sahara start --site "SITE_DIR"
```

重新登录具名调查员，在“我的案件”与“已结案”中查找原案件编号，核对转派和结案的顺序、操作人及版本。重启不会续用上一轮浏览器登录。审计链校验验证当前留存记录的一致性。检测整段尾部被移除还需独立保存的外部检查点。

## 自动验收

`TestPersonalInvestigationBrowser` 使用独立临时目录和实机浏览器，角色服务只绑定本机回环地址。测试通过 CLI 创建全新的合成账号。口令和浏览器测试输入通过标准输入传递。测试不连接生产站点，不以伪造的接口响应替代业务流程。

为 `SAHARA_UI_PYTHON` 指定已安装 Playwright 的 Python 解释器，必要时用 `SAHARA_UI_CHROMIUM` 指向本机 Chrome。可配对指定 `SAHARA_TEST_SITE_EXECUTABLE` 和 `SAHARA_TEST_SITE_SHA256`，让测试先核对待验程序的摘要。执行 `go test -p 1 ./internal/app -run '^TestPersonalInvestigationBrowser$' -count=1 -v`。未指定解释器时该用例会跳过。此演练不代表互联网部署、高并发、多租户隔离或外部身份平台验收。
