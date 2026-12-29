package agentmark

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Only data, never patterns or executable content, crosses the heartbeat.
type Rule struct {
	Source  string `json:"source"`
	Channel string `json:"channel"`
	Family  string `json:"family"`
	Token   string `json:"token"`
}

type Program struct {
	Rules []Rule `json:"rules"`
	Hash  string `json:"hash"`
}

type Stats struct {
	Seen       int `json:"seen"`
	Duplicates int `json:"duplicates"`
	Skipped    int `json:"skipped"`
	Held       int `json:"held"`
}

var ErrFormat = errors.New("invalid indicator feed")
var familyName = regexp.MustCompile(`^[a-z][a-z0-9_]{2,31}$`)
var tokenText = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{4,78}[a-z0-9]$`)
var headerName = regexp.MustCompile(`^x-[a-z0-9-]{6,64}$`)
var generic = []string{"mozilla", "chrome", "safari", "curl", "wget", "python", "go-http-client", "libwww", "postman", "httpclient", "apache", "okhttp", "microsoft", "opera", "node-fetch", "axios", "git", "docker", "kube-probe", "prometheus", "healthcheck", "user-agent", "scanner", "test", "client", "browser", "unknown", "bot", "agent", "request", "openai", "chatgpt", "googlebot", "firefox", "electron", "powershell", "windows", "ubuntu", "linux", "monitoring", "security", "playwright", "puppeteer", "robots", "localhost", "public", "default", "example", "generic", "x-forwarded", "x-request", "x-api", "x-real", "x-client", "x-correlation", "x-trace", "x-session", "x-auth"}

func Dynamic(code string) bool {
	if !strings.HasPrefix(code, "agent_feed_") {
		return false
	}
	ch, f, ok := strings.Cut(strings.TrimPrefix(code, "agent_feed_"), "_")
	return ok && (ch == "ua" || ch == "probe" || ch == "header") && familyName.MatchString(f)
}

func (r Rule) Code() string {
	k := "agent_" + r.Channel + "_" + r.Family
	if channels[k] != "" {
		return k
	}
	return "agent_feed_" + r.Channel + "_" + r.Family
}
func (r Rule) valid() bool {
	if !familyName.MatchString(r.Family) || strings.Contains(r.Token, "..") || strings.Contains(r.Token, "//") && fullUA[r.Token] != r.Family {
		return false
	}
	if r.Source != "crowdsec" && ((r.Source != "threatdefence" && r.Source != "consensus") || r.Channel != "ua") {
		return false
	}
	// Fixed complete product identifiers from the curated feed only.
	if r.Source == "threatdefence" && fullUA[r.Token] == r.Family {
		return true
	}
	for _, word := range generic {
		if r.Token == word || strings.HasPrefix(r.Token, word+"/") || strings.HasPrefix(r.Token, word+"-") {
			return false
		}
	}
	switch r.Channel {
	case "ua":
		return tokenText.MatchString(r.Token) && strings.ContainsAny(r.Token, "abcdefghijklmnopqrstuvwxyz")
	case "probe":
		return tokenText.MatchString(r.Token) && len(r.Token) >= 10 && strings.ContainsAny(r.Token, "_-")
	case "header":
		return headerName.MatchString(r.Token)
	}
	return false
}

func Compile(rules []Rule) (Program, error) {
	if len(rules) == 0 || len(rules) > 128 {
		return Program{}, ErrFormat
	}
	out := append([]Rule{}, rules...)
	slices.SortFunc(out, func(a, b Rule) int { return strings.Compare(a.Channel+":"+a.Token, b.Channel+":"+b.Token) })
	for i, r := range out {
		if !r.valid() || i > 0 && out[i-1].Channel == r.Channel && out[i-1].Token == r.Token {
			return Program{}, ErrFormat
		}
	}
	b, _ := json.Marshal(out)
	if len(b) > 12<<10 {
		return Program{}, ErrFormat
	}
	digest := sha256.Sum256(b)
	return Program{out, hex.EncodeToString(digest[:])}, nil
}

// Reject ambiguous overlaps, an unmatchable literal, or any rule that
// labels one of the ordinary client fixtures.
func (p Program) CheckMatches() bool {
	for _, r := range p.Rules {
		var ua, path string
		var headers []string
		switch r.Channel {
		case "ua":
			ua = r.Token
		case "probe":
			path = "/" + r.Token
		case "header":
			headers = []string{r.Token}
		}
		codes := p.Match(ua, path, "", "", headers, nil)
		if len(codes) != 1 || codes[0] != r.Code() {
			return false
		}
	}
	for _, ua := range []string{"Mozilla/5.0", "curl/8.1.0", "Go-http-client/1.1", "python-requests/2.31", "kube-probe/1.30", "Prometheus/2.51"} {
		if len(p.Match(ua, "/api/health", "status=ok", "", []string{"X-Request-ID", "X-Forwarded-For", "X-Correlation-ID"}, nil)) > 0 {
			return false
		}
	}
	return true
}

func (p Program) Valid() bool {
	q, err := Compile(p.Rules)
	return err == nil && q.Hash == p.Hash && slices.Equal(q.Rules, p.Rules)
}

// Exact User-Agent values from the verified high-confidence CSV subset.
// See docs/agent-markers.zh-CN.md and docs/ThreatDefence-LICENSE.txt.
func Initial() Program {
	rules := []Rule{
		{"threatdefence", "ua", "vigilo", "vigilo-preflight/1.0"},
		{"threatdefence", "ua", "nebula", "nebula-terminal/1"},
		{"threatdefence", "ua", "zerosecurity", "0security-audit-sink"},
		{"threatdefence", "ua", "pentestcode", "pentestcode"},
		{"threatdefence", "ua", "apex", "pensar-apex"},
		{"threatdefence", "ua", "clpz", "clpz-prof/1.0"},
		{"threatdefence", "ua", "mergen", "mergen"},
	}
	for token, family := range fullUA {
		rules = append(rules, Rule{"threatdefence", "ua", family, token})
	}
	p, err := Compile(rules)
	if err != nil {
		panic(err)
	}
	return p
}

func (p Program) Match(ua, path, query, form string, headers []string, base []string) []string {
	if len(p.Rules) == 0 {
		return base
	}
	have := map[string]bool{}
	for _, code := range base {
		have[Channel(code)] = true
	}
	ua = strings.ToLower(strings.TrimSpace(bounded(ua)))
	var probes string
	for _, r := range p.Rules {
		if have[r.Channel] {
			continue
		}
		hit := false
		switch r.Channel {
		case "ua":
			hit = ua == r.Token
			if r.Source == "crowdsec" {
				hit = first(ua, []signature{{r.Token, r.Family, true}}) != ""
			}
		case "header":
			hit = slices.ContainsFunc(headers, func(name string) bool { return strings.EqualFold(r.Token, name) })
		case "probe":
			if probes == "" {
				probes = strings.ToLower(bounded(path) + "\n" + decoded(query) + "\n" + decoded(form))
			}
			hit = first(probes, []signature{{r.Token, r.Family, true}}) != ""
		}
		if hit {
			base = append(base, r.Code())
			have[r.Channel] = true
		}
	}
	return base
}

func builtIn(r Rule) bool {
	switch r.Channel {
	case "ua":
		return first(r.Token, agents) != ""
	case "probe":
		return first(r.Token, probes) != ""
	case "header":
		return r.Token == "x-artx-key" || r.Token == "x-artex-replay-nonce"
	}
	return false
}

// Parse only the fixed formats documented by the two sources. No remote
// YAML parser, regex engine, links, actions, or templates are evaluated.
func Parse(ua, markers, table string, now time.Time) (Program, Stats, error) {
	stats := Stats{}
	accepted := map[string]Rule{}
	conflict := map[string]bool{}
	add := func(r Rule) {
		stats.Seen++
		key := r.Channel + ":" + r.Token
		if builtIn(r) {
			stats.Duplicates++
			return
		}
		if !r.valid() || conflict[key] {
			stats.Skipped++
			return
		}
		if old, ok := accepted[key]; ok {
			if old.Family != r.Family {
				delete(accepted, key)
				conflict[key] = true
				stats.Skipped += 2
				return
			}
			stats.Duplicates++
			return
		}
		accepted[key] = r
	}
	for i, body := range []string{ua, markers} {
		name := []string{"user-agent", "markers"}[i]
		if !strings.HasPrefix(body, "name: crowdsecurity/generic-agentic-pentest-"+name+"\n") {
			return Program{}, stats, ErrFormat
		}
		found := 0
		for _, line := range strings.Split(body, "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "value: '") || !strings.HasSuffix(line, "'") {
				continue
			}
			val := strings.TrimSuffix(strings.TrimPrefix(line, "value: '"), "'")
			prefix, suffix := "(?:^|[^a-z0-9])(?:", ")"
			channel := "ua"
			if i == 1 {
				channel = "probe"
				if strings.HasPrefix(val, "^x-") {
					prefix, suffix, channel = "^x-(?:", ")$", "header"
				}
			}
			if !strings.HasPrefix(val, prefix) || !strings.HasSuffix(val, suffix) {
				continue
			}
			inner := strings.TrimSuffix(strings.TrimPrefix(val, prefix), suffix)
			if channel == "ua" && !strings.Contains(inner, "hexstrike") || channel == "probe" && !strings.Contains(inner, "artex_write_probe") || channel == "header" && !strings.Contains(inner, "artx-key") {
				return Program{}, stats, ErrFormat
			}
			found++
			for _, token := range strings.Split(inner, "|") {
				family := "unknown"
				if channel == "ua" {
					family = strings.ReplaceAll(strings.TrimSuffix(token, "/"), "-", "_")
				}
				if channel == "header" {
					token = "x-" + token
				}
				if channel != "ua" && strings.HasPrefix(strings.TrimPrefix(token, "x-"), "artex") {
					family = "artex"
				}
				add(Rule{"crowdsec", channel, family, token})
			}
		}
		if found != i+1 {
			return Program{}, stats, ErrFormat
		}
	}
	rows, err := readUA(table, now)
	if err != nil {
		return Program{}, stats, ErrFormat
	}
	for _, row := range rows {
		if !row.high {
			stats.Seen++
			stats.Skipped++
			continue
		}
		add(row.rule)
	}
	if len(rows) == 0 || len(accepted) == 0 {
		return Program{}, stats, ErrFormat
	}
	rules := make([]Rule, 0, len(accepted))
	for _, r := range accepted {
		rules = append(rules, r)
	}
	p, err := Compile(rules)
	return p, stats, err
}

var fullUA = map[string]string{
	"mozilla/5.0 (compatible; cyber/1.0; +https://github.com/chainreactors/cyber-harness)": "cyber_harness",
	"mitsu/0.1 (terminal assistant; public search)":                                        "mitsu",
	"raptor security scanner (authorized testing)":                                         "raptor",
	"mozilla/5.0 (x11; linux x86_64) intigriti-mcp/1.0":                                    "pentest_agent_suite",
	"hackerx webrequestframework/1.0":                                                      "kaligpt",
	"guardian-cli/4 (security testing; +authorized engagement)":                            "guardian",
}

type csvUA struct {
	rule           Rule
	source, origin string
	high           bool
}

func readUA(table string, now time.Time) ([]csvUA, error) {
	rd := csv.NewReader(strings.NewReader(table))
	names, err := rd.Read()
	if err != nil || strings.Join(names, ",") != "type,value,confidence,context,actor,source,source_url,reported,review_by,framework" {
		return nil, ErrFormat
	}
	var rows []csvUA
	for {
		row, err := rd.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, ErrFormat
		}
		if row[0] != "user_agent" {
			continue
		}
		if len(rows) >= 4096 {
			return nil, ErrFormat
		}

		high := row[2] == "high" && validDate(row[7], now)
		if row[8] != "" {
			until, err := time.Parse("2006-01-02", row[8])
			high = high && err == nil && now.Before(until.Add(24*time.Hour))
		}
		rule := Rule{"threatdefence", "ua", strings.ReplaceAll(strings.ToLower(row[9]), "-", "_"), strings.ToLower(strings.TrimSpace(row[1]))}
		rows = append(rows, csvUA{rule, row[5], row[6], high})
	}
	return rows, nil
}
func validDate(value string, now time.Time) bool {
	d, err := time.Parse("2006-01-02", value)
	return err == nil && !d.After(now)
}
