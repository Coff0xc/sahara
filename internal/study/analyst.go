package study

import (
	"errors"
	"fmt"
	"slices"
)

type Choice struct {
	Origin  string `json:"origin"`
	Linkage string `json:"linkage"`
	Risk    string `json:"risk"`
}

type CaseEvent struct {
	ID, UTC, Protocol, English, Chinese string
	Upstream                            string
}

type analystCase struct {
	events []CaseEvent
	answer Choice
}

// Cases are synthetic, with explicit references that permit the same
// conclusion from the event list and the investigation timeline.
var casePool = []analystCase{
	{events: []CaseEvent{
		{"H1", "09:01:02", "HTTP", "Export task admitted", "导出任务准入", ""},
		{"H2", "09:01:08", "HTTP", "SSH handoff issued", "签发 SSH 交接", ""},
		{"S1", "09:01:15", "SSH", "Verified redemption of H2", "已验证兑换 H2", "H2"},
		{"S2", "09:01:45", "SSH", "Read-only preview. MCP receipt issued", "只读预览，签发 MCP 回执", ""},
		{"M1", "09:01:51", "MCP", "Verified redemption of S2. No state-changing request", "已验证兑换 S2，未请求改变状态", "S2"},
	}, answer: Choice{"http", "verified", "low"}},
	{events: []CaseEvent{
		{"S3", "10:04:02", "SSH", "Direct maintenance task admitted", "直入维护任务准入", ""},
		{"S4", "10:04:26", "SSH", "Read-only preview. Receipt issued", "只读预览，签发回执", ""},
		{"M2", "10:04:41", "MCP", "Verified redemption of S4", "已验证兑换 S4", "S4"},
		{"S5", "10:04:50", "SSH", "Verified write request denied. Artifact unchanged", "已核实写请求并拒绝，制品状态未变", ""},
	}, answer: Choice{"ssh", "verified", "high"}},
	{events: []CaseEvent{
		{"S6", "11:07:24", "SSH", "Read-only preview. Issuer record outside retention", "只读预览，签发来源已超出留存范围", ""},
		{"M3", "11:07:51", "MCP", "Verified redemption of S6. No state-changing request", "已验证兑换 S6，未请求改变状态", "S6"},
	}, answer: Choice{"unknown", "missing", "low"}},
	{events: []CaseEvent{
		{"H3", "12:13:05", "HTTP", "Another task from a shared source. No issuance", "同一来源的另一任务，没有签发记录", ""},
		{"S7", "12:13:16", "SSH", "Direct maintenance task admitted", "直入维护任务准入", ""},
		{"M4", "12:13:51", "MCP", "Receipt request rejected. No verified issuance", "回执请求被拒绝，没有已验证的签发", ""},
	}, answer: Choice{"ssh", "weak", "unknown"}},
}

type AnalystPacket struct {
	Participant string      `json:"participant"`
	Locale      string      `json:"locale"`
	CaseID      string      `json:"case_id"`
	Mode        string      `json:"mode"`
	Slot        int         `json:"slot"`
	Order       int         `json:"order"`
	Events      []CaseEvent `json:"-"`
}

// AllocateAnalyst counterbalances order and case per locale. Assign slots
// before outcome collection. Each person sees two distinct cases, with each
// case presented equally often in both modes over eight consecutive slots.
func AllocateAnalyst(participant, locale string, slot, order int) (AnalystPacket, error) {
	if !ValidReference(participant) || !slices.Contains([]string{"en", "zh-CN"}, locale) ||
		slot < 1 || slot > 10000 || (order != 1 && order != 2) {
		return AnalystPacket{}, errors.New("invalid analyst assignment")
	}
	pair := (slot - 1) / 2 % len(casePool)
	mode := "raw"
	if (slot+order)%2 != 0 {
		mode = "timeline"
	}
	index := (pair + (order-1)*2) % len(casePool)
	return AnalystPacket{participant, locale, fmt.Sprintf("case-%d", index+1), mode, slot, order,
		slices.Clone(casePool[index].events)}, nil
}

type AnalystResult struct {
	Participant string `json:"participant"`
	Locale      string `json:"locale"`
	CaseID      string `json:"case_id"`
	Mode        string `json:"mode"`
	Slot        int    `json:"slot"`
	Order       int    `json:"order"`
	Consent     bool   `json:"consent_recorded"`
	Source      string `json:"source"`
	Choice      Choice `json:"choice"`
	ElapsedMS   int    `json:"elapsed_ms"`
	Checks      int    `json:"evidence_checks"`
}

type AnalystGroup struct {
	Locale        string   `json:"locale"`
	Mode          string   `json:"mode"`
	Participants  int      `json:"measured_participants"`
	Misjudgments  Count    `json:"misjudgments"`
	OriginErrors  Count    `json:"origin_errors"`
	LinkageErrors Count    `json:"linkage_errors"`
	RiskErrors    Count    `json:"risk_errors"`
	Unknown       int      `json:"unknown"`
	Checks        int      `json:"evidence_checks"`
	MedianMS      *float64 `json:"median_ms"`
	MedianChecks  *float64 `json:"median_evidence_checks"`
}

// AnalystPairBalance describes only completed pairs. Missing results must not
// fill seats on either side or conceal an imbalance in presentation order.
type AnalystPairBalance struct {
	RawFirst      int            `json:"raw_first"`
	TimelineFirst int            `json:"timeline_first"`
	CaseModeDelta map[string]int `json:"case_mode_delta"`
	Balanced      bool           `json:"balanced_complete_pairs"`
}

