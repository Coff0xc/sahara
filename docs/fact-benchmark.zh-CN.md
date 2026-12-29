# 合成蜜罐告警的离线研判评测

`sahara fact-benchmark` 默认评测 R9。直接采纳、R3 复核、严格口径的 R4、R5、R6、R7、R8 和 R9 按到达顺序处理同一组合成告警，每一步只能使用已收到的材料。真值由评测程序单独判分。

| 报告字段 | 用途 |
| --- | --- |
| `baseline` | 直接采用首条观察，收到反证后仍沿用原结论。 |
| `previous` | 在本批次上重跑 R3 复核。至少两项独立观察支持且占多数才发布结论。遇到反证时撤回受影响的事实及依赖结论，重新发布原判断需要两个新来源支持。 |
| `r4` | 在同一组输入上重跑 R4，并按终局仍获多数支持的严格口径计分。`paired_r4` 比较候选与本组。 |
| `reference` | 在补证前的原始输入上，按严格口径重跑 R4。`paired_reference` 比较候选与本组，可看从原流程到新流程的总体变化。 |
| `r5` | R5 在相同输入上的结果。`paired_r5` 比较候选与 R5，`cases[i].r5` 保留逐例轨迹。 |
| `r6` | R6 在相同输入上的结果。`paired_r6` 比较候选与 R6，`cases[i].r6` 保留逐例轨迹。 |
| `r7` | R7 修订版在相同输入上的结果。`paired_r7` 比较当前候选与 R7。`cases[i].r7` 和 `cases[i].r7_reliability` 分别保留 R7 逐例判定轨迹和来源评估。 |
| `r8` | R8 最终版在相同输入上的结果。`paired_r8` 是当前候选与 R8 的逐例配对汇总。`cases[i].r8` 和 `cases[i].r8_reliability` 保留 R8 判定轨迹和来源评估。 |
| `review` | 当前版本的候选，默认为 R9。`paired` 以直接采纳为参照，`paired_previous` 以同流 R3 为参照。 |

## 怎样复核 R9

R9 的报告版本为 `synthetic-alert-review-v10`，沿用现有六个合成样本集。以下命令按同一批样本分别生成原流与补证报告，再检查补证报告的版本和输入参数。单独运行 R8 的命令可用于核对新版报告中的 `r8` 对照组。

```text
sahara fact-benchmark --suite original --seed 42 --pairs 48 --output r9-raw.json
sahara fact-benchmark --suite original --seed 42 --pairs 48 --collect --output r9-collected.json
sahara fact-benchmark --verify r9-collected.json --version synthetic-alert-review-v10 --suite original --seed 42 --pairs 48 --collect
sahara fact-benchmark --version synthetic-alert-review-v9 --suite original --seed 42 --pairs 48 --collect --output r8-control.json
```

判断变化时应先区分三个问题。

1. 固定证据比较 R8 和 R9。用 `paired_r8` 查看终局差异。再核对 `recovery.r8` 中双方都曾判错的样本，以及只有一方曾错的样本。用 `calibration.r8` 和 `calibration.review` 核对来源评分。
2. 固定规则比较补证前后。R9 的 `recovery.raw` 和逐例 `raw_metrics` 始终以关闭补证的 R9 作参照。开启补证时，R8 同流对照也会收到已采纳的补证，所以不能用它代替原流对照。
3. 固定证据和规则检查转人工的影响。`quorum.metrics` 和逐例 `quorum` 保留仅关闭人工拦截时的结果。主报告以 `review` 计分，转人工算拒判。错误转拒判不能算纠正，原本能够答对的案例也可能因拦截失去正确判断。

`quorum.improvement_failures`、`quorum.safety_failures`、`quorum.shared_failures` 用来核对关闭拦截后的结果。CLI 的四个联合验收开关仍检查主报告。即使对照组通过，也不能抵消主报告的失败。

### R9 怎样处理共同风险和转人工

R9 沿用 R8 最终版的来源历史评分。给出方向仍要有两份尚未使用、来自不同来源的证据，并且原始票严格过半。分组或历史质量检查没有通过时，满足个案条件的判断只能留在本案。共享派生事实还要求意见一致、没有关联或低一致等风险标记、两名直接见证均可信，并且其后收到至少两份来自其他独立可信来源的补证。

强反证检查依次进行以下判断。

1. 找出与原始多数方向相反的独立可信来源组，至少要有两组。
2. 整体历史用 `max(0, (2 × agreed − history) / (history + 2))` 计算每个来源的净支持。拆组历史将两个计数分别换成 `panel_agreed` 和 `panel_history`。同一组只取其中最大的净支持。
3. 两种历史分别计算。反向只计可信组，各自去掉净支持最强的一组后，剩余反向净支持之和仍须严格高于同向之和。两个比较都成立才转人工。去掉最强组后平票不能触发。

逐例 `joint.flags` 记录共同风险标记。`left` 和 `right` 的信号均为 `signal`。从原始去重票中去掉这两个来源后，`supporting` 是剩余的同向票，`opposing` 是剩余的反向票。反向至少两票且严格领先，还要在完整票中反向严格过半，或满足强反证条件。完整票平票时，既不发布判断，也不标记共同风险。标记随新证据重算。`referred` 表示终局是否转人工，触发时 `reason` 为 `counter_quorum`。时间线中的 `action=refer` 可用于复核中途转人工但终局已变化的样本。

| `report.joint` 字段 | 复核方法 |
| --- | --- |
| `pairs`、`actual` | 按案例累计所有去重来源的无序共现对，包括意见不同的来源。`actual` 是其中两个信号都错误的对数。 |
| `flagged`、`hits` | 共同风险标记对数与其中双方同时出错的对数。可分别用 `hits / flagged` 和 `hits / actual` 看标记命中率及共同错误的检出率。 |
| `ranked`、`ranked_hits` | R8 的排序提示对数及其中同时出错的对数。这里的命中按双方都错计算。`calibration.r8.ranked_matches` 另按同族来源计算。 |
| `referrals`、`referred_wrong`、`referred_correct` | 终局转人工的样本数，以及这些案例的原始严格多数方向与真值不符、相符的例数。评估关闭拦截的实际结果还需看 `quorum`。 |
| `missed`、`r8_missed` | R9 与同流 R8 各自漏掉的异常数。异常样本判为正常或拒判均算漏掉。 |

表中的配对次数和转人工案例数不能相加。没有可用分母时无法计算比例。共同错误只在判分环节按合成真值核对，不能直接作为实时判定依据。

### 怎样读终局可行性

`report.feasibility` 在完成判分后，检查已有四个联合验收开关中的终局必要条件。它不参与各步判断，也不代替验收。额外设置的数值门槛仍由 CLI 单独检查。

- `max_decided` 是终局有至少两份同向独立原件且严格过半的样本数。`max_correct` 是其中多数方向与真值相符的样本数。
- `required_correct` 同时考虑直接采纳和同流严格 R4 的正确数下限，以及同流 R3、补证前严格 R4 各自正确数加一的下限，取最大值。`required_decided` 同理取同流严格 R4 的判定数、同流 R3 的判定数加一、补证前严格 R4 的判定数加一中的最大值。
- `min_fp` 与 `min_fn` 是满足所需判定数时，分别能达到的最少误报数和最少将异常判为正常的例数。若所需判定数不可达，按最大可判数计算。两类下界分别假设可以把剩余的拒判机会优先用于这一类错误，未必能同时达到。
- `min_missed` 是所有能按严格多数识别的异常均被识别后，仍然漏掉的异常数。它包含异常拒判，不能用 `min_fn` 代替。
- `blockers` 列出仅凭终局约束已可判定无法满足的条件。正确数和判定数上限不足时分别记录 `accuracy` 和 `coverage`。误报、异常判为正常、未识别异常的下界超过补证前或同流严格 R4 的相应值时，分别记录 `false_positives`、`false_negatives`、`missed`。清单为空仍需检查纠正率、反证后的引用、提前发布和错误传播等完整过程指标。

## R8 怎样形成判断

R8 保留三个可复现的规则版本。`synthetic-alert-review-v7` 为初版，`synthetic-alert-review-v8` 为第二版，`synthetic-alert-review-v9` 为 R8 最终版。各版在每条回执到达时重算可使用的独立来源和方向。原始统计门槛仍然有效。当前案例不参与自己的历史评分，真值不参与来源权重或判定。

### 初版如何拆分历史参照

