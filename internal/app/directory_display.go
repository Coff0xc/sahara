package app

import (
	"fmt"
	"io"
	"strings"

	"github.com/Coff0xc/sahara/internal/directoryreview"
)

func displayLDAPReview(w io.Writer, r directoryreview.LDAPReport) error {
	var b strings.Builder
	status := map[string]string{"matched": "所签单一主体的应用声明和固定组匹配", "review_required": "所签主体存在差异，需要负责人复核", "unknown": "无法确认所签主体"}
	fmt.Fprintln(&b, "组织账号 LDAPS 复核 ·", status[r.Status])
	fmt.Fprintln(&b, "本次限独立签收的一个主体；没有目录总数或完整覆盖结论，不修改目录或本地授权。")
	fmt.Fprintf(&b, "映射签认：%t；本地身份授权对应：%t；TLS 验证：%t；目录服务认证：%t。\n", r.MappingVerified, r.LocalBindingMatched, r.TLSVerified, r.ServiceAuthenticated)
	fmt.Fprintf(&b, "本地授权：%s；目录对象：%s；目录应用授权声明：%s；固定组身份：%s；固定组成员关系：%s。\n", r.LocalGrantStatus, r.ObjectIdentity, r.DeclaredState, r.GroupIdentity, r.Membership)
	fmt.Fprintln(&b, "目录应用声明不能证明 LDAP/AD 登录是否被禁用。本次未核验用户 LDAP 登录或目录账号到期。")
	if r.Reason != "" {
		fmt.Fprintln(&b, "复核状态：", r.Reason)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func displayDirectoryReview(w io.Writer, r directoryreview.Report, local bool) error {
	var b strings.Builder
	status := map[string]string{"matched": "已核范围一致", "review_required": "检测到停用或到期，需要复核", "unknown": "无法确认全部对应关系"}
	fmt.Fprintln(&b, "组织账号目录复核 ·", status[r.Status])
	b.WriteString("本次未连接身份平台、未更改账号。文件摘要不能证明来源或导出范围。\n")
	if r.ReceiptVerified {
		b.WriteString("已验证独立固定的目录负责人密钥对本站和清单字节的签收。\n")
	}
	if r.Compared {
		fmt.Fprintf(&b, "目录记录 %d 条，有效组织授权 %d 个，唯一匹配 %d 个，其中启用且未到期 %d 个。\n", r.Rows, r.ActiveOIDC, r.Unambiguous, r.Clear)
		fmt.Fprintf(&b, "目录停用 %d，到期 %d，状态未知 %d。同一人可能命中多项。\n", r.Disabled, r.Expired, r.UnknownStatus)
		fmt.Fprintf(&b, "重复记录 %d 行，未对应有效授权 %d 行，清单遗漏有效授权 %d 个。\n", r.DuplicateRows, r.UnmatchedRows, r.Missing)
		fmt.Fprintf(&b, "不在核对范围的本地账号 %d 个，当前非有效组织授权 %d 个。\n", r.LocalOnly, r.InactiveOIDC)
	}
	advice := map[string]string{
		"standalone_required":  "请选择已登记 OIDC 的独立 HTTPS 中心私有目录。",
		"snapshot_path":        "清单须在站点外的私有目录内，为普通单链接文件，最多 1 MiB。",
		"digest_mismatch":      "请向授权交付人复核本次独立签收的 SHA-256，不要直接信任同目录的摘要。",
		"receipt_invalid":      "请核对独立批准的签收密钥、本站范围、清单摘要和签收时间。",
		"offline_required":     "请停止控制中心及写入进程，确认私有 .env 和数据库均已正常关闭。不要删除日志。",
		"profile_invalid":      "请核对本站私有 .env、控制端 TLS 配置和固定的身份平台配置。",
		"control_invalid":      "请确认控制库适用本程序版本，且文件权限符合要求。",
		"registry_unavailable": "请核对本地授权库、审计密钥和文件权限。",
		"invalid_snapshot":     "请核对清单版本和字段，仅导出本站授权范围内的最小信息。",
		"provider_mismatch":    "请确认清单使用本站登记的发行方和客户端。",
		"future_snapshot":      "请核对采集时钟和本站 UTC 时间。",
		"stale_snapshot":       "请重新获取新鲜且经独立签收的清单。",
		"time_changed":         "复核期间跨过了有效期边界，请重新核对。",
		"inputs_changed":       "材料或本地授权在复核时变化，请停止并发操作，重新核对。",
		"no_active_grants":     "本站暂无可核对的有效组织授权，不能据此判定人员状态。",
		"incomplete":           "请核实缺失、重复或不可确认的记录。未匹配不代表已离职。",
		"status_changed":       "请由授权管理员核实目录状态和现有访问权限，再按组织流程处理。",
	}
	if message := advice[r.Reason]; message != "" {
		fmt.Fprintln(&b, message)
	}
	if r.Compared && len(r.Details) != 0 {
		if local {
			b.WriteString("以下为本机复核明细。请勿转发，目录行号从 1 开始。\n")
			names := map[string]string{"disabled": "目录已停用", "expired": "目录已到期", "missing": "清单缺少此授权", "duplicate": "目录映射重复", "unmatched": "未能对应有效授权", "unknown_status": "目录状态未知"}
			for _, item := range r.Details {
				if item.Row > 0 {
					fmt.Fprintf(&b, "第 %d 行 · ", item.Row)
				}
				if item.ID != "" {
					fmt.Fprintf(&b, "本地账号 %s（修订 %d）· ", item.ID, item.Revision)
				}
				fmt.Fprintln(&b, names[item.Reason])
			}
		} else {
			b.WriteString("需查看本地编号和修订时，仅在私有交互终端追加 --local-details。\n")
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
