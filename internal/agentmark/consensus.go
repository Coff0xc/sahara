package agentmark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Descriptor contains provenance only, never remote links or free text.
type Descriptor struct {
	Repository string `json:"repository"`
	Revision   string `json:"revision"`
	Path       string `json:"path"`
	Digest     string `json:"digest"`
	Eligible   int    `json:"eligible"`
	Anchor     bool   `json:"anchor"`
	State      string `json:"state"`
}
type Feed struct {
	Descriptor
	entries []csvUA
}
type Proof struct {
	Token      string   `json:"token"`
	Family     string   `json:"family"`
	Publishers []string `json:"publishers"`
}
type Discovery struct {
	Found        int          `json:"found"`
	Inspected    int          `json:"inspected"`
	Vetoed       int          `json:"vetoed"`
	Sources      []Descriptor `json:"sources"`
	Pending      int          `json:"pending"`
	Conflicts    int          `json:"conflicts"`
	Duplicates   int          `json:"duplicates"`
	PendingRules []Proof      `json:"pending_rules"`
	Proofs       []Proof      `json:"proofs"`
}

// Parse either a strictly shaped IOC CSV or the published AOF v3 JSON
// data. No regular expressions, example requests or instructions are used.
func ReadFeed(d Descriptor, body string, now time.Time) (Feed, error) {
	sum := sha256.Sum256([]byte(body))
	d.Digest = hex.EncodeToString(sum[:])
	var rows []csvUA
	if strings.HasSuffix(d.Path, ".csv") {
		parsed, err := readUA(body, now)
		if err != nil {
			return Feed{}, err
		}
		rows = parsed
	} else {
		var data struct {
			Meta struct {
				Version int `json:"schema_version"`
				Updated string
			}
			Rows []struct {
				UA, Tool, Generation, Confidence, Source string
				Origin                                   string `json:"source_url"`
				First                                    string `json:"first_seen"`
				Wildcard, Heuristic                      bool
			} `json:"user_agents"`
		}
		if json.Unmarshal([]byte(body), &data) != nil || data.Meta.Version != 3 || !validDate(data.Meta.Updated, now) || len(data.Rows) > 4096 {
			return Feed{}, ErrFormat
		}
		for _, r := range data.Rows {
			if r.Generation != "hardcoded" || r.Confidence != "high" || r.Wildcard || r.Heuristic || !validDate(r.First, now) {
				continue
			}
			rows = append(rows, csvUA{Rule{"consensus", "ua", strings.ReplaceAll(strings.ToLower(r.Tool), "-", "_"), strings.ToLower(strings.TrimSpace(r.UA))}, r.Source, r.Origin, true})
		}
	}
	if len(rows) == 0 {
		return Feed{}, ErrFormat
	}
	f := Feed{Descriptor: d}
	f.State = "checked"
	for _, r := range rows {
		r.rule.Source = "consensus"
		if !r.high || !r.rule.valid() || builtIn(r.rule) {
			continue
		}
		r.origin = publisher(r.origin)
		if r.rule.Family == "unknown" || slices.Contains(generic, r.rule.Family) {
			continue
		}
		if r.origin == "" {
			continue
		}
		f.entries = append(f.entries, r)
	}
	f.Eligible = len(f.entries)
	return f, nil
}

var publisherPart = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Compare publication origins, not full URLs. Subdomains and different
// files from one publisher cannot corroborate one another. Never fetch them.
func publisher(raw string) string {
	u, err := url.Parse(strings.ToLower(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return ""
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if host == "github.com" || host == "raw.githubusercontent.com" {
		owner, _, ok := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
		if !ok || !publisherPart.MatchString(owner) {
			return ""
		}
		return owner
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return ""
	}
	for _, part := range parts {
		if !publisherPart.MatchString(part) {
			return ""
		}
	}
	suffix := parts[len(parts)-1]
	if !slices.Contains([]string{"org", "com", "net", "io", "ai", "dev", "gov", "edu", "security", "cloud", "tech"}, suffix) {
		return ""
	}
	return parts[len(parts)-2]
}

type vote struct {
	rule                        Rule
	repo, owner, digest, origin string
	anchor                      bool
}

func independent(a, b vote) bool {
	left, _, _ := strings.Cut(strings.ToLower(a.repo), "/")
	right, _, _ := strings.Cut(strings.ToLower(b.repo), "/")
	return (a.anchor || b.anchor) && left != right && a.owner != b.owner && a.digest != b.digest && a.origin != b.origin && a.owner != b.origin && b.owner != a.origin
}

// Consensus is additive. A discovered publisher cannot displace or rename
// an established indicator. Split attributions stay out of circulation.
func (d *Discovery) Consensus(base Program, feeds []Feed) (Program, error) {
	known := map[string]string{}
	for _, r := range base.Rules {
		if r.Channel == "ua" {
			known[r.Token] = r.Family
		}
	}
	votes := map[string][]vote{}
	var keys []string
	for _, f := range feeds {
		d.Sources = append(d.Sources, f.Descriptor)
		for _, row := range f.entries {
			r := row.rule
			owner, _, _ := strings.Cut(strings.ToLower(f.Repository), "/")
			label := strings.ToLower(row.source)
			if strings.Contains(label, "threatdefence") {
				owner = "threatdefence"
			} else if strings.Contains(label, "crowdsec") {
				owner = "crowdsecurity"
			}
			if _, ok := votes[r.Token]; !ok {
				keys = append(keys, r.Token)
			}
			bucket := votes[r.Token]
			if slices.ContainsFunc(bucket, func(v vote) bool { return v.repo == f.Repository && v.rule.Family == r.Family }) {
				d.Duplicates++
				continue
			}
			votes[r.Token] = append(bucket, vote{r, f.Repository, owner, f.Digest, row.origin, f.Anchor})
		}
	}
	slices.Sort(keys)
	rules := slices.Clone(base.Rules)
	for _, key := range keys {
		group := votes[key]
		family := group[0].rule.Family
		if slices.ContainsFunc(group, func(v vote) bool { return v.rule.Family != family }) || known[key] != "" && known[key] != family {
			d.Conflicts++
			continue
		}
		if known[key] != "" {
			d.Duplicates += len(group)
			continue
		}
		var pair []string
		for i, a := range group {
			for _, b := range group[i+1:] {
				if independent(a, b) {
					pair = []string{a.repo, b.repo}
					break
				}
			}
			if len(pair) > 0 {
				break
			}
		}
		if len(pair) == 0 {
			d.Pending++
			if len(d.PendingRules) < 128 {
				item := Proof{Token: key, Family: family}
				for _, v := range group {
					item.Publishers = append(item.Publishers, v.repo)
				}
				d.PendingRules = append(d.PendingRules, item)
			}
			continue
		}
		d.Proofs = append(d.Proofs, Proof{key, family, pair})
		rules = append(rules, group[0].rule)
	}
	return Compile(rules)
}