- 评估一个来源时，先在历史案例中排除这个来源。把其余去重观察按到达顺序交替分到两个互不重叠的组。只有两组都不平票且方向一致时，这个案例才提供单源参照。
- 计算权重及 Wilson 区间的方法沿用 R7。历史案例再按奇偶分开核对，两个子集都支持相同方向，才允许标记为可信或低一致。
- 评估来源对时，先排除两者，再把其他来源分为两个组。两名来源分别与不同组的多数方向比较，要求两组都有明确方向，无需组间一致。仍用单侧 Fisher 检验和多重比较校正。

初版中，有效的非低一致来源少于两个独立组，或出现两个可信反向组且反方总权重更高时，判定隔离。新结论只领先一票，或只能限于本案时，等待更多证据或封窗。至少三个可信实际见证且包含补证，意见一致且没有相关或低一致来源，才允许共享。

### 第二版如何同时使用两类参照

第二版保留 R7 整体参照的有效比较数 `history` 与相符数 `agreed`。权重取 95% Wilson 区间中点 `(agreed + 1.96² / 2) / (history + 1.96²)`，四舍五入到万分位后以整数记录。拆组后的对应计数为 `panel_history` 和 `panel_agreed`。两种参照的判断都符合相同方向的要求时，才标记可信或低一致。拆组后可比较样本减少，不应把缺少证据当成正面佐证。

两种参照的 Fisher 检验都显著时才合并来源。仅有一种显著时，配对记入逐例 `reliability.warnings`，只影响共享和窄幅领先时的等待，不直接强制合并。两种检验来自有重叠的历史，不能当成两次独立试验。

新结论只领先一票时，发生方向反转、有关联风险或只有反向得到可信支持才暂缓。两个独立来源通过核验即可直接给出个案判断。封窗不增加票数。`limits.settled` 用于观察有多少判定延到窗口末尾，不能充当实际响应耗时。

### R8 最终版如何区分合并、警示与排序

R8 最终版保留整体和拆组两种检验。正式合并仍要求两种检验都显著。一种检验发现的历史警示只阻止传播，不能单独让当前案例转为未知。

- 整体历史相符率为 `(agreed + 1) / (history + 2)`，拆组历史有有效样本时计算 `(panel_agreed + 1) / (panel_history + 2)`。取两者算术平均，再四舍五入到万分位。拆组尚无有效样本时只使用整体相符率。
- `cases[i].reliability.ranked` 列出四来源统计差为正、且彼此都是唯一最强关联候选的来源对。`left`、`right` 为双方，`history` 为有参照的历史数，`excess` 按万分位记录。入选只阻止共享，不计作统计检验确认的关联。
- 原始票严格过半、独立组数及权重均符合要求时，两个独立来源通过核验后即可直接发布或纠正。若只有一个非低一致来源支持，可由一个独立的低一致来源补足本地判定所需的两份证据。前提是没有已合并来源组、没有两组可信反向证据，且原件尚未使用。两个低一致来源不能相互证实。仅限本案的判定等到封窗。两组可信反向证据且反方权重更高时仍须隔离。

### 四来源排序怎样计算

异常记为 +1，正常记为 −1。对来源 `i` 和 `j`，需要两个不同的外部见证 `k` 和 `l`。每个历史案例先对有序外部来源对取平均，使回执多的案例不会获得更大权重。令 `n` 为有效历史案例数，`E` 为这些案例上的平均，计算 `n / (n + 2) × (E[ij] × E[kl] − E[ik] × E[jl])`，其中 `ij` 等表示两个符号的乘积。乘以 10000 后取整。少于两例、结果非正或最强候选并列时不入选。

来源组合变化或共同的现场条件也能使统计差升高。排序用于定位人工复核材料，不能据此推断因果、改变方向或合并投票。

## R8 和 R9 怎样核对纠正与预防

R8 的 `report.recovery` 使用三组参照，R9 再加入同流 R8。`r8`、`r7` 与 `r6` 使用相同的已接收证据，分别回答换用候选规则后有何变化。`raw` 使用关闭补证的当前版本，在规则不变时核对新增材料的影响。每例的 `raw_metrics` 保留候选使用原始输入时的评分。关闭补证时，`raw` 与候选使用相同输入。

| 字段 | 统计范围 |
| --- | --- |
| `wrong`、`corrected` | 参照组曾经判错的样本数，以及其中终局纠正的样本数。这里的 `wrong` 与常规指标中的终局错误数含义不同。 |
| `common`、`common_before`、`common_after` | 双方都曾判错的同一批样本，以及其中参照组、候选分别纠正的例数。用同一个 `common` 作分母。 |
| `prevented`、`prevented_correct` | 参照组曾错、候选从未判错的样本数，以及其中候选终局正确的例数。拒判也可能避免错误，需同时核对正确数。 |
| `new_wrong`、`excluded_corrections` | 只有候选曾错的样本数，以及其中后来纠正的例数。后一项不能算成纠正参照组错误的收益。 |
| `counter_common`、`counter_before`、`counter_after` | 两组的首判均错且分别收到所依赖证据的反证。后两项统计这批样本在两组中各有多少例终局正确。 |
| `terminal_wrong`、`rescued`、`unresolved` | 参照组终局错误数，以及其中候选分别答对和拒判的例数。 |
| `regressed` | 参照组终局答对、候选终局答错的样本数。参照组正确变为拒判不在这一项中，仍影响全样本正确率。 |

`common_before` 与 `common_after` 的差异只描述双方都犯过错误的样本。应同时查看独有错误、终局变化及拒判。若对应分母为零，只能记录样本不足，不能宣称已改善。原有纠正率门槛继续采用各自的全部适用样本。

## R8 和 R9 怎样检查来源权重

`report.calibration.r7` 与 `report.calibration.review` 分别记录 R7 和当前候选的来源评分。R9 另有 `report.calibration.r8` 记录 R8 的评分。每条去重观测的权重除以 10000 后作为预测值。信号与合成真值相符时目标值为 1，否则为 0。`brier` 是预测值与目标值之差的平方在 `assessed` 条观测上的平均数，范围为 0 至 1，越小越好。真值仅在事后评分时使用。

- `trusted` 是标为可信的观测数，`trusted_wrong` 是其中信号错误的观测数。`low` 是低一致观测数，`low_correct` 是其中信号正确的观测数。
- `links` 按疑似相关配对的出现次数计，`joint_wrong` 记录双方信号都错误的次数。同一来源对可在多个案例中重复出现。
- R8 第二版和最终版的 `calibration.review` 另列 `warnings`、`warning_matches` 和 `warning_joint_wrong`，分别表示仅警示的配对次数、警示命中同族次数和警示双方信号都错误的次数。应与实际合并配对分开核对。
- R8 最终版另列 `ranked`、`ranked_matches` 和 `ranked_joint_wrong`，分别统计排序入选、入选并命中同族、入选且同时出错的配对次数。
- 仅当 `known_pairs` 为真时，才能用 `family_pairs` 和 `matched` 核对已知同族共现与实际命中。未提供来源家族信息的报告不能据此判断关联检出效果。计数为零时不要将无分母的比例解释为通过。

评分误差会受到样本难度和错误比例影响。比较时应固定样本集、种子、对数与补证开关。权重误差下降不保证告警误报或拒判下降。上述诊断只用于解释结果，不能抵消任何未通过的门槛。

## R7 如何复核来源质量

R7 先看当前案例去重后的原始票数，再检查支持方向是否同时得到至少两个独立组支持、严格过半的组数和严格过半的权重。交叉核验通过后即时发布。两版都不能凭来源权重把原始少数方改判为多数，也不在封窗时补判。`limits.settled` 为 0，相同输入下的 R6 轨迹仍保留其封窗步骤。

- 初版 `synthetic-alert-review-v5` 遇到历史质量核验不通过就暂缓，时间线标记为 `action=quarantine`。
- 修订版 `synthetic-alert-review-v6` 用于同流 R7 对照。历史核验有异议时，若本例仍有独立多数且反向可信来源不足两个独立组，只给出本案判断，标记为 `action=local`，禁止共享。有两组可信来源反对原始多数，或缺少可用的独立原件支撑时，仍需隔离。个案判断成立也不保证可以共享，共享还要求意见一致，且没有低一致或疑似相关的来源。

### 来源权重和分组

