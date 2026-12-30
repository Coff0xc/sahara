package updates

import (
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	Source         = "https://github.com/Coff0xc/sahara"
	ProvenanceName = "release-provenance.json"
	SumsName       = "SHA256SUMS"
	ManifestName   = "sahara-update.json"
	SignatureName  = "sahara-update.sig"
)

var (
	commitPattern = regexp.MustCompile("^[0-9a-f]{40}$")
	targets       = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64"}
	helpers       = []string{"sahara-guest", "sahara-hivm"}
)

func programName(target string) string {
	name := "sahara-" + strings.ReplaceAll(target, "/", "-")
	if strings.HasPrefix(target, "windows/") {
		name += ".exe"
	}
	return name
}

// Match the format written by scripts/build-release.py. Only fixed file names
// are ever used, including when inspecting an unsigned issuer build.
type provenance struct {
	Format    int               `json:"format"`
	Source    string            `json:"source"`
	Commit    string            `json:"commit"`
	Tree      string            `json:"tree"`
	Version   string            `json:"version"`
	Schema    int               `json:"control_schema"`
	Built     time.Time         `json:"built_at"`
	Toolchain string            `json:"go_version"`
	Programs  map[string]string `json:"programs"`
	Helpers   map[string]string `json:"helpers"`
	Image     struct {
		Target    string `json:"target"`
		Schema    int    `json:"control_schema"`
		SHA256    string `json:"binary_sha256"`
		Archive   string `json:"archive"`
		Config    string `json:"config_digest"`
		Base      string `json:"base"`
		Reference string `json:"load_reference"`
	} `json:"image"`
	SHA256   map[string]string `json:"sha256"`
	Rollback json.RawMessage   `json:"rollback"`
}

func inventory(raw, sums []byte, issued time.Time) (provenance, error) {
	var p provenance
	if !strictJSON(raw, &p) || p.Format != 1 || p.Source != Source || !commitPattern.MatchString(p.Tree) || !commitPattern.MatchString(p.Commit) ||
		p.Built.IsZero() || p.Built.After(issued) || !strings.HasPrefix(p.Toolchain, "go1.") || len(p.Toolchain) > 32 ||
		len(p.Programs) != len(targets) || len(p.Helpers) != len(helpers) || p.Image.Target != "linux/amd64" || p.Image.Schema != p.Schema ||
		p.Image.Archive != "sahara-image-linux-amd64.tar" || p.Image.SHA256 != p.SHA256["sahara-linux-amd64"] {
		return provenance{}, ErrRelease
	}
	files := []string{"release-notes.md", "sahara-source.tar.gz", "sahara.sbom.cdx.json", p.Image.Archive}
	for _, helper := range helpers {
		if p.Helpers[helper] != helper+"-linux-amd64" {
			return provenance{}, ErrRelease
		}
		files = append(files, p.Helpers[helper])
	}
	for _, target := range targets {
		name := programName(target)
		if p.Programs[target] != name {
			return provenance{}, ErrRelease
		}
		files = append(files, name)
	}
	if len(files) != len(p.SHA256) {
		return provenance{}, ErrRelease
	}
	// release-provenance.json itself appears only in SHA256SUMS.
	lines := []string{Digest(raw) + "  " + ProvenanceName + "\n"}
	for _, name := range files {
		hash := p.SHA256[name]
		if !digestPattern.MatchString(hash) {
			return provenance{}, ErrRelease
		}
		lines = append(lines, hash+"  "+name+"\n")
	}
	slices.SortFunc(lines, func(a, b string) int { return strings.Compare(a[66:], b[66:]) })
	if !bytes.Equal([]byte(strings.Join(lines, "")), sums) {
		return provenance{}, ErrRelease
	}
	return p, nil
}

// Prepare creates an unsigned template. The issuer must check all files in
// the returned inventory and populate exact sizes before submitting it for signing.
func Prepare(raw, sums []byte, trust Trust, sequence uint64, schema int, now, expiry time.Time) (Manifest, map[string]string, error) {
	if len(trust.keys) == 0 {
		return Manifest{}, nil, ErrTrust
	}
	p, err := inventory(raw, sums, now)
	if err != nil {
		return Manifest{}, nil, err
	}
	m := Manifest{Format: manifestFormat, Sequence: sequence, Issued: now.UTC(), Expires: expiry.UTC(), Key: trust.keys[len(trust.keys)-1].id,
		Version: p.Version, Schema: p.Schema, Commit: p.Commit, Toolchain: p.Toolchain, Provenance: Digest(raw), Sums: Digest(sums)}
	if !m.validHeader() || m.policy(trust, schema, now) != nil {
		return Manifest{}, nil, ErrPolicy
	}
	for _, target := range targets {
		name := programName(target)
		m.Programs = append(m.Programs, Artifact{Target: target, Name: name, SHA256: p.SHA256[name]})
	}
	return m, p.SHA256, nil
}

// CheckInventory binds the complete six-target list and the entire checksums
// file. A consumer needs to carry only its own program alongside the metadata.
func (m Manifest) CheckInventory(raw, sums []byte) error {
	if Digest(raw) != m.Provenance || Digest(sums) != m.Sums {
		return ErrRelease
	}
	p, err := inventory(raw, sums, m.Issued)
	if err != nil || p.Version != m.Version || p.Commit != m.Commit || p.Schema != m.Schema || p.Toolchain != m.Toolchain || len(m.Programs) != len(targets) {
		return ErrRelease
	}
	for _, entry := range m.Programs {
		if p.Programs[entry.Target] != entry.Name || p.SHA256[entry.Name] != entry.SHA256 {
			return ErrRelease
		}
	}
	return nil
}

// CheckBuild reads build metadata only after digest verification. Source
// builds use -buildvcs=false. The version and control schema are attested by
// the signed provenance, not inferred from strings in the program.
func CheckBuild(r io.ReaderAt, toolchain, target string) error {
	return checkCommandBuild(r, toolchain, target, "sahara")
}

// CheckAssetBuild checks the actual executable identity for both the native
// programs and the independently packaged Linux isolation helpers. Other
// release assets are checked by the complete signed checksum inventory.
func CheckAssetBuild(r io.ReaderAt, toolchain string, artifact Artifact) error {
	for _, helper := range helpers {
		if artifact.Name == helper+"-linux-amd64" {
			if artifact.Target != "" && artifact.Target != "linux/amd64" {
				return ErrRelease
			}
			return checkCommandBuild(r, toolchain, "linux/amd64", helper)
		}
	}
	if artifact.Target != "" {
		return CheckBuild(r, toolchain, artifact.Target)
	}
	return nil
}

func checkCommandBuild(r io.ReaderAt, toolchain, target, command string) error {
	info, err := buildinfo.Read(r)
	const module = "github.com/Coff0xc/sahara"
	if err != nil || info.GoVersion != toolchain || info.Path != module+"/cmd/"+command || info.Main.Path != module || info.Main.Replace != nil {
		return ErrRelease
	}
	for _, dep := range info.Deps {
		if dep.Replace != nil {
			return ErrRelease
		}
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		if _, exists := settings[s.Key]; exists {
			return ErrRelease
		}
		settings[s.Key] = s.Value
	}
	if settings["GOOS"]+"/"+settings["GOARCH"] != target || settings["CGO_ENABLED"] != "0" || settings["-trimpath"] != "true" || settings["-buildmode"] != "exe" && settings["-buildmode"] != "pie" {
		return ErrRelease
	}
	return nil
}
