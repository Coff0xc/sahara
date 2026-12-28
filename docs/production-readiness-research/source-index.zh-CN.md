# Go 源码与测试索引

基线 `84d5a028bec9b830ac24d1e265040a233dfcc74e`。按 Git 跟踪的 Go 文件统计，行数包含注释和空行。入口为正则提取的显式公开函数或类型、测试计数不等同于覆盖率。

| 模块 | 实现文件 | 测试文件 | 实现行数 | Test 函数数 | 实现文件名 |
|---|---:|---:|---:|---:|---|
| [cmd/sahara](../../cmd/sahara) | 1 | 0 | 23 | 0 | main.go |
| [cmd/sahara-gateway](../../cmd/sahara-gateway) | 1 | 0 | 172 | 0 | main.go |
| [cmd/sahara-guest](../../cmd/sahara-guest) | 1 | 0 | 202 | 0 | main.go |
| [cmd/sahara-hivm](../../cmd/sahara-hivm) | 3 | 0 | 260 | 0 | main.go, pool.go, pool_case.go |
| [deploy/workflow-init](../../deploy/workflow-init) | 1 | 1 | 82 | 1 | main.go |
| [eval/agent-lab](../../eval/agent-lab) | 1 | 1 | 422 | 1 | main.go |
| [eval/capacity](../../eval/capacity) | 10 | 5 | 2523 | 14 | device_linux.go, device_other.go, main.go, pressure.go, production.go, production_load.go, production_recovery.go, production_rig.go, production_timeline.go, recovery.go |
| [eval/corpus-hash](../../eval/corpus-hash) | 1 | 0 | 27 | 0 | main.go |
| [eval/credential-chain-demo](../../eval/credential-chain-demo) | 1 | 0 | 111 | 0 | main.go |
| [eval/mcp-recovery](../../eval/mcp-recovery) | 1 | 1 | 247 | 1 | main.go |
| [eval/migration-rehearsal](../../eval/migration-rehearsal) | 1 | 0 | 113 | 0 | main.go |
| [eval/recovery](../../eval/recovery) | 1 | 0 | 57 | 0 | verify.go |
| [eval/scenario-01](../../eval/scenario-01) | 1 | 0 | 366 | 0 | main.go |
| [eval/score](../../eval/score) | 1 | 0 | 59 | 0 | main.go |
| [eval/study](../../eval/study) | 5 | 3 | 540 | 4 | analyst.go, benchmark.go, cutover.go, main.go, score.go |
| [internal/access](../../internal/access) | 1 | 1 | 321 | 6 | gateway.go |
| [internal/agentgateway](../../internal/agentgateway) | 1 | 1 | 772 | 10 | gateway.go |
| [internal/agentstate](../../internal/agentstate) | 1 | 2 | 484 | 7 | state.go |
| [internal/aidecoy](../../internal/aidecoy) | 2 | 2 | 556 | 12 | handler.go, registry.go |
| [internal/api](../../internal/api) | 1 | 1 | 164 | 1 | http.go |
| [internal/app](../../internal/app) | 19 | 14 | 3763 | 34 | advice.go, ai_verify.go, aidecoy.go, archive.go, cases.go, control_recovery.go, defense_case_history.go, defense_lab.go, defense_review.go, defense_review_queue.go, defense_workspace.go, recovery_verify.go, run.go, trial.go, trial_adapter.go, trial_journal_lock_other.go, trial_journal_lock_unix.go, trial_journal_lock_windows.go, world.go |
| [internal/archive](../../internal/archive) | 1 | 1 | 547 | 7 | archive.go |
| [internal/backup](../../internal/backup) | 2 | 3 | 400 | 7 | restore.go, rollback.go |
| [internal/canonical](../../internal/canonical) | 2 | 3 | 250 | 9 | canonical.go, jsonkeys.go |
| [internal/casework](../../internal/casework) | 5 | 1 | 846 | 2 | advisory_review.go, business.go, case.go, checkpoint.go, detection.go |
| [internal/config](../../internal/config) | 1 | 2 | 445 | 15 | config.go |
| [internal/control](../../internal/control) | 29 | 24 | 3722 | 56 | activity.go, admin.go, agents.go, aidecoy.go, capacity.go, case_advisory_reviews.go, cases.go, context.go, delivery.go, disk_unix.go, disk_windows.go, gateway.go, health.go, identity.go, ingest.go, narrative.go, operations.go, runtime_status.go, scenario_deployments.go, server.go, siem.go, source_rules.go, ssh_lifecycle.go, trace.go, ui.go, workflow_handoffs.go, workflow_health.go, workflow_timeline.go, write_metrics.go |
| [internal/controlclient](../../internal/controlclient) | 1 | 1 | 132 | 3 | client.go |
| [internal/decoyjournal](../../internal/decoyjournal) | 3 | 2 | 816 | 13 | journal.go, migrate.go, verify.go |
| [internal/defenselab](../../internal/defenselab) | 4 | 4 | 1650 | 12 | case_history.go, compare.go, history.go, workspace.go |
| [internal/defensereview](../../internal/defensereview) | 4 | 4 | 1097 | 8 | inbox.go, investigation.go, queue.go, review.go |
| [internal/delivery](../../internal/delivery) | 4 | 7 | 1050 | 26 | agent_outbox.go, limiter.go, outbox.go, sqlite.go |
| [internal/engine](../../internal/engine) | 6 | 12 | 1032 | 22 | discovery.go, engine.go, handoff.go, job.go, restore.go, workflow_object.go |
| [internal/evalcorpus](../../internal/evalcorpus) | 1 | 1 | 552 | 8 | corpus.go |
| [internal/evalscore](../../internal/evalscore) | 1 | 1 | 443 | 6 | score.go |
| [internal/evidence](../../internal/evidence) | 1 | 3 | 245 | 7 | evidence.go |
| [internal/fernet](../../internal/fernet) | 1 | 2 | 109 | 5 | fernet.go |
| [internal/gateway](../../internal/gateway) | 2 | 2 | 745 | 8 | decider.go, envoy.go |
| [internal/gatewayext](../../internal/gatewayext) | 1 | 1 | 241 | 5 | server.go |
| [internal/hivm](../../internal/hivm) | 12 | 5 | 2263 | 18 | case_drive.go, case_handoff.go, case_replay.go, ingest.go, pool.go, pool_host_linux.go, pool_state.go, pool_store_linux.go, pool_unsupported.go, scatter.go, secrets.go, spec.go |
| [internal/httpserver](../../internal/httpserver) | 1 | 1 | 100 | 3 | server.go |
| [internal/insider](../../internal/insider) | 1 | 1 | 294 | 4 | insider.go |
| [internal/investigation](../../internal/investigation) | 3 | 3 | 1083 | 11 | assessment.go, identity.go, investigation.go |
| [internal/job](../../internal/job) | 8 | 2 | 1007 | 4 | definition.go, enterprise.go, enterprise_inventory.go, enterprise_rolling.go, handoff.go, job.go, object.go, sample.go |
| [internal/llm](../../internal/llm) | 2 | 2 | 499 | 5 | advice.go, broker.go |
| [internal/lureproto](../../internal/lureproto) | 5 | 1 | 612 | 3 | ftp.go, mysql.go, redis.go, server.go, smtp.go |
| [internal/model](../../internal/model) | 4 | 4 | 464 | 7 | model.go, queue.go, ssh_lifecycle.go, workflow.go |
| [internal/narrative](../../internal/narrative) | 1 | 1 | 925 | 2 | narrative.go |
| [internal/nodes](../../internal/nodes) | 2 | 5 | 595 | 12 | evidence.go, registry.go |
| [internal/notify](../../internal/notify) | 2 | 2 | 721 | 12 | notify.go, operations_metrics.go |
| [internal/persona](../../internal/persona) | 1 | 1 | 105 | 3 | persona.go |
| [internal/privacy](../../internal/privacy) | 1 | 2 | 146 | 6 | privacy.go |
| [internal/publicai](../../internal/publicai) | 1 | 3 | 618 | 16 | handler.go |
| [internal/restore](../../internal/restore) | 1 | 1 | 105 | 1 | restore.go |
| [internal/risk](../../internal/risk) | 1 | 1 | 59 | 1 | risk.go |
| [internal/scenario](../../internal/scenario) | 9 | 7 | 1129 | 14 | digest.go, enterprise.go, json.go, load.go, plan.go, scenario.go, status.go, workflow.go, world.go |
| [internal/sensor](../../internal/sensor) | 6 | 12 | 2666 | 48 | http.go, job.go, mcp.go, policy_cache.go, runtime.go, ssh_lifecycle.go |
| [internal/siem](../../internal/siem) | 1 | 0 | 209 | 0 | event.go |
| [internal/sqliteutil](../../internal/sqliteutil) | 1 | 1 | 25 | 1 | dsn.go |
| [internal/store](../../internal/store) | 31 | 19 | 7118 | 53 | activity.go, capacity.go, case_advisories.go, case_advisory_reviews.go, case_checkpoints.go, cases.go, checkpoint.go, decoy_publications.go, decoys.go, deployments.go, gateway.go, handoff.go, handoff_revocations.go, ingest.go, insider.go, notification_policy.go, observation_statements.go, operations.go, replica.go, replica_restore.go, risk.go, scenario_workflows.go, siem.go, source_rules.go, ssh_lifecycle.go, store.go, trace.go, workflow.go, workflow_objects.go, workflow_summary.go, write_wait.go |
| [internal/study](../../internal/study) | 9 | 7 | 1874 | 21 | analyst.go, analyst_register.go, benchmark.go, cutover.go, design.go, input.go, normal_risk.go, report.go, site.go |
| [internal/terminal](../../internal/terminal) | 9 | 12 | 4236 | 50 | auth.go, handshake.go, hostkey.go, job.go, pty.go, server.go, session.go, shell.go, text_tools.go |
| [internal/trial](../../internal/trial) | 4 | 2 | 1810 | 19 | backup.go, controller.go, http.go, trial.go |
| [internal/trialreport](../../internal/trialreport) | 1 | 1 | 456 | 1 | report.go |
| [internal/workflow](../../internal/workflow) | 2 | 2 | 456 | 5 | behavior.go, task.go |
| [internal/world](../../internal/world) | 3 | 1 | 490 | 2 | diff.go, inventory.go, workflow.go |
| [pkg/trialclient](../../pkg/trialclient) | 1 | 1 | 505 | 3 | client.go |
| [pkg/trialprotocol](../../pkg/trialprotocol) | 1 | 1 | 558 | 8 | protocol.go |
| [pkg/trialverify](../../pkg/trialverify) | 1 | 1 | 33 | 2 | verify.go |

## 其他源码与运维范围

- `internal/control/web/` 为生产嵌入的静态管理台。旧 `src/sahara/` 与 `tests/` 是 Python 迁移基准。
- `deploy/` 提供 Compose、systemd、Linux 宿主及防火墙模板；`scripts/` 提供构建、来源、备份、验收和发布校验。
- `eval/` 包含模拟场景、研究计划、容量、恢复及历史证据。样例结果必须用其原始构建和环境信息解释。
- `.github/workflows/` 执行 Linux 单元/竞态/部署等检查、专项 Windows 检查与候选包生成。