每个案例只使用此前案例的去重历史估计来源质量。当前案例的材料不能用于更新自己的权重，真值标签只参与评测。历史分两路维护。原始输入中的单一来源和来源对只查以往原始输入，即使本批开启补证也不改变。只有涉及留存记录的来源或来源对才使用此前案例的增强历史。

1. 评估一名来源时，先从历史票中排除该来源。其余来源至少两票支持某方向且严格过半，才有可比较的参照。`history` 记录有效比较数，`agreed` 记录相符数。采用 Beta(1, 1) 平滑，相符率为 `(agreed + 1) / (history + 2)`。报告中的 `weight` 以万分之一为单位。
2. 若相符率的 95% Wilson 区间上界仍低于一半，则标为低一致。低一致来源不贡献组权重。修订版中，区间下界严格高于一半才标为 `trusted`。没有足够历史时不能推断可信。该指标只衡量来源与同伴的一致性，无法据此确定真实准确率。
3. 检查两个来源是否相关时，同时排除这两名来源，观察它们与剩余多数方向同时不符的历史。对正相关做单侧 Fisher 精确检验，按批内来源对数用 Bonferroni 方法校正，显著性水平为 0.05。相关标记提示存在共同偏差的可能，无法证明来源之间存在因果关系。
4. 同一相关组内方向一致时只计一次，取组内最大权重。组内意见有分歧时该组不投票。组号使用组内首条事件编号，只在当前案例中解释。

### 如何核对报告

`report.reliability` 中，`assessed` 和 `low` 分别为已评估的独立观测数和低一致观测数。`linked` 统计疑似相关来源对，`quarantined` 统计因质量检查而未给出判断的样本数，`withheld` 统计发生过共享阻止的样本数。观测、来源对、样本与发布次数的计量单位不同。

逐例打开 `cases[i].reliability`。用 `sources` 的 `event_id` 和 `origin` 回到原始事件，检查 `history`、`agreed`、`weight`、`low` 和 `group`。`links` 给出两端 `left`、`right`、可比较历史数 `history` 和共同不符数 `joint`。`left_disagreements`、`right_disagreements` 分别记录两端与参照不一致的次数，`comparisons` 是多重比较校正使用的来源对数。按 `normal_groups` 与 `anomaly_groups` 核对组数，再按 `normal_weight` 与 `anomaly_weight` 核对权重。结合 `quarantined` 和 `withheld` 区分暂缓个案与阻止共享。修订版还以 `limited` 标记仅限本案的结果，报告汇总同名字段给出对应的样本数。

## R6 如何处理分歧和封窗

去重后，每个独立来源一票，原始输入和补证同权。补证子集平票不提供方向，最终按全体独立票计算。任何时点总体平票都必须暂停，原结论不能继续算有效。后续证据恢复对原判断的支持时，恢复显示不计作一次新发布。

若首次发布或改变方向时存在分歧，多数方只领先一票，先进入 `pending`，等下一条独立证据。到达观察窗口末尾仍需作判断时，追加 `event=0`、`action=settle` 的封窗步骤。时间沿用最后一条回执，不增加来源、证据或票数。至少两个未撤回的独立来源支持且总体严格过半，才可给出结论。复核轨迹时，事件编号 0 专指封窗，不能当成额外回执。

延后发布可以减少过早判断，但调查员可能要等到观察窗口结束才得到结果。`limits.settled` 记录封窗判决数。合成轨迹没有计入最后回执到真正关闭窗口所需的现实等待时间，不能从时间戳相等推断封窗没有延迟。

### 多数规则能覆盖多少样本

`limits` 依据终局独立票和保留真值计算这一批在严格多数规则下的上限。`eligible` 是有足够票数且严格过半的样本数，其中多数方向正确的计入 `correct`，多数方向错误的计入 `wrong`。`ties` 和 `single` 分列平票及仅有单一来源的样本。上限覆盖率为 `eligible / pairs`，全样本正确率上限为 `correct / pairs`。`settled` 反映实际决策时点，不是额外可覆盖样本。

既有六批的原始输入与补证输入中，同流严格 R4 已达到上述上限。四批原始输入的正确数上限还低于首条采纳基线。在这些批次中，只改变发布时间无法让严格多数策略赶上首条采纳的终局正确数。请结合发布错误、纠正及等待成本解释差异，并保留净增益门槛的真实失败结果。

## R5 在什么情况下可以给出判断

R5 要求至少两个独立来源支持且在总体中严格过半。收到补充证据后，支持同一判断的记录还必须在已收到的补证中严格过半。即使总体支持票更多，补证内部平票或反对者占多数也要暂缓，终局仍未满足条件时计为未知。拒判留在全样本正确率的分母中。

发生异议后，只有重新满足上述条件才能恢复显示原判断，存在异议的事实不会继续传播。发布可供其他判断使用的派生事实还要求第三个独立来源、已获得补证，且全程没有分歧。关闭补证时，应结合结论发布数、终局错误数和拒判数解读派生数量。

同一采集来源可能通过多个通道转发，不同来源也可能共用同一通道。来源和证据标识用于去重，不能证明两条观测的误差在统计上独立。复核页分开显示绑定的终局判断和历史依赖状态。恢复显示不会再发布一条结论，原先收到反证的依赖仍保留争议记录。

## 如何区分补证收益与策略收益

`--collect` 默认关闭。启用后，只从本地合成环境取得补充材料。每例可用于判定的材料对所有同流策略保持一致。比较 `review` 与 `r4`，可在相同证据下核对策略差异。比较 `r4` 与 `reference`，可在相同 R4 规则下核对补证前后变化。关闭补证时，两组 R4 的输入及严格评分一致。

既有五批评测的备用材料在生成合成场景时预设，分别模拟访问日志 `access_log`、策略记录 `policy_log`、应用日志 `app_journal` 和客户端回执 `client_receipt`。每类独立模拟 1/8 漏收、1/8 读错、1/8 重投，另有 1/16 的整批备用材料缺失情形。这些是模拟参数，不能解释为生产故障概率。所有材料均为合成数据，未从历史站点恢复。新未见集的原始输入与留存材料由独立生成器同时预分配并冻结。

`collection.requested` 和 `unavailable` 按请求补证的样本数和无可用补证的样本数计，`admitted` 和 `rejected` 按记录条数计。`conflicts` 统计采用的补证内部有分歧的样本。`agreed` 和 `opposed` 只在原始严格 R4 有明确判断且补证内部一致时统计，分别表示佐证或反对原方向。以上各项不能相加作为总样本数。`original_sha256` 和 `reserve_sha256` 用于核对原始输入和备用材料。它们不证明材料来自外部真实环境。

逐例查看 `cases[i].collection`。`original_count` 标记原始事件数，`reason` 和 `resolution` 说明补证原因及结果。`checks` 记录来源、渠道、凭据摘要、观测时间、到达时间、信号及检查结果。只有 `status` 为 `accepted` 的记录进入同流输入，并可按 `event_id` 在同例事件和时间线中找到。相同来源、重复证据、时间过早和无效记录不增加票数。`reference_verdict` 是同一例在补证前的严格 R4 终局判断。

## 怎样复核 R4 的分歧处理

个案结论和可复用的派生事实分别处理。

- 个案首次发布或改变方向需要至少两份独立原件支持，且支持数严格过半。反向票数过半时撤回原判断。已撤回的判断若要再次同向发布，还需要两份新的独立证据。
- 可复用的派生事实要求第三个独立来源佐证，且没有任何异议。一旦出现异议，立即撤回下游派生，阻断传播。存在分歧但仍满足个案发布条件时，只依据独立原件作本案判断。

监测时并列查看错误结论发布数 `wrong_conclusions` 和错误派生事实数 `propagated`，同时列出结论发布总数 `conclusions`、终局错误数 `wrong` 与拒判数 `abstained`。减少派生发布可能降低错误传播，但个案判断仍可能出错。

在 R4 历史轨迹中，反方尚未过半时，已经发布的判断可以保留。平票保留不会新增结论。时间线中 `held_tie` 标记保留历史判断的平票步骤。若终局仍如此，该样本需要人工复核。报告中的 `ties.held` 统计这类终局样本，其中正确数为 `ties.correct`，错误数为 `ties.wrong`。三项只统计 R4 归档的 `review` 组，不能将多个中间步骤重复计入。

R4 归档中的常规覆盖率和正确数沿用终局判断。若只接受终局仍有足够支持的结果，可把这类保留样本全部视为拒判，另算一组严格指标。

