package sourcecontext

import (
	"fmt"
	"time"
)

// Egress records the result of the audited single-source check, never an
// address or key. Unavailable evidence cannot support a local lookup.
func (r *Report) Egress(status string) {
	s := signal("evidence", "egress", "出口证据", "本站留存的单一出口代表事件，经密封证据与脱敏摘要核对")
	switch status {
	case "available":
		add(&r.Observations, s, "代表事件核对通过，仅限该次连接", "high")
	case "multiple_sources":
		add(&r.Conflicts, s, "存在多个出口，停止离线关联", "high")
	case "source_changed":
		add(&r.Conflicts, s, "代表事件已变化，请重新核对", "high")
	case "disabled":
		r.missing(s, "未配置离线资料，未解密出口")
	default:
		r.missing(s, "无可用的出口证据")
	}
}

func (r *Report) network(s Signal, field *Field, public bool) {
	if !public {
		r.missing(s, "非公开地址，不查询")
		return
	}
	if field == nil {
		r.missing(s, "未配置")
		return
	}
	s.PublishedAt = field.BuiltAt
	if field.BuiltAt > 0 {
		s.ExpiresAt = field.BuiltAt + int64(MaxAge/time.Second)
	}
	switch field.Status {
	case "available":
		level := "low"
		if field.SHA256Matched {
			level = "moderate"
			s.Basis += "，摘要已核对"
		}
		value := "有覆盖记录，仅表示出口资料可用"
		if s.Kind == "asn" {
			value = fmt.Sprintf("AS%d", field.Number)
		}
		add(&r.Claims, s, value, level)
	case "stale":
		s.Expired = true
		r.missing(s, "资料已过期")
	case "not_found":
		r.missing(s, "资料未覆盖")
	default:
		r.missing(s, "资料不可用")
	}
}

func (r *Report) indexEntry(s Signal, index *indicatorIndex, item *IndicatorResult, public bool) {
	if !public {
		r.missing(s, "非公开地址，不查询")
		return
	}
	if item == nil {
		r.missing(s, "未配置")
		return
	}
	if index != nil {
		s.Version = index.version
	}
	s.PublishedAt, s.ExpiresAt = item.PublishedAt, item.ExpiresAt
	switch item.Status {
	case "matched":
		s.ExpiresAt = min(s.ExpiresAt, item.ValidUntil)
		if item.Observation != "within_window" {
			r.missing(s, "观测时点无法由这版资料覆盖")
			return
		}
		value := map[string]string{"shared_egress": "共享出口", "abuse_report": "滥用通报", "automation": "自动化相关记录"}[item.Category]
		level := "moderate"
		if item.Confidence == "low" {
			level = "low"
		}
		add(&r.Claims, s, value+"，仅为出口标签", level)
	case "expired", "stale":
		s.Expired = true
		r.missing(s, "资料或条目已过期")
	case "withdrawn":
		r.missing(s, "条目已撤回")
	case "not_found":
		r.missing(s, "无对应条目")
	default:
		r.missing(s, "资料不可用或尚未生效")
	}
}

// AppendLocal is called only for an authenticated, single representative.
// It takes the server's full enterprise binding, never a client-selected site.
func (local *Local) AppendLocal(r *Report, site, session, event, source, peer string, observed float64, now time.Time) {
	local.mu.RLock()
	defer local.mu.RUnlock()
	ip, public := publicAddress(peer)
	var country, asn *Field
	var item *IndicatorResult
	index := local.indicators
	if public {
		country = local.country.lookup(ip, now, true)
		asn = local.asn.lookup(ip, now, false)
		item = index.lookup(ip, observed, now)
	}
	r.network(signal("network", "geoip", "GeoIP 覆盖", "本地出口数据库，不显示或推断所在地"), country, public)
	r.network(signal("network", "asn", "出口自治系统", "本地 ASN 数据库"), asn, public)
	r.indexEntry(signal("feed", "indicator", "出口标签", "已固定摘要的本地资料"), index, item, public)
	tor := signal("feed", "tor", "Tor 出口清单", "本地导入的 Tor Bulk Exit List，版本为文件摘要前缀")
	vpn := signal("gateway", "vpn", "企业 VPN 凭证", "本站受管网关提供的匿名凭证，按事件及时间窗核对")
	if index == nil || index.bundle == nil {
		r.missing(tor, "无可用快照")
		r.missing(vpn, "无可用凭证")
		return
	}
	b := index.bundle
	current := now.Unix() >= index.published && now.Unix() < index.expires
	validClock := observed > 0 && observed <= float64(now.UnixNano())/1e9
	if len(b.exits) > 0 {
		tor.PublishedAt, tor.ExpiresAt, tor.Version = index.published, index.expires, index.version
	}
	switch {
	case len(b.exits) == 0:
		r.missing(tor, "未导入快照")
	case now.Unix() >= index.expires:
		tor.Expired = true
		r.missing(tor, "快照已过期")
	case !current || !validClock || observed < float64(index.published):
		r.missing(tor, "观测时点无法由这版快照覆盖")
	case !public:
		r.missing(tor, "非公开地址，不查询")
	case b.exits[ip]:
		add(&r.Claims, tor, "出口列于快照，不能证明本次使用 Tor", "moderate")
	default:
		r.missing(tor, "快照无对应条目")
	}
	receipt, ok := b.receipts[event]
	if !ok || site == "" || site != b.site || session != receipt.session {
		r.missing(vpn, "无可用凭证")
		return
	}
	vpn.PublishedAt, vpn.ExpiresAt, vpn.Version = index.published, min(index.expires, receipt.until), index.version
	switch {
	case now.Unix() >= vpn.ExpiresAt:
		vpn.Expired = true
		r.missing(vpn, "凭证或资料已过期")
	case !current || !validClock:
		r.missing(vpn, "尚未生效或时间不可核实")
	case observed < float64(receipt.from) || observed >= float64(receipt.until):
		add(&r.Conflicts, vpn, "观测超出凭证有效期", "moderate")
	case source != receipt.source:
		add(&r.Conflicts, vpn, "脱敏出口与凭证不一致", "moderate")
	default:
		vpn.Basis += "，网关摘要 " + receipt.gateway
		add(&r.Claims, vpn, "站点、会话、事件、出口及时间窗一致", "moderate")
	}
}
