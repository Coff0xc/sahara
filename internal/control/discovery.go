package control

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/llm"
)

// Repository discovery uses public GitHub search, never user-supplied
// queries or URLs from a feed. AOF publishes its generated JSON separately.
const trackerRepo = "SakshamInABox/aof-ua-tracker"
const trackerURL = "https://aof.s4.nz/data/user-agents.json"

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
var feedNames = []string{"iocs/indicators.csv", "data/user-agents.json", "feeds/indicators.csv", "indicators.csv", "user-agents.json"}

type ghRepository struct {
	Name    string    `json:"full_name"`
	Stars   int       `json:"stargazers_count"`
	Created time.Time `json:"created_at"`
	Pushed  time.Time `json:"pushed_at"`
	Branch  string    `json:"default_branch"`
	Owner   struct{ Type, Login string }
	License struct {
		ID string `json:"spdx_id"`
	}
	Archived, Disabled, Private, Fork bool
}

func (r ghRepository) publisher(now time.Time) (llm.Publisher, bool) {
	owner, name, _ := strings.Cut(r.Name, "/")
	name = strings.ToLower(name)
	if !repoName.MatchString(r.Name) || !strings.EqualFold(owner, r.Owner.Login) || strings.Contains(name, "..") || strings.HasPrefix(name, "awesome") ||
		r.Fork || r.Archived || r.Disabled || r.Private || r.Stars < 5 || !slices.Contains([]string{"main", "master"}, r.Branch) ||
		!slices.Contains([]string{"MIT", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "CC0-1.0"}, r.License.ID) ||
		r.Created.IsZero() || now.Sub(r.Created) < 7*24*time.Hour || r.Pushed.Before(now.AddDate(-1, 0, 0)) || r.Pushed.After(now.Add(24*time.Hour)) ||
		strings.EqualFold(r.Name, communityRepo) || strings.EqualFold(r.Name, crowdRepo) || strings.EqualFold(r.Name, trackerRepo) {
		return llm.Publisher{}, false
	}
	if !slices.ContainsFunc([]string{"detect", "threat", "defen", "indicator", "rule", "intel", "-ua-", "ioc", "signature", "waf"}, func(k string) bool { return strings.Contains(name, k) }) {
		return llm.Publisher{}, false
	}
	return llm.Publisher{Repository: r.Name, Stars: r.Stars, AgeDays: int(now.Sub(r.Created).Hours() / 24), Organization: r.Owner.Type == "Organization", License: r.License.ID}, true
}

func (s *Server) inspectFeed(ctx context.Context, p llm.Publisher, branch string, now time.Time) agentmark.Feed {
	d := agentmark.Descriptor{Repository: p.Repository, State: "unavailable", Anchor: p.Organization && p.AgeDays >= 90 && p.Stars >= 100}
	fail := func() agentmark.Feed { return agentmark.Feed{Descriptor: d} }
	d.Revision = s.publicCommit(ctx, p.Repository, branch)
	if d.Revision == "" {
		return fail()
	}
	raw, err := s.publicFile(ctx, "https://api.github.com/repos/"+p.Repository+"/git/trees/"+d.Revision+"?recursive=1", 2<<20)
	var tree struct {
		Truncated bool
		Tree      []struct {
			Path, Type, Mode string
			Size             int
		}
	}
	if err != nil || json.Unmarshal([]byte(raw), &tree) != nil || tree.Truncated {
		return fail()
	}
	for _, path := range feedNames {
		if slices.ContainsFunc(tree.Tree, func(f struct {
			Path, Type, Mode string
			Size             int
		}) bool {
			return f.Path == path && f.Type == "blob" && f.Mode == "100644" && f.Size > 0 && f.Size <= 4<<20
		}) {
			d.Path = path
			break
		}
	}
	if d.Path == "" {
		d.State = "unsupported"
		return fail()
	}
	data, err := s.publicFile(ctx, "https://raw.githubusercontent.com/"+p.Repository+"/"+d.Revision+"/"+d.Path, 4<<20)
	if err != nil {
		return fail()
	}
	f, err := agentmark.ReadFeed(d, data, now)
	if err != nil {
		d.State = "invalid"
		return fail()
	}
	return f
}

