# 本地合成职业培训账本

该应用提供可执行的合成课程登记、席位分配、候补和受角色约束的学习及考核结果。所有学习者、教师和考核人员均为独立虚构编号。没有真实姓名、学籍、资质证书、教育机构数据或实际成绩。

## 初始化

示例 `spec.json` 定义一个课程及其独立教师、考核员。课程时间为 UTC Unix 秒，模块的最低逻辑耗时为整数分钟，模拟评分为 0 至 100 的整数。

```json
{
  "version":1,
  "world_id":"world-training",
  "site":"synthetic-training",
  "clock_unix_seconds":1800000000,
  "courses":[{"id":"course-first","capacity":2,"starts_unix_seconds":1800003600,"ends_unix_seconds":1800007200,"instructor_id":"actor-instructor","assessor_id":"actor-assessor","pass_percent":70,"modules":[{"id":"module-first","min_minutes":5},{"id":"module-second","min_minutes":10}]}],
  "actors":[{"id":"actor-learner","role":"learner"},{"id":"actor-registrar","role":"registrar"},{"id":"actor-instructor","role":"instructor"},{"id":"actor-assessor","role":"assessor"},{"id":"actor-scheduler","role":"scheduler"},{"id":"actor-administrator","role":"administrator"},{"id":"actor-auditor","role":"auditor"}]
}
```

在私有本机目录建立每个角色独立的 32 字节随机令牌，使用无填充 base64url。`tokens.json` 映射身份至令牌，单角色凭证文档为 `{"actor":"actor-learner","token":"<生成值>"}`。令牌只存在于私有凭证，状态和业务历史不包含令牌或令牌摘要。

```text
sahara world training init --state-dir state --spec spec.json --tokens tokens.json
sahara world training snapshot --state-dir state --credential auditor.json
```

该应用维护单独的 `training-ledger.db`，具有独立 SQLite 应用标识和业务状态类型；共享已有领域事务、幂等和回放实现。创建不覆盖现有数据库，重新启动恢复原有权威状态。

## 课程和报名流程

每个课程定义容量、开始及结束时点、有序模块、指定教师和指定独立考核员。岗位角色、课程依赖和全部模块最低耗时在初始化时校验。课程模型按每课程独立容量和逻辑模块时长提供软件合成异步培训，未模拟现实同步课堂出勤或跨课程时段冲突。每个学习者在同一课程同时只能有一个未终结报名。

| 动作 | 授权和实际状态 |
| --- | --- |
| `request` | learner 在开课前为本人提交申请 |
| `approve` | registrar 审核；有余位且无候补队列时分配席位，否则进入 waitlisted |
| `promote` | registrar 在开课前按已批准版本的 FIFO 顺序提升队首候补；有余位才可入学，后来的申请即使遇到空席也不能越过既有候补 |
| `decline` | registrar 拒绝未批准申请，不消耗席位 |
| `withdraw` | 本人 learner 或 registrar 撤回未终结报名，释放排位或席位；已记录模块保留历史 |
| `start-learning` | 本人已入学 learner 在开课后、结束前开始学习 |
| `record-progress` | 仅指定 instructor 按课程模块的先后顺序登记进度；须从开始或上一个模块完成时刻实际推进所需最低逻辑分钟数 |
| `submit-assessment` | 本人 learner 按要求完成全部模块后提交独立评估 |
| `assess` | 仅指定 assessor 在课程结束前评分，分数为 0 至 100 且零分明确可记录；依据课程阈值形成 completed 或 failed，释放席位 |
| `advance-clock` | scheduler 单调推进合成时钟，开课时过期未批准和仍候补的申请，课程结束时过期其他未终结报名并释放资源 |
| `revoke-actor` | administrator 撤销另一身份，若为学习者则其尚未终结的报名被撤回并释放资源；该身份立即失去登录和重试权限。教师或考核员撤销后无法执行其角色的后续动作 |

撤回、到期及撤销只释放资源，不自动替另一学习者作出审批决定；registrar 必须显式执行 `promote` 且服从原等待队列。课程结束后不会补录进度或考核。每个报名记录保留操作版本、逻辑时间、已完成模块、考核结果及终态。

命令需要唯一 `cmd-` ID、动作和实际 `expected_world_revision`；除时钟、撤销和首次请求外还需 `enrollment_id` 与 `expected_enrollment_revision`。申请带 `course_id`，进度带 `module_id`，考核带数字 `score_percent`（包含明确的 0），时钟带 `advance_to_unix_seconds`，身份撤销带 `target_actor`。

示例请求文件如下。

```json
{"id":"cmd-request-first","action":"request","expected_world_revision":0,"enrollment_id":"enrollment-first","course_id":"course-first"}
```

```text
sahara world training preview --state-dir state --credential learner.json --command request.json
sahara world training apply --state-dir state --credential learner.json --command request.json
```

预览运行真实业务检查，不提交状态；执行重新校验版本及权限并持久化单次真实变更。完全相同的命令与原身份重试取得原始回执。重复、未知、大小写异名、`null`、与动作无关且值为零的字段都会被拒绝。

## 实际回环 HTTP 和角色投影

```text
sahara world training serve --state-dir state --bind 127.0.0.1:0
```

启动回执提供真实 `address` 和 `mode=local_synthetic_training`。CLI 和 HTTP 均使用同一私有 SQLite 权威。仅支持字面回环地址 `127.0.0.1` 或 `::1`，每次请求用 `X-World-Actor` 和 `Authorization: Bearer ...` 凭证，并检查本机地址、Host、跨站边界、方法、内容类型和请求大小。

| 路由 | 方法 |
| --- | --- |
| `/v1/snapshot` | GET |
| `/v1/preview` | POST |
| `/v1/apply` | POST |
| `/v1/history?after=0&limit=100` | GET，审计员或管理员 |
| `/v1/verify` | GET，审计员或管理员 |

学习者的 Snapshot 以及 Preview.NextState 仅含本人身份及本人报名、进度和评估。课程公开的席位、候补数量、要求和岗位编号可见，其他学习者的记录、成绩和小班成绩聚合不返回。本人提交之外的既有报名修改统一拒绝，即使标识不存在；避免通过版本差异获取他人的报名是否存在。审核和运维角色仍可读完整的虚构权威状态。

预览和实际回执包含完整权威业务前后状态摘要。学习者的投影视图不能作为完整状态摘要输入。事件记录实际变化的报名/课程对象标识和逻辑时间、观察时间、命令版本、前后摘要及前事件摘要。审计可以从 genesis 全量复算，同时独立重建课程容量、FIFO 队列、模块耗时、评估角色与结果。

```text
sahara world training history --state-dir state --credential auditor.json --after 0 --limit 100
sahara world training verify --state-dir state --credential auditor.json
```

## 实测范围和界限

```text
go test ./internal/world -run '^TestTraining' -count=1 -v
go test ./internal/app -run '^TestWorldTrainingCLI$' -count=1 -v
```

真实本机 SQLite 流程验收覆盖批准/候补/退课/重新分配、跳队及超位拒绝、角色及模块顺序和最低用时、完成与未通过（包含确切 0 分）、未确认与候补在开课过期、入学未完成在课程结束过期、身份撤销、并发版本冲突、精确重试、重启后回放及旧事件异常拒绝。实际多客户端回环 HTTP 追加检查学习者的本人记录、他人报名拒绝、完整审计投影和摘要一致性。

该模型仅提供上述正常合成职业培训语义。真实教育学、专业资质、独立领域专家、现场授权、隔离宿主和完整 V3 高交互资格尚需另外验收，不能将本应用计入已满足全部 V3 条件的新增资源数量。
