package app

import (
	"fmt"
	"io"
	"strings"
	"time"
)

var catalogGuidance = map[string]string{
	"ok":                        "检查完成",
	"review":                    "需要复核",
	"directory_unavailable":     "目录不存在、权限不符或属于受管位置。请核对私有本机目录和链接限制",
	"empty":                     "第一层没有 .tar.age 文件。请核对介质及所选目录",
	"directory_limit":           "目录超过 1024 项，未扫描。请单独核验目标归档",
	"candidate_limit":           "本批超过 64 份，本目录未扫描。请分目录执行或单独核验",
	"directory_changed":         "目录或清单发生变化。请在介质稳定后重查",
	"archive_unavailable":       "归档缺失、为空、非私有普通文件或有链接。请核对原件",
	"size_limit":                "超出单份 8 GiB 或本批 32 GiB 预算。请分批或单独核验",
	"key_directory_unavailable": "密钥目录不可用或有变动。请核对独立私有密钥目录",
	"key_missing":               "缺少对应密钥。核对文件前缀或指定匹配的 --key，不要重新生成",
	"key_invalid":               "密钥文件不可用。请找回原版私有 .key 文件",
	"inputs_changed":            "核验期间材料发生变化。请停止写入并重新核对",
	"environment_conflict":      "当前终端配置了外部 AI 日志，无法核验本机站点。请用未配置外部日志的终端重查",
	"workspace":                 "临时工作区、空间或读写条件不足。请检查系统临时目录和介质",
	"cleanup_unverified":        "无法确认临时副本清理。请保护本机临时目录，并停止后续恢复",
	"unsupported_scope":         "清单缺少整站必需项。请确认备份类型和对应工具",
	"archive_invalid":           "未能解密并核对完整归档。请检查原密钥、格式、版本及介质",
	"site_invalid":              "归档可解密，但整站核验未通过。请保留原件并独立复核",
	"future_time":               "归档时间晚于检查时间。请核对时钟和备份来源",
	"listed":                    "已计算密文摘要",
	"excluded":                  "未命中指定摘要，未解密",
	"decrypted":                 "解密和归档清单核对通过",
	"verified":                  "整站核验通过",
}

func (r catalogReport) write(out io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Sahara 整站备份清单  %s  %s\n", r.Evaluated.Format(time.RFC3339), catalogGuidance[r.Status])
	fmt.Fprintf(&b, "层级 %s，列出 %d 份，已解密 %d，整站通过 %d，未选 %d，失败 %d。\n", r.Check, len(r.Items), r.Decrypted, r.Verified, r.Excluded, r.Failed)
	if r.AgeSeconds > 0 {
		fmt.Fprintf(&b, "时限 %s，超过时限 %d 份。按归档内部 UTC 时间计算。\n", time.Duration(r.AgeSeconds)*time.Second, r.Expired)
	}
	if r.Digests > 0 {
		fmt.Fprintf(&b, "指定密文摘要 %d 个，未找到 %d 个。仅检查匹配项。\n", r.Digests, r.Missing)
		b.WriteString("请确认指定摘要来自独立可信记录。摘要匹配仅说明密文与该记录一致。\n")
		if r.Missing > 0 {
			fmt.Fprintf(&b, "未找到的摘要输入序号  %v\n", r.MissingRefs)
		}
	} else {
		b.WriteString("未提供独立密文摘要，备份来源尚未核实。\n")
	}
	b.WriteString("D 为输入目录次序。每个目录按第一层候选归档文件名的字节顺序编号，本次有效。\n")
	for _, d := range r.Dirs {
		fmt.Fprintf(&b, "%s  候选 %d  %s\n", d.Ref, d.Candidates, catalogGuidance[d.Status])
	}
	for _, item := range r.Items {
		fmt.Fprintf(&b, "%s  %s", item.Ref, catalogGuidance[item.Status])
		if item.Match == "matched" {
			fmt.Fprintf(&b, "  已匹配第 %d 个指定摘要", item.Record)
		}
		if item.SameAs != "" {
			fmt.Fprintf(&b, "  同一密文 %s", item.SameAs)
		}
		if item.Created != nil {
			fmt.Fprintf(&b, "  %s  库版本 %d", item.Created.Format(time.RFC3339Nano), item.Schema)
			if item.Freshness == "older_than_limit" {
				b.WriteString("  已超龄")
			}
		}
		if item.Group != "" {
			fmt.Fprintf(&b, "  来源组 %s", item.Group)
		}
		b.WriteByte('\n')
		if item.Digest != "" {
			fmt.Fprintf(&b, "  密文 %d 字节  SHA-256  %s\n", item.Size, item.Digest)
		}
	}
	for _, g := range r.Groups {
		fmt.Fprintf(&b, "%s  已核验项中最近一份 %s", g.Ref, g.Latest)
		if g.Current == "" {
			b.WriteString("，没有时限内的当前版本恢复点。\n")
		} else {
			fmt.Fprintf(&b, "，时限内当前版本可试恢复 %s。\n", g.Current)
		}
	}
	if r.Check != "full" {
		b.WriteString("还未确认整站可恢复性。请核对独立保存的摘要，使用 --check full 和匹配密钥复查。\n")
	} else {
		b.WriteString("恢复点仅从本次整站核验通过的项目中选择。用密文摘要定位原件，按版本隔离试恢复。\n")
	}
	if r.CleanupUnknown {
		b.WriteString(catalogGuidance["cleanup_unverified"] + "\n")
	}
	b.WriteString("未验证签名和当前授权。请另做 site-access-check --strict 或按 site-access-proof 手册核对独立见证，勿直接启动副本。\n")
	_, err := io.WriteString(out, b.String())
	return err
}
