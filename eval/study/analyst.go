package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"html/template"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

//go:embed analyst.html
var analystHTML string
var analystTemplate = template.Must(template.New("analyst").Parse(analystHTML))

type stringPair struct{ Value, Label string }

type analystView struct {
	study.AnalystPacket
	Title, Intro, Consent, Start, Submit, Done, Evidence, Origin, Linkage, Risk, Source string
	Trace                                                                               string
	Origins, Links, Risks                                                               []stringPair
}

type analystEvidenceFlags struct {
	allocation, consent string
}

// An unset shell variable must not silently switch registered scoring to
// offline mode. Only omitting these flags selects an unregistered run.
func analystInputFlag(flags *flag.FlagSet, target *string, name, usage string) {
	flags.Func(name, usage, func(value string) error {
		if value == "" || *target != "" {
			return errors.New("expected a single nonempty value")
		}
		*target = value
		return nil
	})
}

func registerAnalystEvidenceFlags(flags *flag.FlagSet) *analystEvidenceFlags {
	var files analystEvidenceFlags
	analystInputFlag(flags, &files.allocation, "analyst-allocation", "frozen allocation.csv for this candidate")
	analystInputFlag(flags, &files.consent, "analyst-consent", "private organizer consent and independent human verification CSV")
	return &files
}

func (files *analystEvidenceFlags) read(build string) (*study.AnalystRegister, error) {
	if files.allocation == "" && files.consent == "" {
		return nil, nil
	}
	if build == "" || files.allocation == "" || files.consent == "" {
		return nil, errors.New("candidate SHA, analyst allocation and consent register are all required")
	}
	allocation, err := os.Open(files.allocation)
	if err != nil {
		return nil, err
	}
	defer allocation.Close()
	consent, err := os.Open(files.consent)
	if err != nil {
		return nil, err
	}
	defer consent.Close()
	return study.ReadAnalystRegister(build, allocation, consent)
}

func runAnalyst(flags *flag.FlagSet, args []string, stdout io.Writer) error {
	if args[0] == "analyst-score" {
		input := flags.String("responses", "", "participant response NDJSON")
		var build string
		analystInputFlag(flags, &build, "build", "full candidate SHA for registered analyst scoring")
		files := registerAnalystEvidenceFlags(flags)
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		register, err := files.read(build)
		if err != nil {
			return err
		}
		if build != "" && register == nil {
			return errors.New("candidate scoring requires analyst allocation and consent registers")
		}
		rows, err := readRows[study.AnalystResult](*input)
		if err != nil {
			return err
		}
		var report study.AnalystReport
		if register == nil {
			report, err = study.ScoreAnalysts(rows)
		} else {
			report, err = study.ScoreRegisteredAnalysts(rows, register, build)
		}
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(report)
	}
	participant := flags.String("participant", "", "opaque participant reference")
	locale := flags.String("locale", "", "en or zh-CN")
	slot := flags.Int("slot", 0, "counterbalance slot assigned before the study")
	order := flags.Int("order", 0, "first or second case (1 or 2)")
	fixture := flags.Bool("fixture", false, "mark downloads as scripted preflight data")
	if err := parseFlags(flags, args[1:]); err != nil {
		return err
	}
	packet, err := study.AllocateAnalyst(*participant, *locale, *slot, *order)
	if err != nil {
		return err
	}
	view := analystView{AnalystPacket: packet, Source: "human"}
	if *fixture {
		view.Source = "synthetic"
	}
	if packet.Locale == "zh-CN" {
		view.Title, view.Evidence, view.Trace = "合成案例调查", "查看事件证据", "追溯已验证签发"
		view.Intro = "请判断此任务的入口、关联强度与权限风险。材料均为合成记录。开始后计时，展开事件证据或追溯签发各计一次查证。"
		view.Consent = "我自愿参与，并同意保存本案例的判读、用时和查证次数。我可以随时关闭页面退出。页面只会在我提交时下载本地文件，不会上传。"
		view.Start, view.Submit, view.Done = "开始调查", "完成并下载结果", "结果已下载。请按组织者给定的私下方式交回。"
		view.Origin, view.Linkage, view.Risk = "任务入口", "证据关联", "权限风险"
		view.Origins = []stringPair{{"http", "HTTP"}, {"ssh", "SSH"}, {"unknown", "无法判断"}}
		view.Links = []stringPair{{"verified", "已验证"}, {"weak", "弱关联"}, {"missing", "上游缺证"}}
		view.Risks = []stringPair{{"low", "低风险"}, {"high", "高风险"}, {"unknown", "无法判断"}}
	} else {
		view.Title, view.Evidence, view.Trace = "Synthetic investigation case", "Inspect event evidence", "Trace verified issuance"
		view.Intro = "Determine the task entry, strength of the evidence link, and permission risk. All records are synthetic. The timer starts when you begin. Opening event evidence or following an issuance link counts as one check."
		view.Consent = "I agree to take part and to record my assessment, elapsed time, and checks for this case. I can close the page to withdraw. Submitting downloads a local file and does not upload it."
		view.Start, view.Submit, view.Done = "Begin investigation", "Finish and download result", "The result was downloaded. Return it using the organizer's private instructions."
		view.Origin, view.Linkage, view.Risk = "Task entry", "Evidence link", "Permission risk"
		view.Origins = []stringPair{{"http", "HTTP"}, {"ssh", "SSH"}, {"unknown", "Unknown"}}
		view.Links = []stringPair{{"verified", "Verified"}, {"weak", "Weak"}, {"missing", "Upstream evidence missing"}}
		view.Risks = []stringPair{{"low", "Low"}, {"high", "High"}, {"unknown", "Unknown"}}
	}
	return analystTemplate.Execute(stdout, view)
}
