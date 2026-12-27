package model

import (
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/restore"
)

// The vocabulary is local to Sahara. ATT&CK identifiers are cross-references
// for manual review, never a decision, success flag or attribution.
// The catalog version, criteria and limitations are in docs/technique-review.zh-CN.md.
const (
	TechniqueRules   = "sahara-techniques-v1"
	TechniqueCatalog = "20.2"
)

// Technique is deliberately limited to fixed labels. Only the nearest tactic
// for this observation is listed, not all the uses of a technique.
type Technique struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Tactic      string `json:"tactic"`
	TacticLabel string `json:"tactic_label"`
	Evidence    string `json:"evidence"`
	Basis       string `json:"basis"`
	Alternative string `json:"alternative"`
	Review      string `json:"review"`
}

var techniqueCatalog = []Technique{
	{ID: "T1595", Label: "主动扫描", Tactic: "TA0043", TacticLabel: "侦察", Evidence: "self_report",
		Basis: "HTTP 请求含有客户端自行声明的工具标识。", Alternative: "标识可伪造，合规巡检也可能使用相同标识。", Review: "先核对站点的维护日程及已授权巡检范围。"},
	{ID: "T1190", Label: "面向外部的应用", Tactic: "TA0001", TacticLabel: "初始访问", Evidence: "syntax",
		Basis: "HTTP 输入命中 SQL 语法提示。", Alternative: "教学、测试或普通业务文本也可能包含相似片段。", Review: "仅有输入语法，不能由此认定存在缺陷、执行成功或获得访问权。"},
	{ID: "T1078", Label: "使用有效账户", Tactic: "TA0001", TacticLabel: "初始访问", Evidence: "synthetic",
		Basis: "仿真登录事件包含站点投放标记的使用记录。", Alternative: "获准的场景回归或多人共用测试入口可产生相同记录。", Review: "核对本次场景、投放记录及授权窗口。不能推断真实账户状态。"},
	{ID: "T1059.004", Label: "Unix 终端解释器", Tactic: "TA0002", TacticLabel: "执行", Evidence: "syntax",
		Basis: "输入含有终端相关语法线索。", Alternative: "普通路径、文本示例或管道表达式可能触发。", Review: "核对协议和当次应答。记录只说明收到输入，不能证明宿主执行。"},
	{ID: "T1552.001", Label: "文件中的凭据", Tactic: "TA0006", TacticLabel: "凭据访问", Evidence: "request",
		Basis: "请求目标为仿真配置文件，并有对应路径信号。", Alternative: "部署自检或应用诊断也会查看配置。", Review: "核对访问是否获准和应答范围。没有证据表明对方得到真实秘密。"},
	{ID: "T1033", Label: "当前用户信息", Tactic: "TA0007", TacticLabel: "发现", Evidence: "request",
		Basis: "SSH 虚拟终端记录了对当前用户身份的查询。", Alternative: "登录自检和支持人员确认环境时也会查询身份。", Review: "结合会话用途和相邻事件核对，无法确定来访者身份。"},
	{ID: "T1082", Label: "系统信息", Tactic: "TA0007", TacticLabel: "发现", Evidence: "request",
		Basis: "SSH 虚拟终端记录了系统信息查询。", Alternative: "安装检查和兼容性诊断可能有相同请求。", Review: "核对本次窗口与设备维护安排，合成信息不代表实际主机。"},
	{ID: "T1083", Label: "文件与目录信息", Tactic: "TA0007", TacticLabel: "发现", Evidence: "request",
		Basis: "SSH 虚拟终端记录了列出目录内容的请求。", Alternative: "进入目录后的正常浏览也产生相同请求。", Review: "结合是否属于既定工作任务核对，不以浏览目录本身判断意图。"},
	{ID: "T1087.001", Label: "本地账户信息", Tactic: "TA0007", TacticLabel: "发现", Evidence: "request",
		Basis: "SSH 虚拟终端记录了读取合成账户目录的请求。", Alternative: "授权的账户盘点或配置复查也有相同请求。", Review: "核对虚拟文件的应答状态。未访问宿主账户。"},
}

func Techniques() []Technique { return slices.Clone(techniqueCatalog) }

func TechniqueByID(id string) (Technique, bool) {
	for _, item := range techniqueCatalog {
		if item.ID == id {
			return item, true
		}
	}
	return Technique{}, false
}

func KnownTactic(id string) bool {
	return slices.ContainsFunc(techniqueCatalog, func(item Technique) bool { return item.Tactic == id })
}

// EventTechniques uses only one retained event. No joining of weaker hints
// from unrelated events, raw payload inspection or matching on address.
func EventTechniques(transport, method, action string, signals []string) []string {
	ids := []string{}
	has := func(code Signal) bool { return slices.Contains(signals, string(code)) }
	web := transport == "http" && action != job.Receipt && !restore.IsTarget(action) && (method == "GET" || method == "POST" || method == "HEAD" || method == "OTHER")
	terminal := transport == "ssh" && method == "SSH"
	if web && has(SignalScanner) {
		ids = append(ids, "T1595")
	}
	if web && has(SignalSQLProbe) {
		ids = append(ids, "T1190")
	}
	if ((web && action == "login") || (terminal && action == "ssh_login")) && has(SignalPlantedCredential) {
		ids = append(ids, "T1078")
	}
	if (web || terminal) && has(SignalShellProbe) {
		ids = append(ids, "T1059.004")
	}
	if ((web && action == "config") || (terminal && action == "cat_config")) && has(SignalSensitivePath) {
		ids = append(ids, "T1552.001")
	}
	if terminal {
		switch action {
		case "id", "whoami":
			ids = append(ids, "T1033")
		case "uname":
			ids = append(ids, "T1082")
		case "ls":
			ids = append(ids, "T1083")
		case "cat_passwd":
			ids = append(ids, "T1087.001")
		}
	}
	return ids
}