- 严格覆盖率为 `(review.cases - review.abstained - ties.held) / review.cases`。
- 严格正确数为 `review.correct - ties.correct`，严格全样本正确率再除以 `review.cases`。
- 严格错误数为 `review.wrong - ties.wrong`，严格拒判数为 `review.abstained + ties.held`。

两种口径都保留全部样本作为分母。`current_majority.metrics` 按终局实际票数复核每例。若原判断不足两票或未严格过半，则终局按未知计分。历史错误及其证据保留，终局失去支持的纠正只在常规口径中计入。严格口径下，相对直接采纳和 R3 的配对结果分别见 `current_majority.paired` 与 `current_majority.paired_previous`。两种评分复用同一批轨迹。

## 生成报告

```text
sahara fact-benchmark --help
sahara fact-benchmark --suite original --seed 42 --pairs 48 --output review-42.json
sahara fact-benchmark --suite original --seed 42 --pairs 48 --collect --output collected-42.json
sahara fact-benchmark --version synthetic-alert-review-v2 --suite original --seed 42 --pairs 48 --output r4-42.json
sahara fact-benchmark --suite holdout --seed 198211458 --pairs 200 --output holdout-198211458.json
sahara fact-benchmark --version synthetic-alert-review-v3 --suite unseen --seed 2050051453 --pairs 200 --collect --output unseen-2050051453.json
```

种子取 1 至 2147483647，默认 42。配对数量取 12 至 200，默认 48。`--suite` 默认 `original`，也可选择 `holdout`、`unseen`、`blind`、`audit` 和 `field`。`holdout` 已用于 R4 的留出评测，在 R5 中用于回归检查。示例采用 R4 预登记的种子 198211458 和 200 对样本。`unseen` 是 R5 的未见集，在 R6 中用于回归。`blind` 是 R6 的盲测集，在 R7 中用于回归。`audit` 是 R7 的独立审计集，在 R8 中用于回归。`field` 是 R8 的合成评测集，R9 沿用该样本集。所有样本集均不读取真实现场数据。应先固定候选策略、比较条件和输入规模，再评估未见集。各份报告分别判读，避免从多个种子或样本集中只挑表现较好的结果。

原始集 `original` 包含正常及异常对照、同源重复、迟到反证、乱序、证据缺失或矛盾。前 14 对为固定核心，输入证据不随种子变化。选择至少 14 对可覆盖全部模板，从第 15 对开始使用所选种子生成扰动。第 13、14 对分别为 `handoff_read` 和 `handoff_denied`。两题在授权合成环境中回放 HTTP 到 SSH 的任务交接，依次执行 `workflow.Build`、`risk.Assess` 与 `casework.Evaluate`。案件规则缺少依据时不投票。另一份合成 MCP 业务回执提供独立观察，重复转发入口提示不能再次计票。

在原始集中，`scenario` 标明模板，`variant` 标明本次输入的变化。`fixed` 为固定核心，`missing` 为漏收，`delayed` 为延迟并调整到达顺序，`noise` 为额外错误来源，`duplicate` 为重复到达。扰动样本与核心模板相关，不支持独立样本的统计推断。

标准输出是与管理台一致的 JSON。`--output` 额外保存同样的内容到新文件，不覆盖已有报告。Windows PowerShell 用户可用此选项保留原始 UTF-8 编码。预先建立输出目录。

- `report_sha256` 是对 Go `json.Marshal(report)` 结果计算的 SHA-256，使用小写十六进制。它不包含外层封装、缩进或文件末尾的换行。
- `report` 包含版本、样本集、种子、配对数量、补证开关、各组指标及逐例 `cases`。`report.version` 默认为 R9 的 `synthetic-alert-review-v10`。
- 查看单例时，先核对 `events` 中观测时间、到达时间、来源与证据标识，再看同流各组的 `timeline`、`trace.steps` 和终局 `verdict`。跨通道重投不会生成第二份独立证据。实际回执和步骤序号从 1 开始，封窗的 `event` 另用 0。
- 每份配对统计中的 `gained` 为相应参照组未答对而候选答对的例数，`lost` 为相反方向。`wrong_to_unknown` 单独计数。`mean_correction_ms` 只统计最终纠正样本，从首次错误计到最终稳定正确。这里的毫秒值来自合成事件时间，不能代表模型延迟、机器运行耗时或真人调查时长。

## 首判冻结与反证纠正

每组分别统计首次明确判定。如果停在首次判定，`first_correct` 是正确数，`first_wrong` 是错误数，`no_decision` 是始终未判数，三者之和等于配对数量。首次判定只看 `supervisor` 发布的结论，初步事实不计入。比较 `first_correct / pairs` 与 `correct / pairs`，可以看到同组从首判到终局的正确率变化。首判冻结复用同一条轨迹，不会另起一次试验。

`wrong_with_counter` 只计首判错误且之后针对这次判定的依赖链收到反证的样本，多次反证只算一例。`counter_corrected` 为其中终局正确的样本数。撤回后仍为未知的样本保留在分母中。其他分支的反证不计入机会数。这个比例描述收到反证后的结果，不足以说明反证造成了纠正。

以历史 R3 报告为例，`synthetic-alert-review-v1` 使用默认种子 42 和 48 对原始样本时，R3 复核组首判正确 21 例、错误 13 例，另有 14 例从未判定。首判错误者中，7 例收到相关反证，其中 6 例终局正确。若看所有曾经判错的样本，纠正率为 6/14。复核组终局正确数仍是 21 例，另有 8 例错误、19 例拒判。与基线相比，复核答对了基线未答对的 13 例，同时失去基线答对的 14 例。只看 6/7 会遗漏这一损失。

## 复验与独立固定输入

```text
sahara fact-benchmark --verify review-42.json
sahara fact-benchmark --verify collected-42.json --collect
sahara fact-benchmark --verify r4-42.json --version synthetic-alert-review-v2
sahara fact-benchmark --verify review-42.json --suite original --seed 42 --pairs 48
sahara fact-benchmark --verify holdout-198211458.json --suite holdout --seed 198211458 --pairs 200
```

复验仅接受不超过 64 MiB 的普通 UTF-8 JSON 文件。程序读取报告版本、样本集、种子和配对数量，按对应版本重新执行，比较摘要及完整报告。允许空白和对象键顺序变化。拒绝重复键、尾随内容、额外字段、字段缺失和结果改写。请保留原始数值表示和数组顺序。复验失败时不输出合格报告。

生成和复验都可使用 `--expect-sha256 HEX`，输入从独立记录取得的 64 位摘要。复验时显式给出的版本、样本集、种子及配对数也必须与文件一致。复验自动沿用报告中的补证开关。额外指定 `--collect` 会要求原报告已启用补证。仅有文件内的自带摘要无法防止整份报告被替换为另一份合法输入的结果。摘要核对不能证明签发者身份。

历史报告按原版本完整重算，保留原始字段顺序、摘要和门槛含义。不会把存档改写为新版报告。

- R3 的 `synthetic-alert-review-v1` 没有 `suite` 字段，按 `original` 原样重算。`review` 表示 R3 复核，`paired` 比较 R3 与直接采纳。
- R4 的 `synthetic-alert-review-v2` 只允许 `original` 和 `holdout`。`review` 表示 R4，`previous` 表示 R3，同时保留 `current_majority` 严格复核结果。
- R5 的 `synthetic-alert-review-v3` 支持 `original`、`holdout`、`unseen`。`review` 是 R5 的原始判定，报告不含 R6 同流对照。早期版本均不能使用 `--suite blind`。
- R6 的 `synthetic-alert-review-v4` 还支持 `blind`，`review` 为 R6 判定。R6 和更早版本不能使用 `--suite audit`。
- R7 初版与修订版均支持 `audit`。用 `--version synthetic-alert-review-v5` 可生成初版，`--version synthetic-alert-review-v6` 可固定修订版。未给出版本的 `--verify` 自动沿用存档版本。
- R8 的三版都支持 `--suite field`。按 `--version synthetic-alert-review-v7`、`--version synthetic-alert-review-v8` 或 `--version synthetic-alert-review-v9` 选择确切规则。R7 及更早版本不接受该样本集。
- R9 使用 `--version synthetic-alert-review-v10`，可使用 R8 已有的六个样本集。R8 及更早的归档不补写 R9 的同流对照和诊断字段。
- R3 和 R4 都不含补证。用 `--collect` 或 `--suite unseen` 复验这些报告会失败。报告版本未知或与所选参数不一致时同样拒绝。

