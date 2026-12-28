package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	fleetNodeFormat   = "sahara-fleet-install-v1"
	fleetNodeManifest = "fleet-node.json"
	fleetNodeBundle   = "enrollment.age"
	fleetNodeHostKey  = "ssh_host_ed25519_key"
)

var (
	errFleetArgs   = errors.New("invalid fleet device arguments; use fleet keygen, install, doctor or serve sensor|terminal")
	errFleetPath   = errors.New("use private local files, a separate *.key, and a dedicated device directory outside managed state; install never replaces an existing directory")
	errFleetAuth   = errors.New("cannot verify device receipt, directory, clock, enrollment or key; check the original device and trusted deployment records")
	errFleetConfig = errors.New("invalid device identity, secrets or ports; choose distinct local ports outside reserved services")
	errFleetPort   = errors.New("cannot reserve loopback ports; stop conflicting local services or check the installation")
	errFleetBusy   = errors.New("device role is busy or its private lease cannot be verified; stop the role before maintenance")
	errFleetQueue  = errors.New("device queue or role identity failed verification; preserve all files for offline investigation")
	errFleetHot    = errors.New("unexpected SQLite sidecars; preserve the complete device and use fleet doctor --recover for a committed WAL")
	errFleetIO     = errors.New("device installation incomplete; preserve any partial directory and use a new target")
)

type fleetReceipt struct {
	Format    string `json:"format"`
	ID        string `json:"id"`
	Origin    string `json:"origin"`
	SHA256    string `json:"sha256"`
	Installed int64  `json:"installed"`
	HTTPPort  int    `json:"http_port"`
	SSHPort   int    `json:"ssh_port"`
	HostKey   string `json:"ssh_fingerprint"`
	Initial   string `json:"original_sha256,omitempty"`
	Archive   string `json:"archive_sha256,omitempty"`
	MAC       string `json:"mac"`
}

// A locally authenticated receipt fixes the accepted enrollment time, ports,
// directory and SSH identity. The external age identity is never copied to it.
func (r fleetReceipt) tag(root, identity string) string {
	r.MAC = ""
	body, _ := json.Marshal(r)
	m := hmac.New(sha256.New, []byte(identity))
	m.Write([]byte("sahara/fleet/installation/v1\x00"))
	m.Write([]byte(root))
	m.Write([]byte{0})
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

func (r fleetReceipt) authorized(root, identity string) string {
	return r.tag(root, "sahara/fleet/authorized/v1\x00"+identity)
}

func (r fleetReceipt) validReferences() bool {
	if !proofDigest(r.SHA256) || !proofDigest(r.MAC) || !strings.HasPrefix(r.HostKey, "SHA256:") {
		return false
	}
	fingerprint, err := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(r.HostKey, "SHA256:"))
	if err != nil || len(fingerprint) != sha256.Size {
		return false
	}
	return r.Initial == "" && r.Archive == "" || proofDigest(r.Initial) && proofDigest(r.Archive) && r.Initial != r.SHA256
}

type fleetDevice struct {
	root         string
	receipt      fleetReceipt
	bundle       fleet.Bundle
	directory    os.FileInfo
	roles, locks map[string]os.FileInfo
	approval     string
}

func (d fleetDevice) pathsUnchanged(role string) bool {
	if !fleetDirectoryUnchanged(d.root, d.directory) {
		return false
	}
	for _, name := range fleetRoles {
		if role != "" && role != name {
			continue
		}
		dir := filepath.Join(d.root, name)
		path := filepath.Join(dir, "role.lock")
		current, err := privatefile.StatRegular(path)
		if err != nil || d.locks[name] == nil || !os.SameFile(d.locks[name], current) || !fleetDirectoryUnchanged(dir, d.roles[name]) {
			return false
		}
		value, err := readUpdateFile(path, 32)
		if err != nil || string(value) != name+"\n" {
			return false
		}
	}
	return true
}

// Check the previously authenticated receipt, sealed enrollment and local
// approval marker again after a long operation. Never infer approval from a
// protected directory or a previously opened bundle alone.
func (d fleetDevice) unchanged() bool {
	if !d.pathsUnchanged("") {
		return false
	}
	raw, err := readUpdateFile(filepath.Join(d.root, fleetNodeManifest), 4096)
	expected, marshalErr := json.Marshal(d.receipt)
	sealed, bundleErr := readUpdateFile(filepath.Join(d.root, fleetNodeBundle), fleet.MaxBundleBytes)
	if err != nil || marshalErr != nil || bundleErr != nil || !bytes.Equal(raw, expected) || fleet.SHA256(sealed) != d.receipt.SHA256 {
		return false
	}
	path := filepath.Join(d.root, fleetAuthorized)
	if d.approval == "" {
		_, err := os.Lstat(path)
		return errors.Is(err, os.ErrNotExist)
	}
	state, err := readUpdateFile(path, 65)
	return err == nil && hmac.Equal(state, []byte(d.approval))
}