func (s *Server) discover(ctx context.Context, st libraryState, now time.Time, base agentmark.Program) (agentmark.Program, *agentmark.Discovery, string) {
	d := &agentmark.Discovery{}
	fail := func(reason string) (agentmark.Program, *agentmark.Discovery, string) {
		return agentmark.Program{}, d, reason
	}
	// Search across maintainers. Count only distinct results, even if both
	// discovery queries match a repository.
	var candidates []llm.Publisher
	branches := map[string]string{}
	seen := map[string]bool{}
	for _, query := range []string{`"agentic-attack-detections" in:readme`, `"agentic" "detection" in:name,description`} {
		location := "https://api.github.com/search/repositories?q=" + url.QueryEscape(query+" archived:false fork:false stars:>=5") + "&per_page=30"
		raw, err := s.publicFile(ctx, location, 1<<20)
		var page struct {
			Items      []ghRepository
			Incomplete bool `json:"incomplete_results"`
		}
		if err != nil || json.Unmarshal([]byte(raw), &page) != nil || page.Incomplete || page.Items == nil || len(page.Items) > 30 {
			return fail("unavailable")
		}
		for _, repo := range page.Items {
			key := strings.ToLower(repo.Name)
			if seen[key] {
				continue
			}
			seen[key] = true
			d.Found++
			p, ok := repo.publisher(now)
			if !ok || len(candidates) >= 24 {
				continue
			}
			candidates = append(candidates, p)
			branches[p.Repository] = repo.Branch
		}
	}
	required := map[string]bool{}
	if previous := st.Current.Discovery; previous != nil {
		for _, proof := range previous.Proofs {
			for _, name := range proof.Publishers {
				if name != trackerRepo {
					required[name] = true
				}
			}
		}
	}
	// Previously promoted publishers get priority. Recheck their metadata
	// when they fall out of search results.
	var names []string
	for name := range required {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if branches[name] != "" {
			continue
		}
		if !repoName.MatchString(name) || strings.Contains(name, "..") || len(candidates) >= 32 {
			return fail("invalid")
		}
		raw, err := s.publicFile(ctx, "https://api.github.com/repos/"+name, 64<<10)
		var repo ghRepository
		if err != nil || json.Unmarshal([]byte(raw), &repo) != nil || name != repo.Name {
			return fail("unavailable")
		}
		p, ok := repo.publisher(now)
		if !ok {
			return fail("invalid")
		}
		candidates = append(candidates, p)
		branches[p.Repository] = repo.Branch
	}
	if st.Config.AI && len(candidates) > 0 {
		keep, err := s.screenLocal(ctx, func(cfg llm.AdviceConfig) ([]bool, error) { return llm.ScreenPublishers(ctx, cfg, candidates) })
		if err != nil {
			return fail("model_unavailable")
		}
		var approved []llm.Publisher
		for i, p := range candidates {
			if keep[i] {
				approved = append(approved, p)
			} else {
				d.Vetoed++
			}
		}
		candidates = approved
	}
	slices.SortStableFunc(candidates, func(a, b llm.Publisher) int {
		if required[a.Repository] != required[b.Repository] {
			if required[a.Repository] {
				return -1
			}
			return 1
		}
		return 0
	})
	if len(candidates) > 8 {
		candidates = candidates[:8]
	}
	d.Inspected = len(candidates)
	feeds := make([]agentmark.Feed, len(candidates)+1)
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for i, p := range candidates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			feeds[i+1] = s.inspectFeed(ctx, p, branches[p.Repository], now)
		}()
	}
	body, err := s.publicFile(ctx, trackerURL, 4<<20)
	wg.Wait()
	if err != nil || ctx.Err() != nil {
		return fail("unavailable")
	}
	feeds[0], err = agentmark.ReadFeed(agentmark.Descriptor{Repository: trackerRepo, Path: "data/user-agents.json", Anchor: true}, body, now)
	if err != nil || feeds[0].Eligible == 0 {
		return fail("invalid")
	}
	for _, f := range feeds {
		if f.State == "checked" {
			delete(required, f.Repository)
		}
	}
	if len(required) > 0 {
		return fail("unavailable")
	}
	proposal, err := d.Consensus(base, feeds)
	if err != nil {
		return fail("invalid")
	}
	return proposal, d, ""
}