## 在管理台核对单条轨迹

“蜜罐告警黑板评测”可以下载完整报告，也可以把一组轨迹送入事实复核。离线 CLI 与管理台使用相同的 `report_sha256`。完整评测报告可交给 `--verify`，单条轨迹需按事实复核接口处理。

对 `POST /api/v1/ai-trials/fact-review`，在所选 `trace` 对象内部与 `source`、`steps` 同级可选附上 `benchmark`。以下代码在本地从已核对的完整报告 `envelope` 中取出新版原始集第 13 对的候选组输入。变量 `payload` 只是请求内容，不会发送网络请求。

```js
const {report, report_sha256} = envelope
const sample = report.cases.find(c => c.id === 13)
const arm = "review"
const payload = {
  ...sample[arm].trace,
  benchmark: {
    version: report.version,
    suite: report.suite,
    collect: report.collect,
    seed: report.seed,
    pairs: report.pairs,
    case_id: sample.id,
    arm,
    report_sha256
  }
}
```

`case_id` 从 1 开始。R5 及以后版本的来源要同时给出 `version`、`suite` 和布尔值 `collect`，即使没有补证也要明确填 `false`。`arm` 可取 `baseline`、`previous`、`r4` 或 `review`，R6 还可选 `r5`，R7 进一步支持 `r6`，R8 可选 `r7`，R9 还可选 `r8`。R4 省略 `collect`，不提供 `r4` 组。R3 历史来源省略 `version` 和 `suite`，`arm` 为 `baseline` 或 `review`。带有来源信息时，服务端重跑对应批次，核对摘要、样本编号、组别和每步的类型、依赖、目标及证据标识。与声明来源不一致的步骤会被拒绝。完全相同的轨迹无法据此区分来源。来源绑定只说明合成轨迹可复现，不能代替外部签名或独立授权。

## CI 质量门槛

下面是一组偏严格的演示参数，默认样本可能触发多项失败。实际门槛应按本项目认可的样本与容忍范围事先设定。已有 JSON 也可把同一组门槛附在 `--verify FILE` 后。所有启用项必须同时满足，以下数值门槛等于边界算通过。若 `lost` 大于 `gained`，即使明确错误减少，`--min-net-gain 0` 也会失败。

```text
sahara fact-benchmark --seed 42 --pairs 48 --min-accuracy 0.60 --min-coverage 0.70 --min-net-gain 0 --max-false-positive-rate 0.10 --max-missed-rate 0.40 --max-reused-after-conflict 0
```

| 选项 | `review` 组计算方式 |
| --- | --- |
| `--min-accuracy` | 终局正确数除以全部配对数。拒判保留在分母中。 |
| `--min-coverage` | 终局给出明确判断的样本数除以全部配对数。 |
| `--min-net-gain` | `(paired.gained - paired.lost) / pairs`，始终以直接采纳为参照。错误变为拒判不会产生净增益。 |
| `--min-correction-rate` | 曾给出错误结论且最终纠正的样本数除以曾给出错误结论的样本数。 |
| `--min-counter-correction-rate` | `counter_corrected / wrong_with_counter`。仅计算首判错误且收到相关反证的样本。 |
| `--max-false-positive-rate` | 终局误报数除以真值正常的样本数。建议与覆盖率及漏识别率一起使用。 |
| `--max-missed-rate` | 真值异常中终局没有识别为异常的比例，包括误判为正常及拒判。 |
| `--max-wrong-fact-rate` | 错误事实发布数除以事实发布数。 |
| `--max-premature-rate` | 证据未达独立性要求时提前发布的明确结论数除以结论发布数。 |
| `--max-propagated` | 错误派生事实数上限。 |
| `--max-reused-after-conflict` | 反证出现后仍依赖冲突事实的结论数上限。 |

前九项使用 0 至 1 之间的比例，最后两项使用非负整数。总次数随样本规模变化，比较构建时应固定输入。任何已启用比例的分母为零，或全部样本拒判时，门槛检查失败。无门槛时只生成或核对报告。质量未达标返回非零退出码，同时保留完整报告供定位。请同时检查退出码与报告内容。

### 检验候选相对 R3 的改善

```text
sahara fact-benchmark --verify review-42.json --suite original --require-improvement
sahara fact-benchmark --verify holdout-198211458.json --suite holdout --seed 198211458 --pairs 200 --require-improvement
```

`--require-improvement` 无需参数，生成和复验均可使用。每条命令只检验所选的一批，分别检查退出码。候选在同一批输入上须同时满足以下条件。

- 覆盖率和全样本正确率均严格高于 R3。拒判计入全部样本。
- 曾错纠正率和首错后有反证的纠正率均不低于 R3，至少一项严格提高。两组的两项分母都须大于零。
- 错误派生事实数不高于 R3，提前发布和反证后复用次数均为零。
- 相对直接采纳的正确数净增益不为负。

该选项可与上述数值门槛叠加。R3 归档缺少候选与 R3 的同批对照，无法通过这项检查。请同时查看两组的原始分子、分母和逐例差异。两组出现错误或收到反证的样本集合可能不同。

### 要求终局仍有多数支持

```text
sahara fact-benchmark --verify review-42.json --require-current-majority
sahara fact-benchmark --verify holdout-198211458.json --suite holdout --seed 198211458 --pairs 200 --require-current-majority --require-improvement
```

`--require-current-majority` 适用于 R4 及后续报告，不带参数。单独启用时，要求严格口径相对直接采纳的正确数净增益不为负。与任何数值门槛、`--require-improvement`、`--require-safety` 或 `--require-shared` 一起启用时，常规和严格两种口径必须分别通过所选门槛。对真值异常的样本，平票后按未知处理也计入严格漏识别率。R5 及以后版本已将严格口径作为主评分，`current_majority.metrics` 与 `review` 应一致。

报告中的 `improvement_failures` 和 `current_majority.improvement_failures` 分别列出两种口径未满足的改善条件。空数组表示对应口径已满足改善条件。其他自选门槛的失败原因见标准错误输出。开启检查不会改变报告或摘要。R3 归档缺少重算所需的候选组，指定这个选项时门槛失败，仍保留通过复验的旧报告。

### 检查 R5 及以后版本的误判与退化

```text
sahara fact-benchmark --verify unseen-2050051453.json --suite unseen --seed 2050051453 --pairs 200 --collect --require-safety --require-improvement --require-current-majority
```

`--require-safety` 从 R5 开始提供独立检查。上面的组合同时要求通过相对同流 R3 的改善条件及原有严格门槛。任一启用项失败，退出码都为非零。`safety_failures` 列出下面未满足的条件。

| 失败标记 | 通过条件 |
| --- | --- |
| `accuracy`、`coverage` | 相比补证前严格 R4，全样本正确率与覆盖率都严格提高。 |
| `wrong`、`false_positives`、`false_negatives`、`missed` | 相比补证前严格 R4，终局错误、误报、将异常判成正常、未识别异常的例数分别不增加。未识别异常包括拒判。 |
| `shared_wrong` | 终局错误数不高于使用相同输入的严格 R4。 |
| `tie` | 不将保留的平票判断作为有效结果。 |
| `correction_rate`、`counter_correction_rate`、`correction_gain` | 两种纠正率都不低于补证前严格 R4，至少一项严格提高。任何相应分母为零均不通过。 |
| `propagated` | 错误派生数不高于补证前严格 R4。 |
| `premature`、`reused_after_conflict` | 提前发布及反证后复用的次数均为零。 |

检查失败时请同时查看 `wrong_conclusions`、`propagated` 和 `wrong`。三者分别按结论发布、派生事实发布和样本终局计数。R3 或 R4 归档缺少所需对照组，启用 `--require-safety` 时不通过。

### 检查 R6 及以后版本在相同输入上是否退步

```text
sahara fact-benchmark --verify collected-42.json --collect --require-shared --require-safety --require-improvement --require-current-majority
```

`--require-shared` 检查候选与同流严格 R4，结果写入 `shared_failures`。R9 用 `paired_r8`、R8 用 `paired_r7` 查看相对上一版的变化，门槛参照组仍为 `r4`。来源质量指标不会替代已有检查。以下条件必须同时满足。