func (d fleetDevice) config(role string) (config.Config, error) {
	// Never call config.Load here. The device accepts no dotenv file,
	// environment-provided role, extra CA, callback, proxy or listener address.
	c := config.Defaults()
	c.AgentEnabled = false
	c.StateDir = filepath.Join(d.root, role)
	b := d.bundle
	c.ControlURL, c.ControlPinnedCA = b.Origin, bytes.Clone(b.CA)
	c.NodeID, c.SensorToken, c.PrivacyKey = b.ID, b.SensorToken, b.PrivacyKey
	c.PersonaSeed, c.CorrelationKey, c.EvidenceKey = b.PersonaSeed, b.CorrelationKey, b.EvidenceKey
	c.HTTPPort, c.SSHPort = d.receipt.HTTPPort, d.receipt.SSHPort
	switch role {
	case "sensor":
		c.SensorID = b.ID + "-http"
	case "terminal":
		c.SensorID = b.ID + "-ssh"
	default:
		return config.Config{}, errFleetArgs
	}
	if c.Validate() != nil || c.RequireSecrets(role) != nil {
		return config.Config{}, errFleetConfig
	}
	u, err := url.Parse(c.ControlURL)
	if err != nil || !fleet.ValidOrigin(c.ControlURL) {
		return config.Config{}, errFleetConfig
	}
	if u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback() {
		p := 443
		if u.Port() != "" {
			p, _ = strconv.Atoi(u.Port())
		}
		if p == c.HTTPPort || p == c.SSHPort {
			return config.Config{}, errFleetConfig
		}
	}
	return c, nil
}

