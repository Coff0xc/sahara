package sourcecontext

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
)

// Group identifies dependent signals, not votes for a classification.
type Signal struct {
	Group       string `json:"group"`
	Kind        string `json:"kind"`
	Label       string `json:"label"`
	Value       string `json:"value"`
	Basis       string `json:"basis"`
	Reliability string `json:"reliability"`
	PublishedAt int64  `json:"published_at,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
	Version     string `json:"version,omitempty"`
	Expired     bool   `json:"expired,omitempty"`
}

type Report struct {
	Status       string   `json:"status"`
	CheckedAt    int64    `json:"checked_at"`
	Observations []Signal `json:"observations"`
	Claims       []Signal `json:"claims"`
	Conflicts    []Signal `json:"conflicts"`
	Missing      []Signal `json:"missing"`
	Limitations  []string `json:"limitations"`
}

func signal(group, kind, label, basis string) Signal {
	return Signal{Group: group, Kind: kind, Label: label, Basis: basis}
}

func add(to *[]Signal, s Signal, value, level string) {
	s.Value, s.Reliability = value, level
	*to = append(*to, s)
}

func (r *Report) missing(s Signal, why string) {
	add(&r.Missing, s, why, "unknown")
}

// Event contains no user input, raw headers, response body or tracking key.
type Event struct {
	Seq             int
	At              float64
	Method          string
	MCP             bool
	Signals         []string
	Language, Clock string
}

type declaration struct {
	match, mismatch, unknown bool
}

func (d *declaration) record(value string) {
	switch value {
	case "match":
		d.match = true
	case "mismatch":
		d.mismatch = true
	case "unknown":
		d.unknown = true
	}
}
func (r *Report) self(s Signal, d declaration) {
	switch {
	case d.match && d.mismatch:
		add(&r.Conflicts, s, "同一会话收到不同的自报结果", "low")
	case d.match:
		add(&r.Claims, s, "自报一致", "low")
	case d.mismatch:
		add(&r.Claims, s, "自报不一致", "low")
	case d.unknown:
		add(&r.Claims, s, "自报未知", "unknown")
	}
}

func (r *Report) declarations(events []Event) {
	ua, header := map[string]bool{}, map[string]bool{}
	var lang, clock declaration
	for _, e := range events {
		for _, code := range e.Signals {
			channel := agentmark.Channel(code)
			if channel != "ua" && channel != "header" {
				continue
			}
			dynamic := agentmark.Dynamic(code)
			family := strings.TrimPrefix(strings.TrimPrefix(code, "agent_feed_"), "agent_")
			family = strings.TrimPrefix(family, channel+"_")
			switch channel {
			case "ua":
				ua[family] = ua[family] || !dynamic
			case "header":
				header[family] = header[family] || !dynamic
			}
		}
		if validSelf(e.Language) && validSelf(e.Clock) {
			lang.record(e.Language)
			clock.record(e.Clock)
		}
	}
	for _, item := range []struct {
		s        Signal
		families map[string]bool
	}{
		{signal("http", "http_ua", "UA 声明", "本站 HTTP 事件已有的 UA 分类标记，同类去重"), ua},
		{signal("http", "http_header", "请求头声明", "本站 HTTP 事件已有的头名分类标记，同类去重"), header},
	} {
		if len(item.families) == 0 {
			r.missing(item.s, "无可用分类标记，不能确定请求头是否存在")
			continue
		}
		var labels []string
		var feed bool
		for family, builtin := range item.families {
			if builtin {
				labels = append(labels, "内置分类 "+family)
			} else {
				feed = true
			}
		}
		slices.Sort(labels)
		if feed {
			labels = append(labels, "本地规则分类")
		}
		add(&r.Claims, item.s, strings.Join(labels, "、")+"，仅为客户端声明", "low")
	}
	if len(ua) == 1 && len(header) == 1 {
		for family := range ua {
			if _, same := header[family]; !same {
				add(&r.Conflicts, signal("http", "http_consistency", "请求声明差异", "同一会话的 UA 与头名分别仅有一类标记"), "两个渠道的分类不同，可能受中间层影响", "low")
			}
		}
	}
	r.self(signal("self", "self_language", "语言一致性", "自愿比较界面与日期格式的主语言，服务端未验证"), lang)
	r.self(signal("self", "self_time", "时间一致性", "自愿比较浏览器同一时刻的两种时区偏移结果，服务端未验证"), clock)
}

func validSelf(value string) bool {
	return value == "match" || value == "mismatch" || value == "unknown"
}

// EgressReport omits all session metadata for evidence-only readers.
func EgressReport(now time.Time) Report {
	return Report{Status: "available", CheckedAt: now.Unix(), Observations: []Signal{}, Claims: []Signal{}, Conflicts: []Signal{}, Missing: []Signal{},
		Limitations: []string{"仅限本站会话。重复标记和同组信号不能作为独立佐证。", "共享出口、节奏与客户端声明不能确定身份、位置、自动化或意图。"}}
}

// Session projects a bounded, ascending sequence of retained control events.
func Session(protocol string, events []Event, truncated bool, now time.Time) Report {
	r := EgressReport(now)
	if truncated {
		r.Limitations = append(r.Limitations, "仅统计最近 256 条保留事件。")
	}
	p := signal("site", "protocol", "接入协议", "本站会话登记的传输协议")
	switch protocol {
	case "http", "ssh", "ftp", "smtp", "mysql", "redis", "mcp", "agent":
		name := strings.ToUpper(protocol)
		if protocol == "http" && slices.ContainsFunc(events, func(e Event) bool { return e.MCP || slices.Contains(e.Signals, "handoff_mcp_joined") }) {
			name = "HTTP / MCP"
			p.Basis += "，含已记录的 MCP 入口或交接"
		}
		add(&r.Observations, p, name, "high")
	default:
		r.missing(p, "无已知协议")
	}
	sequence := signal("site", "sequence", "接收顺序", "本站事件序号及方法分类，最多展示最近 8 步")
	cadence := signal("site", "cadence", "接收节奏", "控制端相邻事件接收间隔，含排队和重传影响")
	var methods []string
	var gaps []float64
	var gap, skew bool
	workflow := map[string]bool{}
	for i, e := range events {
		method := "其他"
		switch e.Method {
		case "GET", "POST", "HEAD", "SSH":
			method = e.Method
		}
		if protocol == "http" && e.MCP {
			method = "MCP"
		} else if method == "其他" && (protocol == "ftp" || protocol == "smtp" || protocol == "mysql" || protocol == "redis") {
			method = strings.ToUpper(protocol)
		}
		methods = append(methods, method)
		if e.At <= 0 || e.At > float64(now.UnixNano())/1e9 {
			skew = true
		}
		if i > 0 {
			delta := e.At - events[i-1].At
			if e.Seq != events[i-1].Seq+1 {
				gap = true
			}
			if delta < 0 {
				skew = true
			}
			gaps = append(gaps, delta)
		}
		for _, code := range e.Signals {
			switch code {
			case agentmark.Adapt:
				workflow["规则变更后选择"] = true
			case agentmark.Submit:
				workflow["计划提交"] = true
			case agentmark.Restore:
				workflow["恢复预览后提交"] = true
			}
		}
	}
	if len(methods) == 0 {
		r.missing(sequence, "无保留事件")
	} else {
		add(&r.Observations, sequence, fmt.Sprintf("%d 条 · %s", len(events), strings.Join(methods[max(0, len(methods)-8):], " → ")), "high")
	}
	if gap || len(events) > 0 && !truncated && events[0].Seq != 1 {
		r.missing(signal("site", "integrity", "序列连续性", "本站保留的事件序号"), "存在缺口，不补推缺失动作")
	}
	switch {
	case skew:
		add(&r.Conflicts, cadence, "接收时间倒序或超出复核时间，暂停计算", "moderate")
	case gap || len(gaps) == 0:
		r.missing(cadence, "连续事件不足")
	default:
		slices.Sort(gaps)
		median := (gaps[(len(gaps)-1)/2] + gaps[len(gaps)/2]) / 2
		add(&r.Observations, cadence, fmt.Sprintf("%d 个间隔，中位数 %.3f 秒", len(gaps), median), "moderate")
	}
	w := signal("workflow", "workflow", "已核验流程", "控制端核对连续事件及前置阶段后生成的流程标记")
	var stages []string
	for name := range workflow {
		stages = append(stages, name)
	}
	slices.Sort(stages)
	if len(stages) == 0 {
		r.missing(w, "未见可核验的多步流程")
	} else {
		add(&r.Observations, w, strings.Join(stages, "、"), "high")
	}
	if protocol == "http" {
		r.declarations(events)
	}
	return r
}