- 全样本正确率、覆盖率、曾错纠正率和首错后有反证的纠正率均不下降。无有效分母时不能确认通过。
- 终局错误、误报、误判为正常、未识别异常和错误派生数分别不增加。异常样本的拒判仍算未识别。
- 不得提前发布，不得在反证后继续复用，不得把平票判作有效结果。

R3 至 R5 归档缺少此项对照，启用时检查不通过。仅选这一项不要求相对原始输入改善，不能代替 `--require-safety` 或 `--require-improvement`。上面的命令让所有检查同时生效。即便门槛未通过，仍会输出完整报告。

## R8 首轮评测与修订缘由

```text
sahara fact-benchmark --version synthetic-alert-review-v7 --suite field --seed 1450202586 --pairs 200 --output field-v7-raw.json
sahara fact-benchmark --version synthetic-alert-review-v7 --suite field --seed 1450202586 --pairs 200 --collect --output field-v7-collected.json
sahara fact-benchmark --verify field-v7-collected.json --require-improvement --require-safety --require-shared --require-current-majority
```

首轮初版不补证时正确 138 例、错误 31 例、拒判 31 例。开启补证后正确 165 例、错误 20 例、拒判 15 例。相同补证下，R7 正确 161 例、错误 20 例、拒判 19 例。

- 33 例在 R7 和初版 R8 中都曾判错。R7 最终纠正 5 例，初版 R8 纠正 6 例。另有 13 例只有 R7 曾判错，其中初版 R8 最终答对 9 例。两组的所有曾错样本不同，各自的纠正率分别为 14/46 和 6/33。不能只用共同曾错组多纠正 1 例来推断总体改善。
- 1,297 条独立观测中，R7 的 Brier 评分为 0.194765，初版 R8 为 0.195794。673 次已知同族共现中，R7 的 67 次关联标记有 28 次命中同族，初版 R8 没有识别出关联。没有标记时无法估计标记的命中比例。共同来源也不必然意味着信号出错。
- 两种模式均未通过全部门槛。补证后安全检查通过，改善与同流检查都未达到纠正率要求。首轮结果用于修订后的回归，不能替代另一批独立抽样。

首轮原始报告摘要为 `3d5aa9460ab3f717641541e1e8fec9cb4b7bc2949b9ac7241960b33822543edd`，补证报告摘要为 `39698a746a838662bd27efffefce1c918f9ff42839649c6b29867ff4349b6ddb`。

## R8 第二轮独立复核

```text
sahara fact-benchmark --version synthetic-alert-review-v8 --suite field --seed 1664318056 --pairs 200 --output field-v8-raw.json
sahara fact-benchmark --version synthetic-alert-review-v8 --suite field --seed 1664318056 --pairs 200 --collect --output field-v8-collected.json
sahara fact-benchmark --verify field-v8-collected.json --require-improvement --require-safety --require-shared --require-current-majority
```

第二轮初次复核使用第二版。不开启补证时，正确 151 例、错误 25 例、拒判 24 例，改善检查和安全检查未通过。开启补证后正确 164 例、错误 24 例、拒判 12 例，四项组合门槛通过。R7 在相同补证下正确 161 例、错误 24 例、拒判 15 例。

- 相对同流 R7，有 41 例双方都曾判错，R7 最终纠正 10 例，R8 第二版纠正 12 例。双方首错且收到相关反证的 34 例中，分别纠正 10 例和 12 例。相对同流 R6，双方曾错的 34 例中各纠正 6 例。只有 R8 第二版曾错的 7 例中，6 例后来纠正，这 6 例不能算成纠正 R6 的错误。
- 相对同一版本不补证的 25 个终局错误，补证后有 5 例答对，2 例转为拒判。另有 3 个原本正确的案例转为错误。改善不均衡，需查看逐例配对。
- 补证后共评估 1,312 条独立观测。Brier 评分从同流 R7 的 0.186217 变为 0.186804，误差略高。704 次同族共现中没有配对同时通过两项检验。155 次单项警示中有 3 次同族命中，10 次双方当例都错。通过四项门槛并不代表来源权重或同族识别效果有所改善。

第二轮原始报告摘要为 `7086d44ccb478c7650c49a72bd74d86b3101810fcf25dc9ef6aadd89fa5d3bb2`，补证报告摘要为 `01667690c793500bbf715cdf3b35dbf936dc45887cbe917510956fbb431f6c08`。

## R8 最终版三批独立复核

在 v9 规则固定后，三批各取 200 例，分别核对原流和补证。下列命令复核第一批。另两批只需替换种子和输出文件名。归档中的 `wave`、`replica` 分别对应前两轮，`field`、`field-b`、`field-c` 依次对应下表三批。五批都使用 `--suite field`。

```text
sahara fact-benchmark --version synthetic-alert-review-v9 --suite field --seed 636013717 --pairs 200 --output field-v9-raw.json
sahara fact-benchmark --version synthetic-alert-review-v9 --suite field --seed 636013717 --pairs 200 --collect --output field-v9-collected.json
sahara fact-benchmark --verify field-v9-raw.json --require-improvement --require-safety --require-shared --require-current-majority
sahara fact-benchmark --verify field-v9-collected.json --require-improvement --require-safety --require-shared --require-current-majority
```

第一批的原流摘要为 `fc42141bd54adb5c01665c062472a8954d34f8682c56c6eab32429f96a029554`，留存池摘要为 `4fd76987c49e3f4e2cd82833448a1d7c0650340d7913ef5aba3992341953ce4f`。两项均为输入摘要，`--expect-sha256` 使用整份报告的摘要。

| 种子 | 输入 | 同流 R7 正确 / 错误 / 拒判 | v9 正确 / 错误 / 拒判 | 共同曾错数 | 其中纠正 R7 → v9 | Brier R7 → v9 | 四项联合验收 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 636013717 | 原流 | 134 / 31 / 35 | 134 / 31 / 35 | 43 | 2 → 2 | 0.21206 → 0.21386 | 未过 |
| 636013717 | 补证 | 151 / 29 / 20 | 155 / 29 / 16 | 53 | 12 → 14 | 0.20789 → 0.20777 | 通过 |
| 1557285463 | 原流 | 136 / 25 / 39 | 136 / 25 / 39 | 39 | 3 → 3 | 0.20835 → 0.20271 | 未过 |
| 1557285463 | 补证 | 154 / 22 / 24 | 160 / 22 / 18 | 46 | 14 → 17 | 0.19966 → 0.19581 | 通过 |
| 1761699363 | 原流 | 141 / 29 / 30 | 141 / 29 / 30 | 41 | 3 → 3 | 0.19984 → 0.19983 | 未过 |
| 1761699363 | 补证 | 151 / 22 / 27 | 156 / 22 / 22 | 48 | 15 → 15 | 0.19761 → 0.19709 | 通过 |

三批原流的 `--require-safety` 均未通过 `accuracy`、`coverage`、`correction_gain`。`--require-improvement` 在前两批未通过 `net_gain`，第三批未通过 `correction_rate`、`counter_correction_rate`、`correction_gain`。同流严格 R4 的 `--require-shared` 在六份报告中均通过。六份报告均无封窗补判。三批补证相对同流 R7 共少拒判 15 例，终局错误数不变，第三批共同曾错组的纠正数也不变。

补证分别采纳 532、554、537 条记录。与各自关闭补证的 v9 相比，原本终局错误、补证后答对的分别为 4、6、6 例，原本答对、补证后答错的分别为 4、1、1 例。补证另引入 10、7、7 例原来从未判错、现在曾判错的案例。不能把补证带来的全部变化归给来源评分。

三批补证中，正式关联分别命中已知同族 0/0、0/0、0/4 次，前两批没有可用于估算命中率的正式关联。排序提示中同族命中分别为 132/326、131/248、124/340。可信观测仍有 232/836、169/757、239/875 条错误。来源校准和配对提示仍需独立核实，不能将这些合成结果外推为真实站点的准确率。

## R7 初版审计与修订缘由

```text
sahara fact-benchmark --version synthetic-alert-review-v5 --suite audit --seed 2061012426 --pairs 200 --output audit-v5-raw.json
sahara fact-benchmark --version synthetic-alert-review-v5 --suite audit --seed 2061012426 --pairs 200 --collect --output audit-v5-collected.json
sahara fact-benchmark --verify audit-v5-collected.json --require-improvement --require-safety --require-shared --require-current-majority
```

