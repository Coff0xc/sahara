package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

var (
	errFleetColdArgs  = errors.New("expected fleet witness, backup, verify-backup, restore or finish with explicit custody and recovery options; use --help")
	errFleetWitness   = errors.New("cannot verify latest independent witness, batch or time (72 h); do not recover from an uncertain authorization history")
	errFleetAuthority = errors.New("recovery not authorized; check the latest independent audit witness, current enrollment, revocation and administrator approval")
	errFleetPending   = errors.New("device remains isolated; preserve this directory and use fleet finish with the same verified records before any further action")
)

type fleetCold struct {
	fleetAdmin
	action, node, key, identity, id, archive, witness, pin string
	confirmed                                              bool
	archiveOutput, nodeOutput                              fleetOutput
	nodeIdentity, stageIdentity                            os.FileInfo
}

type fleetColdReport struct {
	State   string                     `json:"state"`
	Archive string                     `json:"archive_sha256"`
	Created time.Time                  `json:"backup_utc"`
	Pending map[string]fleetQueueDepth `json:"pending"`
	Version int                        `json:"approved_version,omitempty"`
	HostKey string                     `json:"new_ssh_fingerprint,omitempty"`
	Started bool                       `json:"started"`
}

func runFleetCold(ctx context.Context, action string, args []string, stdout, stderr io.Writer) (retErr error) {
	c := fleetCold{action: action}
	fs := flag.NewFlagSet("fleet "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	add := func(p *string, k, h string) {
		fs.Func(k, h, func(s string) error {
			if *p != "" || strings.TrimSpace(s) == "" {
				return errFleetColdArgs
			}
			*p = s
			return nil
		})
	}
	admin := action == "witness" || action == "restore" || action == "finish"
	if action != "backup" {
		add(&c.origin, "origin", "independently trusted control HTTPS origin")
		add(&c.caFile, "ca-file", "private pinned root CA (*.pem)")
		add(&c.dir, "directory", "original authenticated batch directory")
	}
	if admin {
		add(&c.tokenFile, "token-file", "private administrator credential (*.token)")
	}
	if action == "witness" {
		add(&c.witness, "output", "new independent custody file (*.fleet.json)")
	} else {
		add(&c.key, "key", "external private device identity (*.key)")
		add(&c.archive, "archive", "encrypted queue archive (*.tar.age)")
		if action != "verify-backup" {
			add(&c.node, "node", "source, new destination, or pending device directory")
		}
		if action != "backup" {
			add(&c.id, "id", "expected device id")
			add(&c.confirm, "confirm-sha256", "independently verified archive SHA-256")
		}
		if admin {
			add(&c.witness, "witness", "independent latest witness (*.fleet.json)")
			add(&c.pin, "witness-sha256", "latest independently retained witness digest")
			fs.BoolFunc("confirm-isolated-current", "confirm previous instances are isolated and authorization history is current", func(v string) error {
				if v != "true" || c.confirmed {
					return errFleetColdArgs
				}
				c.confirmed = true
				return nil
			})
		}
	}
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || fs.NArg() != 0 {
		return errFleetColdArgs
	}
	if admin && (!strings.HasSuffix(c.tokenFile, ".token") || !strings.HasSuffix(c.witness, ".fleet.json") || action != "witness" && (!c.confirmed || len(c.pin) != 64)) {
		return errFleetColdArgs
	}
	if action != "backup" && (!fleet.ValidOrigin(c.origin) || !strings.HasSuffix(c.caFile, ".pem") || c.dir == "" || action != "witness" && (!config.ValidNodeID(c.id) || len(c.confirm) != 64)) {
		return errFleetColdArgs
	}
	if action != "witness" && (!strings.HasSuffix(c.key, ".key") || !strings.HasSuffix(c.archive, ".tar.age") || action != "verify-backup" && c.node == "") {
		return errFleetColdArgs
	}
	if action != "witness" {
		raw, err := readFleetAdminFile(c.key, 129)
		if err != nil || len(raw) < 2 || raw[len(raw)-1] != '\n' {
			return errFleetPath
		}
		c.identity = string(raw[:len(raw)-1])
		clear(raw)
		c.archive, err = fleetAdminPath(c.archive, action == "backup")
		if err != nil {
			return errFleetPath
		}
		if action == "backup" {
			c.archiveOutput, err = pinFleetOutput(c.archive)
			if err != nil {
				return errFleetPath
			}
		}
		if c.node != "" {
			c.node, err = fleetAdminPath(c.node, action == "restore")
			if err != nil || snapshotUnder(c.node, c.archive) {
				return errFleetPath
			}
			switch action {
			case "restore":
				c.nodeOutput, err = pinFleetOutput(c.node)
			case "finish":
				c.nodeIdentity, err = fleetDirectoryIdentity(c.node)
			}
			if err != nil {
				return errFleetPath
			}
		}
	}
	if action == "backup" {
		out, err := c.backup(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(out)
	}
	c.dir, err = fleetAdminPath(c.dir, false)
	if err != nil {
		return errFleetPath
	}
	c.ca, err = readFleetAdminFile(c.caFile, fleet.MaxCABytes)
	if err != nil || fleet.CheckCA(c.ca, time.Now()) != nil {
		return fleet.ErrCA
	}
	b, err := c.load()
	if err != nil {
		return err
	}
	if action == "witness" {
		return c.capture(ctx, b, stdout)
	}
	parent := filepath.Dir(c.archive)
	if c.node != "" {
		parent = filepath.Dir(c.node)
	}
	if action == "restore" && !c.nodeOutput.unchanged(true) || action == "finish" && !fleetDirectoryUnchanged(c.node, c.nodeIdentity) {
		return errFleetPath
	}
	stage, err := privatefile.MkdirTemp(parent, ".fleet-cold-")
	if err != nil {
		return errFleetPath
	}
	c.stageIdentity, err = fleetDirectoryIdentity(stage)
	if err != nil {
		return errFleetColdCleanup
	}
	defer func() {
		if !fleetDirectoryUnchanged(stage, c.stageIdentity) || os.RemoveAll(stage) != nil {
			retErr = errors.Join(retErr, errFleetColdCleanup)
		}
	}()
	d, m, out, err := c.recoverQueues(ctx, stage, b)
	if err != nil {
		return err
	}
	if !fleetDirectoryUnchanged(stage, c.stageIdentity) {
		return errFleetColdArchive
	}
	if action != "verify-backup" {
		if err := c.authorize(ctx, b, d, m, &out); err != nil {
			return err
		}
	}
	return json.NewEncoder(stdout).Encode(out)
}

func (c *fleetCold) capture(ctx context.Context, b fleet.Batch, stdout io.Writer) error {
	output, err := fleetAdminPath(c.witness, true)
	if err != nil {
		return errFleetPath
	}
	destination, err := pinFleetOutput(output)
	if err != nil {
		return errFleetPath
	}
	c.op = "witness"
	var w fleet.Witness
	if err := c.post(ctx, b, http.StatusOK, &w); err != nil {
		return errors.Join(err, errFleetWitness)
	}
	raw, err := json.Marshal(w)
	if err != nil || !w.Valid(b, time.Now()) || !destination.unchanged(true) || privatefile.WriteExclusive(output, raw) != nil || !destination.unchanged(false) || syncUpdateDir(filepath.Dir(output)) != nil {
		return errFleetWitness
	}
	return json.NewEncoder(stdout).Encode(map[string]any{"witness_sha256": w.Digest(), "sequence": w.Sequence, "issued": w.Issued, "expires": w.Issued + int64(fleet.WitnessLifetime/time.Second)})
}

func (c *fleetCold) authorize(ctx context.Context, b fleet.Batch, d fleetDevice, m siteManifest, out *fleetColdReport) error {
	raw, err := readFleetAdminFile(c.witness, 2048)
	var w fleet.Witness
	if err != nil || !decodeFleetJSON(raw, &w) || !w.Valid(b, time.Now()) || w.Digest() != c.pin || fleet.SHA256(raw) != c.pin {
		return errFleetWitness
	}
	if d.receipt.tag(c.node, c.identity) == d.receipt.MAC {
		return errFleetPath
	}
	if !fleetDirectoryUnchanged(d.root, c.stageIdentity) || c.action == "restore" && !c.nodeOutput.unchanged(true) ||
		c.action == "finish" && !fleetDirectoryUnchanged(c.node, c.nodeIdentity) {
		return errFleetPath
	}
	release, err := d.reserve()
	if err != nil {
		return err
	}
	defer release()
	c.op = "recover"
	req := fleet.Recovery{Batch: b, Witness: w, ID: c.id, Archive: c.confirm, Destination: fleet.SHA256([]byte(c.node)), Source: d.receipt.SHA256, Phase: "prepare"}
	var prepared fleet.RecoveryReply
	if c.action == "restore" {
		if err := c.post(ctx, req, http.StatusOK, &prepared); err != nil {
			return errors.Join(errFleetAuthority, err)
		}
		if prepared.ID != c.id || prepared.Version < 1 || prepared.State != "prepared" || prepared.Delivery != "" || prepared.Ticket == "" || prepared.Token == "" || prepared.Token == d.bundle.SensorToken {
			return errFleetAdminResponse
		}
		if err := c.stageReplacement(ctx, d, prepared.Token); err != nil {
			return err
		}
		prepared.Token = ""
	}
	// Normal serve/doctor/open require a separate approval receipt. Hold both
	// exclusive leases through the final queue, receipt and authority checks.
	target, err := openFleetTarget(c.node, c.identity, time.Now(), true)
	if err != nil || c.nodeIdentity == nil || !os.SameFile(c.nodeIdentity, target.directory) || !fleetReplacementMatches(d, target, req.Archive) {
		return errFleetPending
	}
	for _, role := range fleetRoles {
		release, err := target.lock(role)
		if err != nil {
			return err
		}
		defer release()
		if target.inspect(role) != nil {
			return errFleetPending
		}
	}
	files, err := target.coldInventory(ctx)
	if err != nil || files.Files[1] != m.Files[1] || files.Files[2] != m.Files[2] {
		return errFleetPending
	}
	if _, err := target.coldCheck(ctx); err != nil {
		return errFleetPending
	}
	if !target.unchanged() {
		return errFleetPending
	}
	req.Delivery = target.receipt.SHA256
	if c.action == "restore" {
		req.Phase, req.Ticket = "commit", prepared.Ticket
		var reply fleet.RecoveryReply
		if err := c.post(ctx, req, http.StatusOK, &reply); err != nil {
			return errors.Join(err, errFleetPending)
		}
		if reply.ID != c.id || reply.State != "active" || reply.Version != prepared.Version+1 || reply.Delivery != req.Delivery {
			return errFleetPending
		}
	}
	req.Phase, req.Ticket = "check", ""
	var current fleet.RecoveryReply
	if err := c.post(ctx, req, http.StatusOK, &current); err != nil {
		return errors.Join(err, errFleetPending)
	}
	if current.ID != c.id || current.Version < 2 || current.Delivery != req.Delivery || current.State != "active" {
		return errFleetPending
	}
	after, err := target.coldInventory(ctx)
	if err != nil || !files.unchanged(after) || !target.unchanged() || ctx.Err() != nil {
		return errFleetPending
	}
	for _, role := range fleetRoles {
		if target.inspect(role) != nil {
			return errFleetPending
		}
	}
	// Write the directory-bound grant last. Removing a file can never turn
	// an unapproved recovery into a runnable installation.
	approval := target.receipt.authorized(c.node, c.identity)
	if privatefile.WriteExclusive(filepath.Join(c.node, fleetAuthorized), []byte(approval)) != nil {
		return errFleetPending
	}
	target.approval = approval
	if syncUpdateDir(c.node) != nil || !target.unchanged() {
		return errFleetIO
	}
	out.Version, out.State, out.HostKey = current.Version, "authorized", target.receipt.HostKey
	return nil
}

func fleetReplacementMatches(source, target fleetDevice, archive string) bool {
	initial := source.receipt.Initial
	if initial == "" {
		initial = source.receipt.SHA256
	}
	return target.receipt.Archive == archive && target.receipt.Initial == initial && target.receipt.ID == source.receipt.ID &&
		target.receipt.Origin == source.receipt.Origin && target.receipt.SHA256 != source.receipt.SHA256 &&
		target.receipt.Installed == target.bundle.Created && target.receipt.HTTPPort == source.receipt.HTTPPort &&
		target.receipt.SSHPort == source.receipt.SSHPort && target.receipt.HostKey != source.receipt.HostKey &&
		target.bundle.BatchID == source.bundle.BatchID && target.bundle.Recipient == source.bundle.Recipient &&
		bytes.Equal(target.bundle.CA, source.bundle.CA) && target.bundle.SensorToken != source.bundle.SensorToken &&
		target.bundle.EvidenceKey == source.bundle.EvidenceKey && target.bundle.PrivacyKey == source.bundle.PrivacyKey &&
		target.bundle.CorrelationKey == source.bundle.CorrelationKey && target.bundle.PersonaSeed == source.bundle.PersonaSeed
}

// Nothing from the previous installation is executable. Generate a new
// SSH identity using the production constructor on an independent scratch
// database. Publish only complete queue files under a fail-closed marker.
func (c *fleetCold) stageReplacement(ctx context.Context, d fleetDevice, token string) error {
	if !fleetDirectoryUnchanged(d.root, c.stageIdentity) || !c.nodeOutput.unchanged(true) {
		return errFleetPath
	}
	now := time.Now()
	d.bundle.SensorToken = token
	d.bundle.Created = now.Unix()
	d.bundle.Expires = now.Add(10 * time.Minute).Unix()
	sealed, err := fleet.SealRecovery(d.bundle)
	if err != nil {
		return errFleetColdArchive
	}
	scratch := d
	scratch.root = filepath.Join(d.root, "new")
	if privatefile.Mkdir(scratch.root) != nil {
		return errFleetPath
	}
	if err := scratch.initRole(ctx, "terminal"); err != nil {
		return err
	}
	host, err := scratch.sshFingerprint()
	if err != nil || host == d.receipt.HostKey {
		return errFleetAuth
	}
	if os.Rename(filepath.Join(scratch.root, "terminal", fleetNodeHostKey), filepath.Join(d.root, "terminal", fleetNodeHostKey)) != nil {
		return errFleetIO
	}
	for _, role := range fleetRoles {
		dir := filepath.Join(d.root, role)
		if privatefile.WriteExclusive(filepath.Join(dir, "role.lock"), []byte(role+"\n")) != nil || syncUpdateDir(dir) != nil {
			return errFleetIO
		}
	}
	r := d.receipt
	if r.Initial == "" {
		r.Initial = r.SHA256
	}
	r.Installed, r.HostKey, r.Archive, r.SHA256 = d.bundle.Created, host, c.confirm, fleet.SHA256(sealed)
	r.MAC = r.tag(c.node, c.identity)
	encoded, err := json.Marshal(r)
	if err != nil || ctx.Err() != nil || !fleetDirectoryUnchanged(d.root, c.stageIdentity) {
		return errFleetPath
	}
	c.nodeIdentity, err = c.nodeOutput.mkdir(ctx)
	if err != nil {
		return errFleetPath
	}
	stable := func() bool {
		return c.nodeOutput.unchanged(false) && fleetDirectoryUnchanged(c.node, c.nodeIdentity) && fleetDirectoryUnchanged(d.root, c.stageIdentity)
	}
	if !stable() || privatefile.WriteExclusive(filepath.Join(c.node, fleetNodeManifest), encoded) != nil || !stable() ||
		privatefile.WriteExclusive(filepath.Join(c.node, fleetNodeBundle), sealed) != nil || syncUpdateDir(c.node) != nil {
		return errFleetIO
	}
	for _, role := range fleetRoles {
		if ctx.Err() != nil || !stable() || os.Rename(filepath.Join(d.root, role), filepath.Join(c.node, role)) != nil {
			return errFleetIO
		}
	}
	if !stable() || syncUpdateDir(c.node) != nil || syncUpdateDir(filepath.Dir(c.node)) != nil {
		return errFleetIO
	}
	return nil
}
