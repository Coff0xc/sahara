# 双语调查登记与核验 / Registered analyst review

## 收集前

组织者将候选的完整 40 位提交号、分配表原始字节的 SHA-256 和每种语言的配对目标登记在获批的私有计划中。将摘要写入切换策略的 `analyst_allocation_sha256` 字段。每个候选、每名独立参与者使用新的随机编号。同一人只占用一个语言组的一个席位。核实身份、参加意愿、退出机制和记录留存范围后，按顺序单独提供两个离线文件。隐藏答案、另一种呈现方式和比较假设。请将实名信息、签署记录与去标识化的输入分别保管。

Before enrollment, freeze the full commit ID, the allocation file's exact SHA-256 and the paired target per language in the approved private plan. Pin the digest in the cutover policy under `analyst_allocation_sha256`. Use fresh random references for each candidate. An independent person occupies one slot in one locale. Verify identity and consent in the participant's language, including withdrawal and retention terms. Release each assigned file separately and keep answer keys and hypotheses private. Store identifying details and consent originals separately from the evaluation data.

## 私有文件 / Private inputs

直接使用候选材料包的 `allocation.csv`。不要用电子表格重新保存，行尾变更也会改变摘要。表头和列序如下。

Use the original `allocation.csv` from the organizer packet. Preserve line endings and the exact header.

```csv
commit,locale,slot,participant,first_file,second_file
```

- `commit` is the lower-case 40-character Git SHA. The checker compares every row with the requested build.
- `locale` is `en` or `zh-CN`. Each slot is an integer from 1 to 10000, unique within that locale. Participant references are unique 32-character lower-case hexadecimal strings.
- Files follow the packet convention, such as `en/01-1.html` and `en/01-2.html` for English slot 1. These names are checked as metadata. The checker does not open either HTML file.

组织者另建 `consent.csv`。前四列逐项匹配分配表，每个编号至多一行，后两列只填小写 `true` 或 `false`。第一项表示目前有效的知情同意，第二项表示组织者核实该编号对应一名独立真人且提交来自本人。只有两项均为真且两份答卷也分别确认同意才计入配对。撤回后按获批流程处置原始资料并更新记录。空白登记使用仅含表头的文件。

Keep a separate organizer-managed `consent.csv`. The first four fields match an allocation exactly. Record at most one current decision per participant. The last two fields accept only `true` or `false`. Confirm both current informed consent and the independent human origin of the submissions. On withdrawal follow the approved procedure for original records and update the current decision. A header-only file explicitly records no verified participants.

```csv
commit,locale,slot,participant,consent_recorded,independent_human_verified
```

Each CSV is limited to 4 MiB. Collect the unmodified JSONL downloads privately. Keep scripted rehearsals separate and generate them with `--fixture`. An empty response file is valid for checking coverage before enrollment.

## 执行 / Run

```sh
sha256sum "$PRIVATE_ALLOCATION"
go run ./eval/study analyst-score --build "$CANDIDATE_SHA" \
  --analyst-allocation "$PRIVATE_ALLOCATION" --analyst-consent "$PRIVATE_CONSENT" \
  --responses "$PRIVATE_ANALYST_RESPONSES"
```

正式切换时在既有 `cutover` 命令中同时传入 `--analyst-allocation`、`--analyst-consent` 和 `--analyst-responses`，候选提交号来自切换计划。不要用离线预演报告替代原始答卷。离线文件无法自行证明身份、签署过程或来源。

Pass the same files to `cutover` using `--analyst-allocation`, `--analyst-consent` and `--analyst-responses`. The cutover command obtains the build from the plan. Use the raw responses. The standalone command with only `--responses` remains available for offline rehearsal and does not produce a verified enrollment summary. The organizer must authenticate the original evidence. A matching digest alone cannot establish when enrollment was frozen.

## 读数 / Interpretation

`enrollment.by_locale` 按语言分别报告已分配、缺少登记、拒绝或撤回、独立真人未核实及核验通过的人数。核验通过者再分为零答卷、单份答卷和完整配对。未核实的答卷数与排除的脚本答卷数单列。实际效果仍需依据独立完成配对的误判、用时和查证次数评估。

Within each locale, allocated seats equal missing records plus declined or withdrawn consent, unverified human origin and verified participants. Verified participants comprise those with zero, one and two responses. Only the last group contributes to the comparison. Review exclusions and the actual results separately from the enrollment target. Duplicate or conflicting assignments, incompatible candidate IDs, inconsistent consent inside a human submission, or a scripted submission using an enrolled reference stop scoring. Resolve discrepancies against the private originals before rerunning.