初版在首轮审计集的 200 例中，不补证时答对 141 例、答错 26 例、拒判 33 例，终局逐例与同流 R6 相同。补证后答对 154 例、答错 23 例、拒判 23 例。与同样补证的 R6 相比，初版把 10 例改为未知，其中 9 例原本正确、1 例原本错误。初版权衡的主要代价是少答对了 9 例，只少错 1 例。

补证后共评估 1,310 条独立观察，没有标记为低一致的观察，累计记录 76 次疑似相关来源配对，10 例因质量检查而暂缓，15 例阻止了共享。同一来源对在不同案例中可能重复出现。与同流 R6 相比，错误结论发布数从 36 次升到 52 次，错误派生数均为 4。终局错误减少不代表中途发布的错误也减少。

初版两种模式均未通过联合检查。无补证时，同流检查通过，改善检查中两项纠正率均低于 R3，净增益为负，安全检查也没有观察到正确率、覆盖率和纠正率的严格增益。补证后，曾错纠正率低于 R3，误报比补证前严格 R4 多 1 例。与同流严格 R4 相比，正确率、覆盖率及两项纠正率下降，未识别异常增加。

首轮报告摘要如下。修订后的重放用于回归，不能再把这批案例称为对修订版的独立首测。

- 不补证为 `4d061fe3b34392a5420e6942a38068e7bcdead5346843215e5095b560f0b9dad`。
- 补证为 `7326c33977b829fa4d735565409d0f1889df1a31601f6c9be6a0483acfd400a1`。

## R7 修订版复验结果

```text
sahara fact-benchmark --version synthetic-alert-review-v6 --suite audit --seed 404069623 --pairs 200 --output audit-v6-raw.json
sahara fact-benchmark --version synthetic-alert-review-v6 --suite audit --seed 404069623 --pairs 200 --collect --output audit-v6-collected.json
sahara fact-benchmark --verify audit-v6-collected.json --suite audit --seed 404069623 --pairs 200 --collect --require-improvement --require-safety --require-shared --require-current-majority
```

先按初版的审计种子 2061012426 重跑修订版，检查变更对同一批样本的影响。补证后，正确数从 154 增至 160，错误数从 23 增至 24，拒判数从 23 降至 16。修订版把 8 例限制在本案，另有 3 例因质量检查暂缓。

第二轮在规则冻结后使用新的种子 404069623。两份报告均能按摘要完整重算，第三条命令因未达到全部质量门槛而退出 1。原始输入与备用材料摘要已分别核对。新种子可以检验同一合成生成器上的另一次抽样，不能证明在其他来源分布上也有相同效果。

| 第二轮 200 例 | 正确 | 错误 | 拒判 | 误报 | 异常判正常 | 错误结论发布 | 错误派生 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| R7 不补证 | 140 | 33 | 27 | 14 | 19 | 45 | 0 |
| R7 补证 | 165 | 25 | 10 | 15 | 10 | 51 | 3 |
| 同流 R6 不补证 | 140 | 33 | 27 | 14 | 19 | 37 | 0 |
| 同流 R6 补证 | 165 | 26 | 9 | 15 | 11 | 40 | 3 |

- 补证后，R7 比自己不补证时多答对 25 例，错误减少 8 例，但误报从 14 例升至 15 例，未通过 `--require-safety`。相对同流 R3 的 `--require-improvement` 通过。
- 与同流 R6 比，R7 将 1 例错误改为未知，正确数没有增加，错误结论发布反而多了 11 次。相对同流严格 R4，覆盖率从 95.5% 降至 95%，未通过 `--require-shared`。
- 第二轮补证采用 573 条、拒收 291 条，1 例没有可用补证。共评估 1,347 条独立观察，没有出现低一致标记，记录 39 次疑似相关配对。3 例限制在本案、1 例因质量检查暂缓、3 例曾被阻止共享。不同标记可能重叠。

### 来源一致性的局限

多个来源若长期重复相同偏差，彼此一致也可能共同出错。少数来源若更早发现变化，则可能因与多数不符被降权。留一和成对排除降低了来源给自己作证的可能，无法排除其他来源也受同一偏差影响。低一致和相关标记只能用于定位复核材料。应并列查看曾经发布的错误、终局错误、未识别异常、拒判和共享范围，避免只按错误总数评价策略。

第二轮整份报告的 `report_sha256` 可用于 `--expect-sha256`。

- 不补证为 `7bfb09fd25df6abeb8b552012126a39e33a2a7468db35eae1de82956ba786127`。
- 补证为 `b1d41d0a840247576d241061598e5be6782d26821efcf882282400392d253e3e`。

### R7 组合门槛逐批记录

同时启用 `--require-improvement`、`--require-safety`、`--require-shared` 和 `--require-current-majority`。初版 16 份和修订版 18 份均未同时通过全部门槛。以下三列分别列出改善、安全和同流检查中未达到要求的指标。严格口径复核同样三项，结果与主评分一致。表中“纠正增益”指两种纠正率至少一项严格提高。未开启补证和开启补证的结果分行列出。同一种子下不同规模或策略的报告不可当作独立样本相加。

#### 初版 synthetic-alert-review-v5

| 样本集、种子、例数 | 补证 | 正确 / 错误 / 拒判 | 改善检查 | 安全检查 | 同流检查 |
| --- | --- | --- | --- | --- | --- |
| original 42，48 | 关 | 22 / 7 / 19 | 覆盖率、曾错纠正率 | 正确率、覆盖率、曾错纠正率 | 正确率、覆盖率、曾错纠正率 |
| original 42，48 | 开 | 41 / 2 / 5 | 曾错纠正率、反证纠正率、纠正增益 | 反证纠正率 | 正确率、覆盖率、曾错纠正率、反证纠正率 |
| original 42，200 | 关 | 35 / 12 / 153 | 正确率、覆盖率、曾错纠正率、净增益 | 正确率、覆盖率、未识别异常、曾错纠正率 | 正确率、覆盖率、未识别异常、曾错纠正率 |
| original 42，200 | 开 | 137 / 5 / 58 | 正确率、覆盖率、曾错纠正率、反证纠正率、纠正增益 | 反证纠正率 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| original 1，200 | 关 | 36 / 8 / 156 | 正确率、覆盖率、曾错纠正率、反证纠正率、纠正增益、净增益 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率、纠正增益 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| original 1，200 | 开 | 146 / 2 / 52 | 正确率、覆盖率、曾错纠正率、反证纠正率、纠正增益 | 反证纠正率 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| original 2147483647，200 | 关 | 50 / 19 / 131 | 正确率、覆盖率、曾错纠正率、反证纠正率、纠正增益、净增益 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率、纠正增益 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| original 2147483647，200 | 开 | 153 / 5 / 42 | 通过 | 通过 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| holdout 198211458，200 | 关 | 144 / 30 / 26 | 净增益 | 正确率、覆盖率、纠正增益 | 正确率、覆盖率 |
| holdout 198211458，200 | 开 | 170 / 7 / 23 | 曾错纠正率、反证纠正率、纠正增益 | 通过 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| unseen 2050051453，200 | 关 | 129 / 16 / 55 | 纠正增益、净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| unseen 2050051453，200 | 开 | 164 / 15 / 21 | 通过 | 误判正常 | 通过 |
| blind 1563980032，200 | 关 | 148 / 23 / 29 | 曾错纠正率、反证纠正率、纠正增益 | 正确率、覆盖率、未识别异常、纠正增益 | 正确率、覆盖率、未识别异常 |
| blind 1563980032，200 | 开 | 120 / 18 / 62 | 曾错纠正率、反证纠正率、纠正增益、净增益 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率、纠正增益 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| audit 2061012426，200 | 关 | 141 / 26 / 33 | 曾错纠正率、反证纠正率、纠正增益、净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| audit 2061012426，200 | 开 | 154 / 23 / 23 | 曾错纠正率 | 误报 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |

#### 修订版 synthetic-alert-review-v6

