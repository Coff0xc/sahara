// Package atomicview compiles reviewed, offline business cards into inert
// fragments. Only the host page can provide records or dispatch an action.
package atomicview

import (
	"strings"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

type catalog struct {
	title, icon     string
	fields, actions string
}

// The vocabulary is shared by the compiler and the built-in renderer. Never
// accept titles, labels, icon paths, or action captions from component files.
func lookup(resource string) (catalog, bool) {
	if !bizsim.Registered(resource) {
		return catalog{}, false
	}
	switch bizsim.Canonical(resource) {
	case "factory-production-output", "machining-jobs", "electronics-boards", "automotive-sequence":
		return catalog{"生产批次", "▥", "product line first_pass defects recovered scrap on_hand shipped",
			"inspect rework reinspect stock ship"}, true
	case "logistics-shipment-batches", "coldchain-consignment":
		return catalog{"运输批次", "⇄", "route vehicle capacity loaded signed returned reason",
			"allocate depart handover sign exception resolve"}, true
	case "hospitality-room-inventory":
		return catalog{"客房调度", "▦", "room_type room due_tick stay_status capacity available reserved assigned occupied dirty",
			"assign cancel checkin extend checkout clean"}, true
	case "gov-service-requests", "hospitality-service-desk":
		return catalog{"服务工单", "☷", "priority agent team sla due_tick queue_position free_agents",
			"assign escalate resolve followup reopen"}, true
	}
	return catalog{}, false
}

var labels = map[string]string{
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

func caption(binding string) string {
	return labels[strings.TrimPrefix(binding, "fields.")]
}