func (d fleetDevice) address(role string) string {
	port := d.receipt.HTTPPort
	if role == "terminal" {
		port = d.receipt.SSHPort
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
}

func (d fleetDevice) reserve() (func(), error) {
	a, err := net.Listen("tcp4", d.address("sensor"))
	if err != nil {
		return nil, errFleetPort
	}
	b, err := net.Listen("tcp4", d.address("terminal"))
	if err != nil {
		a.Close()
		return nil, errFleetPort
	}
	return func() { a.Close(); b.Close() }, nil
}

// Keep device keys, data and imported bundles outside any managed state.
// The final component is checked separately for exclusive creation or open.
func fleetPath(name string, newOnly bool) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errFleetPath
	}
	path, err := snapshotPath(name, newOnly)
	if err != nil {
		return "", errFleetPath
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		for _, marker := range []string{"site.json", fleetNodeManifest, "control.db", "outbox.db", "terminal-outbox.db", "role.lock"} {
			if _, err := os.Lstat(filepath.Join(dir, marker)); !errors.Is(err, os.ErrNotExist) {
				return "", errFleetPath
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return path, nil
}

func runFleetNode(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) < 1 {
		return errFleetArgs
	}
	op, args := args[0], args[1:]
	switch op {
	case "backup", "verify-backup", "witness", "restore", "finish":
		return runFleetCold(ctx, op, args, stdout, stderr)
	}
	var role, node, key, input string
	var r fleetReceipt
	var recoverWAL bool
	fs := flag.NewFlagSet("fleet "+op, flag.ContinueOnError)
	// Do not echo untrusted arguments (e.g. accidental key material).
	fs.SetOutput(io.Discard)
	add := func(dst *string, name, desc string) {
		fs.Func(name, desc, func(value string) error {
			if *dst != "" || strings.TrimSpace(value) == "" {
				return errFleetArgs
			}
			*dst = value
			return nil
		})
	}
	add(&key, "key", "private external device identity (*.key)")
	switch op {
	case "keygen":
	case "install":
		add(&input, "bundle", "encrypted enrollment")
		add(&r.SHA256, "sha256", "independently verified enrollment digest")
		add(&r.ID, "id", "expected node ID")
		add(&r.Origin, "origin", "expected HTTPS origin")
		addPort := func(dst *int, name, desc string, defaultPort int) {
			*dst = defaultPort
			seen := false
			fs.Func(name, desc, func(value string) error {
				n, err := strconv.Atoi(value)
				if seen || err != nil || n <= 0 || n > 65535 || strconv.Itoa(n) != value {
					return errFleetArgs
				}
				seen = true
				*dst = n
				return nil
			})
		}
		addPort(&r.HTTPPort, "http-port", "loopback HTTP port (8080)", 8080)
		addPort(&r.SSHPort, "ssh-port", "loopback SSH port (2222)", 2222)
	case "doctor":
		fs.BoolFunc("recover", "rehearse then apply committed queue WALs", func(v string) error {
			if recoverWAL || v != "true" {
				return errFleetArgs
			}
			recoverWAL = true
			return nil
		})
	case "serve":
		if len(args) < 1 || (args[0] != "sensor" && args[0] != "terminal") {
			return errFleetArgs
		}
		role, args = args[0], args[1:]
	default:
		return errFleetArgs
	}
	if op != "keygen" {
		add(&node, "node", "private device directory")
	}
	parseErr := fs.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if parseErr != nil || fs.NArg() != 0 || !strings.HasSuffix(key, ".key") || (op != "keygen" && node == "") {
		return errFleetArgs
	}
	key, err := fleetAdminPath(key, op == "keygen")
	if err != nil {
		return errFleetPath
	}
	if op == "keygen" {
		output, err := pinFleetOutput(key)
		if err != nil {
			return errFleetPath
		}
		identity, recipient, err := fleet.GenerateKey()
		if err != nil {
			return err
		}
		if ctx.Err() != nil || !output.unchanged(true) || privatefile.WriteExclusive(key, []byte(identity+"\n")) != nil || !output.unchanged(false) || syncUpdateDir(filepath.Dir(key)) != nil {
			return errFleetPath
		}
		return json.NewEncoder(stdout).Encode(map[string]string{"recipient": recipient})
	}
	raw, err := readUpdateFile(key, 129)
	if err != nil || raw[len(raw)-1] != '\n' {
		return errFleetPath
	}
	identity := string(raw[:len(raw)-1])
	clear(raw)
	root, err := fleetAdminPath(node, op == "install")
	if err != nil || snapshotUnder(root, key) {
		return errFleetPath
	}
	if op == "install" {
		output, err := pinFleetOutput(root)
		if err != nil {
			return errFleetPath
		}
		source, err := fleetPath(input, false)
		if err != nil || snapshotUnder(root, source) {
			return errFleetPath
		}
		sealed, err := readUpdateFile(source, fleet.MaxBundleBytes)
		if err != nil {
			return errFleetPath
		}
		r.SHA256 = strings.ToLower(r.SHA256)
		r.Installed = time.Now().Unix()
		r.Format = fleetNodeFormat
		b, err := fleet.Open(sealed, identity, r.SHA256, r.ID, r.Origin, time.Unix(r.Installed, 0))
		if err != nil {
			return err
		}
		d := fleetDevice{root: root, receipt: r, bundle: b}
		if err := d.install(ctx, output, sealed, identity); err != nil {
			return err
		}
	}
	d, err := openFleetDevice(root, identity, time.Now())
	if err != nil {
		return err
	}
	if op == "serve" {
		return d.serve(ctx, role)
	}
	return d.doctor(ctx, recoverWAL, stdout)
}

func openFleetDevice(root, identity string, now time.Time) (fleetDevice, error) {
	return openFleetTarget(root, identity, now, false)
}

func openFleetTarget(root, identity string, now time.Time, pending bool) (fleetDevice, error) {
	var d fleetDevice
	canonical, err := storage.CanonicalDirectory(root)
	if err != nil || canonical != root {
		return d, errFleetPath
	}
	directory, err := fleetDirectoryIdentity(root)
	if err != nil {
		return d, errFleetPath
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) < 4 || len(entries) > 5 {
		return d, errFleetPath
	}
	roles, locks := make(map[string]os.FileInfo), make(map[string]os.FileInfo)
	for _, role := range fleetRoles {
		path := filepath.Join(root, role)
		roleDir, err := fleetDirectoryIdentity(path)
		lock, lockErr := privatefile.StatRegular(filepath.Join(path, "role.lock"))
		if err != nil || lockErr != nil {
			return d, errFleetPath
		}
		roles[role], locks[role] = roleDir, lock
	}
	var r fleetReceipt
	data, err := readUpdateFile(filepath.Join(root, fleetNodeManifest), 4096)
	if err != nil || json.Unmarshal(data, &r) != nil {
		return d, errFleetAuth
	}
	expected, _ := json.Marshal(r)
	if r.Format != fleetNodeFormat || !bytes.Equal(data, expected) || r.Installed > now.Unix() || !r.validReferences() || !hmac.Equal([]byte(r.MAC), []byte(r.tag(root, identity))) {
		return d, errFleetAuth
	}
	sealed, err := readUpdateFile(filepath.Join(root, fleetNodeBundle), fleet.MaxBundleBytes)
	if err != nil {
		return d, errFleetAuth
	}
	open := fleet.Open
	if r.Archive != "" || r.Initial != "" {
		open = fleet.OpenRecovery
	}
	var approval string
	if r.Archive != "" && !pending {
		state, err := readUpdateFile(filepath.Join(root, fleetAuthorized), 65)
		if err != nil || len(entries) != 5 || !hmac.Equal(state, []byte(r.authorized(root, identity))) {
			return d, errFleetAuth
		}
		approval = string(state)
	} else if len(entries) != 4 || pending && r.Archive == "" {
		return d, errFleetAuth
	}
	b, err := open(sealed, identity, r.SHA256, r.ID, r.Origin, time.Unix(r.Installed, 0))
	if err != nil {
		return d, errFleetAuth
	}
	if err := fleet.CheckCA(b.CA, now); err != nil {
		return d, err
	}
	d = fleetDevice{root: root, receipt: r, bundle: b, directory: directory, roles: roles, locks: locks, approval: approval}
	for _, role := range []string{"sensor", "terminal"} {
		if _, err := d.config(role); err != nil {
			return fleetDevice{}, err
		}
	}
	if !d.unchanged() {
		return fleetDevice{}, errFleetAuth
	}
	return d, nil
}
