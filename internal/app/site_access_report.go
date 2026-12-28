package app

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"time"
)

type accessReport struct {
	Format    string                 `json:"format"`
	CheckedAt time.Time              `json:"checked_at"`
	BackupAt  *time.Time             `json:"backup_at"`
	Status    string                 `json:"status"`
	Reason    string                 `json:"reason,omitempty"`
	Groups    map[string]accessGroup `json:"groups"`
}
type accessGroup struct {
	Status      string         `json:"status"`
	Current     *int           `json:"current_count,omitempty"`
	Restored    *int           `json:"restored_count,omitempty"`
	Differences map[string]int `json:"differences"`
}

func newAccessGroup() accessGroup {
	return accessGroup{Status: "matched", Differences: map[string]int{}}
}
func unknownAccessGroup() accessGroup { return accessGroup{Status: "unknown"} }
func (g *accessGroup) add(key string) { g.Status = "changed"; g.Differences[key]++ }
func unknownAccessReport(t time.Time, reason string) accessReport {
	r := accessReport{Format: "sahara-site-access-v1", CheckedAt: t, Status: "unknown", Reason: reason, Groups: map[string]accessGroup{}}
	for _, name := range []string{"control", "operators", "services", "nodes", "policies"} {
		r.Groups[name] = unknownAccessGroup()
	}
	return r
}

var accessTerms = map[string]string{
	"matched": "已核范围一致", "changed": "发现差异", "unknown": "未核验",
	"control": "主管理与审批", "operators": "人员", "services": "服务账号", "nodes": "节点", "policies": "策略与审批记录",
	"current_path": "当前站点目录不可用", "restored_path": "恢复站点目录不独立或不可用", "archive_path": "归档路径不合规", "key_path": "密钥路径不合规",
	"offline_required": "两站需停服且可独占，检查权限、退役状态和端口", "site_mismatch": "站点标识不符", "current_invalid": "当前站点未通过完整性检查", "restored_invalid": "恢复站点未通过完整性检查",
	"archive_invalid": "归档、密钥、时间或版本不匹配", "workspace": "临时目录异常，检查空间、权限和敏感暂存材料",
	"restore_mismatch": "副本与归档不符或流标识未更新", "lineage_mismatch": "当前流标识或审计链前缀不符", "inputs_changed": "材料发生变化，请停写后重试", "registry_invalid": "注册或策略数据不可核验",
	"restored_only": "仅见于副本", "active_without_reference": "副本有效但当前无此记录", "current_only": "仅见于当前站点",
	"revocation_undone": "撤销记录回退", "suspension_undone": "暂停记录回退", "inactive_to_active": "副本可能恢复已停用的访问", "role_changed": "角色变化", "login_changed": "登录类型变化",
	"validity_changed": "签发或有效期变化", "status_changed": "状态变化", "revision_changed": "版本变化", "credential_changed": "凭据记录变化", "evidence_key_changed": "取证密钥变化",
	"registration_changed": "注册记录变化", "admin_changed": "管理员凭据变化", "approver_changed": "审批凭据变化", "approval_weakened": "副本未要求双人证据审批", "approval_changed": "证据审批要求变化",
	"control_config_changed": "中心配置变化", "collector_config_changed": "采集配置变化", "policy_changed": "全局策略变化", "node_policies_changed": "节点策略变化", "agent_baselines_changed": "Agent 基线变化",
	"source_rules_changed": "来源规则变化", "evidence_access_requests_changed": "证据审批记录变化", "node_evidence_key_history_changed": "历史密钥记录变化",
	"current_node_mismatch": "当前采集配置与注册不符", "registry_presence_changed": "人员注册库存在性变化",
}

func (r accessReport) write(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "整站恢复授权核对  %s  %s  %s\n", r.CheckedAt.Format(time.RFC3339), accessTerms[r.Status], accessTerms[r.Reason]); err != nil {
		return err
	}
	for _, name := range []string{"control", "operators", "services", "nodes", "policies"} {
		group := r.Groups[name]
		line := accessTerms[name] + "  " + accessTerms[group.Status]
		if group.Current != nil && group.Restored != nil {
			line += fmt.Sprintf("  当前 %d / 副本 %d", *group.Current, *group.Restored)
		}
		for _, key := range slices.Sorted(maps.Keys(group.Differences)) {
			line += fmt.Sprintf("  %s %d", accessTerms[key], group.Differences[key])
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w, "只比较所给参照与隔离副本。须独立确认当前站点为最新权威来源，核对完成前保持隔离。")
	return err
}