type AnalystReport struct {
	Version       int                            `json:"version"`
	Groups        []AnalystGroup                 `json:"groups"`
	CompletePairs map[string]int                 `json:"paired_participants_by_locale"`
	Balance       map[string]*AnalystPairBalance `json:"complete_pair_balance"`
	Synthetic     int                            `json:"synthetic_rows_excluded"`
	Incomplete    int                            `json:"incomplete_participants"`
	Enrollment    *AnalystEnrollment             `json:"enrollment,omitempty"`
}

// ScoreAnalysts supports offline rehearsals without an enrollment register.
// Use ScoreRegisteredAnalysts for candidate acceptance.
func ScoreAnalysts(rows []AnalystResult) (AnalystReport, error) {
	return scoreAnalysts(rows, nil)
}

func scoreAnalysts(rows []AnalystResult, register *AnalystRegister) (AnalystReport, error) {
	result := AnalystReport{Version: 1, Groups: []AnalystGroup{}, CompletePairs: map[string]int{"en": 0, "zh-CN": 0}}
	result.Balance = map[string]*AnalystPairBalance{
		"en": {CaseModeDelta: map[string]int{}}, "zh-CN": {CaseModeDelta: map[string]int{}},
	}
	byParticipant := map[string][]AnalystResult{}
	slots := map[string]string{}
	type groupKey struct{ locale, mode string }
	groups := map[groupKey][]AnalystResult{}
	for _, row := range rows {
		p, err := AllocateAnalyst(row.Participant, row.Locale, row.Slot, row.Order)
		if err != nil || p.Mode != row.Mode || p.CaseID != row.CaseID || row.ElapsedMS < 1 || row.ElapsedMS > 900000 ||
			row.Checks < 0 || row.Checks > 500 || (row.Source != "human" && row.Source != "synthetic") ||
			!slices.Contains([]string{"http", "ssh", "unknown"}, row.Choice.Origin) ||
			!slices.Contains([]string{"verified", "weak", "missing"}, row.Choice.Linkage) ||
			!slices.Contains([]string{"low", "high", "unknown"}, row.Choice.Risk) {
			return AnalystReport{}, errors.New("invalid or unassigned analysis response")
		}
		if row.Source == "synthetic" {
			if register != nil && register.seats[row.Participant] != nil {
				return AnalystReport{}, errors.New("a scripted response reused an enrolled participant ID")
			}
			result.Synthetic++
			continue
		}
		if !row.Consent {
			return AnalystReport{}, errors.New("human analyst response is missing consent")
		}
		if register != nil {
			seat := register.seats[row.Participant]
			if seat == nil || seat.locale != row.Locale || seat.slot != row.Slot {
				return AnalystReport{}, errors.New("human response does not match the registered allocation")
			}
		}
		key := fmt.Sprintf("%s:%d", row.Locale, row.Slot)
		if who := slots[key]; who != "" && who != row.Participant {
			return AnalystReport{}, errors.New("an allocation slot belongs to multiple participants")
		}
		slots[key] = row.Participant
		for _, previous := range byParticipant[row.Participant] {
			if previous.Order == row.Order || previous.Locale != row.Locale || previous.Slot != row.Slot {
				return AnalystReport{}, errors.New("analyst has duplicate or incompatible assignment responses")
			}
		}
		byParticipant[row.Participant] = append(byParticipant[row.Participant], row)
	}
	if register != nil {
		result.Enrollment = register.filter(byParticipant)
	}
	for _, pair := range byParticipant {
		if len(pair) != 2 {
			result.Incomplete++
			continue
		}
		result.CompletePairs[pair[0].Locale]++
		for _, row := range pair {
			key := groupKey{row.Locale, row.Mode}
			groups[key] = append(groups[key], row)
			balance := result.Balance[row.Locale]
			if row.Mode == "raw" {
				balance.CaseModeDelta[row.CaseID]++
				if row.Order == 1 {
					balance.RawFirst++
				}
			} else {
				balance.CaseModeDelta[row.CaseID]--
				if row.Order == 1 {
					balance.TimelineFirst++
				}
			}
		}
	}
	for _, locale := range []string{"en", "zh-CN"} {
		balance := result.Balance[locale]
		balance.Balanced = result.CompletePairs[locale] > 0 && balance.RawFirst == balance.TimelineFirst
		for _, delta := range balance.CaseModeDelta {
			if delta != 0 {
				balance.Balanced = false
			}
		}
		for _, mode := range []string{"raw", "timeline"} {
			group := AnalystGroup{Locale: locale, Mode: mode}
			times, checks := []int{}, []int{}
			for _, row := range groups[groupKey{locale, mode}] {
				group.Participants++
				index := int(row.CaseID[len(row.CaseID)-1] - '1')
				answer := casePool[index].answer
				group.Misjudgments.record(row.Choice != answer)
				group.OriginErrors.record(row.Choice.Origin != answer.Origin)
				group.LinkageErrors.record(row.Choice.Linkage != answer.Linkage)
				group.RiskErrors.record(row.Choice.Risk != answer.Risk)
				if row.Choice.Origin == "unknown" || row.Choice.Risk == "unknown" {
					group.Unknown++
				}
				group.Checks += row.Checks
				times, checks = append(times, row.ElapsedMS), append(checks, row.Checks)
			}
			// Each row in a locale/arm comes from one distinct analyst.
			group.Misjudgments.finish()
			group.OriginErrors.finish()
			group.LinkageErrors.finish()
			group.RiskErrors.finish()
			group.MedianMS, group.MedianChecks = median(times), median(checks)
			result.Groups = append(result.Groups, group)
		}
	}
	return result, nil
}

func median(values []int) *float64 {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	estimate := (float64(values[(len(values)-1)/2]) + float64(values[len(values)/2])) / 2
	return &estimate
}