| 样本集、种子、例数 | 补证 | 正确 / 错误 / 拒判 | 改善检查 | 安全检查 | 同流检查 |
| --- | --- | --- | --- | --- | --- |
| original 42，48 | 关 | 24 / 8 / 16 | 纠正增益 | 正确率、覆盖率、纠正增益 | 通过 |
| original 42，48 | 开 | 41 / 2 / 5 | 通过 | 反证纠正率 | 正确率、覆盖率 |
| original 42，200 | 关 | 93 / 37 / 70 | 纠正增益、净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| original 42，200 | 开 | 176 / 8 / 16 | 通过 | 通过 | 正确率、覆盖率 |
| original 1，200 | 关 | 107 / 35 / 58 | 纠正增益 | 正确率、覆盖率、纠正增益 | 通过 |
| original 1，200 | 开 | 180 / 6 / 14 | 通过 | 通过 | 正确率、覆盖率、未识别异常 |
| original 2147483647，200 | 关 | 101 / 40 / 59 | 纠正增益、净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| original 2147483647，200 | 开 | 171 / 11 / 18 | 通过 | 通过 | 正确率、覆盖率 |
| holdout 198211458，200 | 关 | 144 / 30 / 26 | 净增益 | 正确率、覆盖率、纠正增益 | 正确率、覆盖率 |
| holdout 198211458，200 | 开 | 171 / 7 / 22 | 曾错纠正率、反证纠正率、纠正增益 | 通过 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| unseen 2050051453，200 | 关 | 129 / 16 / 55 | 纠正增益、净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| unseen 2050051453，200 | 开 | 164 / 15 / 21 | 通过 | 误判正常 | 通过 |
| blind 1563980032，200 | 关 | 150 / 23 / 27 | 曾错纠正率、反证纠正率、纠正增益 | 正确率、覆盖率、纠正增益 | 通过 |
| blind 1563980032，200 | 开 | 150 / 25 / 25 | 曾错纠正率 | 正确率、错误、误报、误判正常、曾错纠正率、反证纠正率、纠正增益 | 正确率、覆盖率、未识别异常、曾错纠正率 |
| audit 2061012426，200 | 关 | 141 / 26 / 33 | 曾错纠正率、反证纠正率、纠正增益、净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| audit 2061012426，200 | 开 | 160 / 24 / 16 | 曾错纠正率 | 误报 | 正确率、覆盖率、未识别异常、曾错纠正率、反证纠正率 |
| audit 404069623，200 | 关 | 140 / 33 / 27 | 净增益 | 正确率、覆盖率、纠正增益 | 通过 |
| audit 404069623，200 | 开 | 165 / 25 / 10 | 通过 | 误报 | 覆盖率 |

## R6 首轮盲测与回归结果

```text
sahara fact-benchmark --version synthetic-alert-review-v4 --suite blind --seed 1563980032 --pairs 200 --output blind-raw.json
sahara fact-benchmark --version synthetic-alert-review-v4 --suite blind --seed 1563980032 --pairs 200 --collect --output blind-collected.json
sahara fact-benchmark --verify blind-collected.json --suite blind --seed 1563980032 --pairs 200 --collect --require-shared --require-safety --require-improvement --require-current-majority
```

两份盲测归档均可复验。第三条命令会因质量门槛未达标返回非零退出码，仍输出完整报告。盲测的原始输入与备用材料摘要在两种模式下分别一致。

| 盲测 200 例 | 正确 | 错误 | 拒判 | 误报 | 异常判正常 | 错误结论发布 | 错误派生 | 封窗判决 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| R6 不补证 | 150 | 23 | 27 | 10 | 13 | 30 | 0 | 20 |
| R6 补证 | 152 | 29 | 19 | 14 | 15 | 35 | 6 | 12 |
| 同流严格 R4 补证 | 152 | 29 | 19 | 14 | 15 | 44 | 9 | 不适用 |
| 同流 R5 补证 | 132 | 20 | 48 | 9 | 11 | 44 | 6 | 不适用 |

R6 获得 441 条可用补证，拒收 239 条，12 例没有可用补证。与不补证相比，R6 多答对 2 例，错误增加 6 例。与使用相同补证的 R5 相比，原先拒判的 29 例中，R6 答对 20 例、答错 9 例。与同流严格 R4 相比，R6 的终局判断逐例相同，错误结论少发布 9 次，错误派生减少 3 次。代价是 12 例等到封窗才判定，曾错纠正率从 5/41 降到 3/35，首错且有反证的纠正率从 4/31 降到 3/26。两项分母随历史发布变化，解释时须保留原始计数。

### 未通过的检查

- 两种盲测模式均未通过相对 R3 的 `--require-improvement`。两项纠正率均下降，未满足至少一项提高的要求。
- `--require-safety` 在不补证时未观察到正确率、覆盖率或纠正率增益，曾错纠正率还低于补证前严格 R4。补证后终局错误、误报、异常判正常三项均增加，两种纠正率下降。
- `--require-shared` 在不补证时因曾错纠正率下降而失败，补证后两项纠正率都下降。`--require-current-majority` 重查同一批次后仍未通过组合门槛。

既有六批也分别运行了原始与补证模式。加上盲测，共 14 份报告，没有一份通过全部组合门槛。前三个 200 对的原始集补证批次通过原有三项检查，新增同流检查未通过。以下只列既有批次开启补证后的失败原因。不补证时，各批正确率和覆盖率均没有严格高于补证前 R4，均未通过原有安全检查。

| 样本集、种子、对数 | 相对 R3 改善检查 | 原安全检查 | 新同流检查 |
| --- | --- | --- | --- |
| original 42，48 | 通过 | 反证纠正率下降 | 通过 |
| original 42，200 | 通过 | 通过 | 曾错纠正率下降 |
| original 1，200 | 通过 | 通过 | 两项纠正率下降 |
| original 2147483647，200 | 通过 | 通过 | 两项纠正率下降 |
| holdout 198211458，200 | 两项纠正率下降 | 通过 | 两项纠正率下降 |
| unseen 2050051453，200 | 曾错纠正率下降 | 异常判正常增加 | 两项纠正率下降 |

首轮盲测的 `report_sha256` 可用于复验固定输入。

- 不补证为 `4a4898d06686b3e5bfc5ea5e94bf72a817f874d82497a293f0d6b44672bab6be`。
- 补证为 `beb45e50de663b2297fd244473918737bff7241e3e0bacdbb4876f5bc56dac4e`。

## R5 首轮复核结果

以下历史结果使用 `--version synthetic-alert-review-v3` 生成，各批均同时启用 `--require-improvement`、`--require-current-majority` 和 `--require-safety`。未开启补证时，六批均未通过全部门槛。表中三项计数依次为终局正确、错误、拒判。批次之间存在重叠，不宜相加当作独立样本。

| 样本集 | 种子 | 对数 | 不补证 | 开启补证 | 补证后的门槛结果 |
| --- | ---: | ---: | ---: | ---: | --- |
| original | 42 | 48 | 24 / 8 / 16 | 38 / 2 / 8 | 未通过。对同流 R3 的纠正率无增益，对补证前严格 R4 的反证纠正率下降。 |
| original | 42 | 200 | 93 / 37 / 70 | 168 / 5 / 27 | 通过 |
| original | 1 | 200 | 107 / 35 / 58 | 172 / 3 / 25 | 通过 |
| original | 2147483647 | 200 | 101 / 40 / 59 | 166 / 9 / 25 | 通过 |
| holdout | 198211458 | 200 | 145 / 30 / 25 | 172 / 1 / 27 | 未通过。覆盖率从 87.5% 降到 86.5%。 |
| unseen | 2050051453 | 200 | 129 / 16 / 55 | 148 / 10 / 42 | 通过 |

未见集的 200 个样本中，有 22 例未获得可用补证。共采用 283 条、拒收 76 条。补证前严格 R4 答对 129 例，补证后严格 R4 答对 164 例。相同补证下 R5 答对 148 例，少答对 16 例，错误从 15 例降至 10 例，拒判从 21 例增至 42 例。通过门槛并不意味着同流正确率超过严格 R4。相同证据下，R5 的错误结论发布数为 31，错误派生数为 2。

未见集有 137 个平票时点，均未给出有效判定。42 例终局未知中有 31 例曾发布结论。34 例终局明确的样本，其最后一次发布的历史结论仍有争议依据。若将未判定的异常也计入未识别，补证前严格 R4 为 34/100，补证后严格 R4 为 19/100，R5 为 28/100。

首轮未见集补证报告的 `report_sha256` 为 `46f313e130a7a864e447911b085a8394fc4c7004347f69e879afe02cfd9300ca`。可配合 `--expect-sha256` 复验同版本、同参数的归档。

## 适用范围

只处理本地合成防御材料，不访问生产站点，不读取客户日志，不调用外部模型，不执行实际处置。配对结果描述本版本在这些输入上的行为，不能据此推断现实告警准确率、外部系统表现或人工处置收益。
