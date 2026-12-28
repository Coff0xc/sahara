package lureproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	MaxStatusBytes = 8192
	statusSchema   = "sahara.status.v1"
	sampleStatus   = `{
  "schema": "sahara.status.v1",
  "service": "print-queue",
  "version": "1.4.0",
  "components": [
    {"name":"renderer","state":"ready","jobs":2,"capacity":12},
    {"name":"scheduler","state":"ready","jobs":0,"capacity":6}
  ]
}`
)

var (
	ErrStatusTemplate = errors.New("invalid synthetic status template or private *.status.json file")
	statusName        = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)
	statusVersion     = regexp.MustCompile(`^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$`)
)

type statusComponent struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Jobs     int    `json:"jobs"`
	Capacity int    `json:"capacity"`
}

type statusTemplate struct {
	Schema     string            `json:"schema"`
	Service    string            `json:"service"`
	Version    string            `json:"version"`
	Components []statusComponent `json:"components"`
	Timeline   []statusStep      `json:"timeline,omitempty"`
	summary    StatusSummary
	views      []statusView
}

type StatusSummary struct {
	Schema     string `json:"schema"`
	Components int    `json:"components"`
	State      string `json:"state"`
	SHA256     string `json:"sha256"`
	Phases     int    `json:"phases,omitempty"`
	WorstState string `json:"worst_state,omitempty"`
}

func SampleStatusTemplate() string { return sampleStatus }

func CheckStatusTemplate(raw []byte) (StatusSummary, error) {
	t, err := parseStatusTemplate(raw)
	return t.summary, err
}

func CheckStatusFile(path string) (StatusSummary, error) {
	t, err := loadStatusTemplate(path)
	return t.summary, err
}

// Validate ancestors from the volume root outwards before inspecting the
// private directory or file. Checking only the last component would follow
// a link or junction higher in the path.
func localStatusPath(path string) (string, bool) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.FromSlash(path), `\\`) ||
		strings.Contains(path[len(filepath.VolumeName(path)):], ":") || !strings.HasSuffix(path, ".status.json") {
		return "", false
	}
	path, ok := statusLocalVolume(path)
	if !ok {
		return "", false
	}
	var dirs []string
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		dirs = append(dirs, dir)
		if dir == filepath.Dir(dir) {
			break
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		dir := dirs[i]
		if !statusDirectDirectory(dir) {
			return "", false
		}
	}
	return path, privatefile.CheckDirectory(filepath.Dir(path)) == nil
}

func loadStatusTemplate(request string) (statusTemplate, error) {
	path, ok := localStatusPath(request)
	if !ok {
		return statusTemplate{}, ErrStatusTemplate
	}
	parent := filepath.Dir(path)
	root, err := os.OpenRoot(parent)
	if err != nil {
		return statusTemplate{}, ErrStatusTemplate
	}
	defer root.Close()
	parentInfo, err := root.Stat(".")
	if err != nil {
		return statusTemplate{}, ErrStatusTemplate
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return statusTemplate{}, ErrStatusTemplate
	}
	defer f.Close()
	info, err := f.Stat()
	entry, entryErr := root.Lstat(filepath.Base(path))
	if err != nil || entryErr != nil || !entry.Mode().IsRegular() || !os.SameFile(info, entry) {
		return statusTemplate{}, ErrStatusTemplate
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxStatusBytes+1))
	defer clear(raw)
	if err != nil {
		return statusTemplate{}, ErrStatusTemplate
	}
	currentPath, ok := localStatusPath(request)
	if !ok || currentPath != path {
		return statusTemplate{}, ErrStatusTemplate
	}
	currentParent, parentErr := os.Stat(parent)
	current, fileErr := privatefile.StatRegular(path)
	after, statErr := f.Stat()
	if parentErr != nil || fileErr != nil || statErr != nil || !os.SameFile(parentInfo, currentParent) || !os.SameFile(info, current) ||
		info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return statusTemplate{}, ErrStatusTemplate
	}
	return parseStatusTemplate(raw)
}

func statusIdentifier(name string) bool {
	if !statusName.MatchString(name) || strings.HasSuffix(name, "-") || strings.Contains(name, "--") {
		return false
	}
	for _, part := range strings.Split(name, "-") {
		if slices.Contains([]string{"login", "logon", "password", "passwd", "pass", "user", "username", "pin", "secret", "token", "auth", "credential"}, part) {
			return false
		}
	}
	return true
}

// Require exactly the named keys. The typed JSON decoder by itself would
// accept case-folded spellings and silently coerce a null counter to zero.
func exactStatusFields(raw []byte, keys ...string) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(keys) {
		return false
	}
	for _, k := range keys {
		if fields[k] == nil || string(fields[k]) == "null" {
			return false
		}
	}
	return true
}

// A template is a typed data set, never an expression, prompt, or routing
// table. Validate it once before binding any socket, then serve from memory.
func parseStatusTemplate(raw []byte) (statusTemplate, error) {
	var t statusTemplate
	var items struct {
		Components []json.RawMessage `json:"components"`
		Timeline   []json.RawMessage `json:"timeline"`
	}
	if len(raw) > MaxStatusBytes || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil ||
		json.Unmarshal(raw, &t) != nil || json.Unmarshal(raw, &items) != nil ||
		!statusIdentifier(t.Service) || !statusVersion.MatchString(t.Version) || len(t.Components) < 1 || len(t.Components) > 12 {
		return statusTemplate{}, ErrStatusTemplate
	}
	keys := []string{"schema", "service", "version", "components"}
	switch t.Schema {
	case statusSchema:
	case statusSchemaV2:
		keys = append(keys, "timeline")
	default:
		return statusTemplate{}, ErrStatusTemplate
	}
	if !exactStatusFields(raw, keys...) {
		return statusTemplate{}, ErrStatusTemplate
	}
	worst := 0
	seen := map[string]bool{}
	for i, item := range t.Components {
		rank := slices.Index(statusStates, item.State)
		if !exactStatusFields(items.Components[i], "name", "state", "jobs", "capacity") || !statusIdentifier(item.Name) || seen[item.Name] ||
			rank < 0 || item.Capacity < 1 || item.Capacity > 10000 || item.Jobs < 0 || item.Jobs > item.Capacity {
			return statusTemplate{}, ErrStatusTemplate
		}
		seen[item.Name] = true
		worst = max(worst, rank)
	}
	canonicalData, _ := json.Marshal(t)
	digest := sha256.Sum256(canonicalData)
	t.summary = StatusSummary{Schema: t.Schema, Components: len(t.Components), State: statusStates[worst], SHA256: hex.EncodeToString(digest[:])}
	t.views = []statusView{{components: t.Components, state: t.summary.State}}
	if t.Schema == statusSchemaV2 && !t.compileTimeline(items.Timeline, worst) {
		return statusTemplate{}, ErrStatusTemplate
	}
	return t, nil
}
