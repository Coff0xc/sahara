// Package atomicview compiles reviewed, offline business cards into inert
// fragments. Only the host page can provide records or dispatch an action.
package atomicview

import (
	"encoding/json"
	"html"
	"maps"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

type catalog struct {
	title, icon     string
	fields, actions string
	names           map[string]string
	byState         string
}

// Bindings reports only built-in names. It never reads an installed bundle.
func Bindings(resource string) (fields, actions []string, ok bool) {
	cat, ok := lookup(resource)
	if !ok {
		return nil, nil, false
	}
	fields = []string{"id", "state", "revision", "quantity", "tick"}
	for _, k := range strings.Fields(cat.fields) {
		fields = append(fields, "fields."+k)
	}
	return fields, strings.Fields(cat.actions), true
}

// The vocabulary is shared by the compiler and the built-in renderer. Never
// accept titles, labels, icon paths, or action captions from component files.
func lookup(resource string) (catalog, bool) {
	if !bizsim.Registered(resource) {
		return catalog{}, false
	}
	switch bizsim.Canonical(resource) {
	case "factory-production-output", "machining-jobs", "electronics-boards", "automotive-sequence":
		return catalog{"生产批次", "▥", "product line first_pass defects recovered scrap on_hand shipped first_stock repaired_stock ship_qty dispatch_ref",
			"inspect rework reinspect stock ship", nil, ""}, true
	case "logistics-shipment-batches", "coldchain-consignment":
		return catalog{"运输批次", "⇄", "route vehicle capacity loaded signed returned reason",
			"allocate depart handover sign exception resolve", nil, ""}, true
	case "hospitality-room-inventory":
		return catalog{"客房调度", "▦", "room_type room previous_room due_tick stay_status capacity available reserved assigned occupied dirty",
			"assign cancel checkin extend checkout clean rework", map[string]string{"rework": "换房", "assign": "分房"}, ""}, true
	case "gov-service-requests", "hospitality-service-desk":
		desk := catalog{"服务工单", "☷", "priority agent team sla due_tick queue_position free_agents",
			"assign escalate resolve followup reopen", nil, ""}
		if resource == "gov-service-requests" {
			desk.fields += " previous_agent"
			desk.actions += " handover"
			desk.names = map[string]string{"handover": "转交坐席"}
		} else {
			desk.actions += " depart"
			desk.names = map[string]string{"depart": "安排到场"}
		}
		return desk, true
	}
	profile, ok := bizsim.Profile(resource)
	if !ok {
		return catalog{}, false
	}
	names := map[string]string{}
	type actionCaption struct {
		Action string            `json:"action"`
		Label  string            `json:"label"`
		When   map[string]string `json:"when,omitempty"`
	}
	byState := map[string][]actionCaption{}
	var actions []string
	for k, v := range profile.Labels {
		names["fields."+k] = v
	}
	for _, step := range profile.Steps {
		if step.Action == "create" {
			continue
		}
		byState[step.From] = append(byState[step.From], actionCaption{step.Action, step.Label, step.When})
		if _, exists := names[step.Action]; !exists {
			actions = append(actions, step.Action)
			names[step.Action] = step.Label
		}
	}
	raw, _ := json.Marshal(byState)
	return catalog{title: html.EscapeString(profile.Object), icon: "▤",
		fields: strings.Join(slices.Sorted(maps.Keys(profile.Labels)), " "), actions: strings.Join(actions, " "),
		names: names, byState: html.EscapeString(string(raw))}, true
}

var labels = map[string]string{
	"previous_agent": "原坐席", "previous_room": "原房间", "first_stock": "一次合格库存", "repaired_stock": "修复库存", "ship_qty": "本次出库", "dispatch_ref": "出库关联号",
	"id": "编号", "state": "状态", "revision": "版本", "quantity": "数量", "tick": "模拟时刻",
	"product": "产品", "line": "产线", "first_pass": "一次合格", "defects": "不合格", "recovered": "修复",
	"scrap": "报废", "on_hand": "在库", "shipped": "已发货",
	"route": "路线", "vehicle": "车辆", "capacity": "容量", "loaded": "装载", "signed": "已签收",
	"returned": "已退回", "reason": "异常原因",
	"room_type": "房型", "room": "房间", "due_tick": "到期时刻", "stay_status": "住宿进度", "available": "可用",
	"reserved": "预留", "assigned": "已分配", "occupied": "在住", "dirty": "待清理",
	"priority": "优先级", "agent": "坐席", "team": "小组", "sla": "时限", "queue_position": "排队顺位", "free_agents": "空闲坐席",
	"inspect": "质检", "rework": "返工", "reinspect": "复检", "stock": "入库", "ship": "发货",
	"allocate": "配车", "depart": "发车", "handover": "交接", "sign": "签收", "exception": "登记异常", "resolve": "处理",
	"assign": "分配", "cancel": "取消预订", "checkin": "入住", "extend": "续住", "checkout": "退房", "clean": "清扫",
	"escalate": "升级", "followup": "回访", "reopen": "重开",
}

func (cat catalog) caption(binding string) string {
	if v, ok := cat.names[binding]; ok {
		return html.EscapeString(v)
	}
	return labels[strings.TrimPrefix(binding, "fields.")]
}
