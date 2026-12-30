// Package worldruntime coordinates registered local synthetic business
// applications. It owns their listener lifecycles, not their business state.
package worldruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

const (
	MaxInstances = 32
	MaxRunning   = 8
	MaxLease     = 24 * time.Hour
	MaxPlanBytes = 64 << 10
)

var (
	ErrPlanConflict     = errors.New("runtime plan or controller generation conflict")
	ErrControllerFenced = errors.New("runtime controller epoch was fenced")
	ErrWorldRollback    = errors.New("runtime world proof is older or diverges from the durable watermark")
	ErrRuntime          = errors.New("local resource runtime invariant failed")
	instanceID          = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
)

type Instance struct {
	ID            string `json:"id"`
	ResourceID    string `json:"resource_id"`
	WorldID       string `json:"world_id"`
	GenesisSHA256 string `json:"genesis_sha256"`
	Desired       string `json:"desired"`
	Priority      int    `json:"priority"`
}

type Plan struct {
	Version          int        `json:"version"`
	Generation       int64      `json:"generation"`
	CatalogSHA256    string     `json:"catalog_sha256"`
	ExecutableSHA256 string     `json:"executable_sha256"`
	ExpiresUnix      int64      `json:"expires_unix_seconds"`
	MaxRunning       int        `json:"max_running"`
	Instances        []Instance `json:"instances"`
}

type PreparedPlan struct {
	Plan   Plan   `json:"plan"`
	SHA256 string `json:"sha256"`
}

func validID(value string) bool {
	return len(value) >= 1 && len(value) <= 48 && instanceID.MatchString(value)
}

func validHash(value string) bool {
	decoded, err := hex.DecodeString(value)
	return len(decoded) == sha256.Size && err == nil && hex.EncodeToString(decoded) == value
}

func strictJSON(raw []byte, target any) error {
	if len(raw) == 0 || len(raw) > MaxPlanBytes || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return errors.New("invalid bounded runtime JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("invalid typed runtime JSON")
	}
	return nil
}

// DecodePlan also requires exactly the registered field names, including zero
// priority. Go's ordinary JSON decoder alone accepts case aliases and omissions.
func DecodePlan(raw []byte) (Plan, error) {
	var plan Plan
	var fields map[string]json.RawMessage
	if err := strictJSON(raw, &plan); err != nil || json.Unmarshal(raw, &fields) != nil ||
		!exactFields(fields, "version", "generation", "catalog_sha256", "executable_sha256", "expires_unix_seconds", "max_running", "instances") {
		return Plan{}, errors.New("invalid runtime plan fields")
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(fields["instances"], &rows) != nil || rows == nil {
		return Plan{}, errors.New("runtime instances must be an array")
	}
	for _, row := range rows {
		if !exactFields(row, "id", "resource_id", "world_id", "genesis_sha256", "desired", "priority") {
			return Plan{}, errors.New("invalid runtime instance fields")
		}
	}
	prepared, err := Prepare(plan)
	return prepared.Plan, err
}

func exactFields(fields map[string]json.RawMessage, names ...string) bool {
	if len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		raw, ok := fields[name]
		if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return false
		}
	}
	return true
}

func Prepare(plan Plan) (PreparedPlan, error) {
	if plan.Version != 1 || plan.Generation < 1 || plan.Generation > 1_000_000 || !validHash(plan.CatalogSHA256) || !validHash(plan.ExecutableSHA256) || plan.ExpiresUnix <= 0 || plan.MaxRunning < 1 || plan.MaxRunning > MaxRunning || plan.Instances == nil || len(plan.Instances) > MaxInstances {
		return PreparedPlan{}, errors.New("runtime plan exceeds its version, lease, or slot bounds")
	}
	plan.Instances = slices.Clone(plan.Instances)
	slices.SortFunc(plan.Instances, func(a, b Instance) int { return strings.Compare(a.ID, b.ID) })
	worldIDs := map[string]bool{}
	for i, row := range plan.Instances {
		if !validID(row.ID) || !validID(row.ResourceID) || !validID(row.WorldID) || !strings.HasPrefix(row.WorldID, "world-") || !validHash(row.GenesisSHA256) ||
			row.Desired != "running" && row.Desired != "stopped" || row.Priority < 0 || row.Priority > 100 || worldIDs[row.WorldID] || i > 0 && plan.Instances[i-1].ID == row.ID {
			return PreparedPlan{}, errors.New("invalid or duplicate runtime instance identity")
		}
		worldIDs[row.WorldID] = true
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return PreparedPlan{}, err
	}
	return PreparedPlan{Plan: plan, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}, nil
}

// Application is an explicit adapter for one shipped synthetic domain.
// VerifyAuditor verifies both the real role and the durable world history.
type Application struct {
	VerifyAuditor func(context.Context, world.LedgerCredential) (world.LedgerVerification, error)
	VerifyPrefix  func(context.Context, world.LedgerCredential, world.LedgerVerification) error
	Listen        func(string) (*world.LedgerHTTPServer, error)
	Close         func() error
}

type OpenApplication func(context.Context, string, string) (Application, error)

type Registry struct {
	CatalogSHA256    string
	ExecutableSHA256 string
	Resources        map[string]bool
	Open             OpenApplication
}

func (registry Registry) Validate(plan Plan, now time.Time) error {
	if registry.Open == nil || plan.CatalogSHA256 != registry.CatalogSHA256 || plan.ExecutableSHA256 != registry.ExecutableSHA256 {
		return errors.New("runtime plan does not match the running catalog and executable")
	}
	if plan.ExpiresUnix <= now.Unix() || !time.Unix(plan.ExpiresUnix, 0).Before(now.Add(MaxLease+time.Second)) {
		return errors.New("runtime plan lease is expired or exceeds the permitted duration")
	}
	for _, row := range plan.Instances {
		if !registry.Resources[row.ResourceID] {
			return errors.New("runtime plan references an unregistered application")
		}
	}
	return nil
}

// OpenInstance uses only private directories derived from the validated stable
// instance ID. The credential stays in memory and in its owner-provided file.
func (registry Registry) OpenInstance(ctx context.Context, root string, row Instance) (Application, world.LedgerCredential, world.LedgerVerification, error) {
	var credential world.LedgerCredential
	var proof world.LedgerVerification
	if !validID(row.ID) || !registry.Resources[row.ResourceID] {
		return Application{}, credential, proof, ErrRuntime
	}
	base := filepath.Join(root, "worlds", row.ID)
	state := filepath.Join(base, "state")
	for _, directory := range []string{root, filepath.Join(root, "worlds"), base, state} {
		if err := privatefile.CheckDirectory(directory); err != nil {
			return Application{}, credential, proof, errors.New("runtime instance directory is missing or not private")
		}
	}
	path := filepath.Join(base, "auditor.json")
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > 1024 {
		return Application{}, credential, proof, errors.New("runtime auditor credential is missing or not private")
	}
	file, err := os.Open(path)
	if err != nil {
		return Application{}, credential, proof, errors.New("runtime auditor credential is unreadable")
	}
	opened, statErr := file.Stat()
	raw, readErr := io.ReadAll(io.LimitReader(file, 1025))
	closeErr := file.Close()
	var fields map[string]json.RawMessage
	if statErr != nil || !os.SameFile(info, opened) || readErr != nil || closeErr != nil || len(raw) > 1024 || strictJSON(raw, &credential) != nil || json.Unmarshal(raw, &fields) != nil || !exactFields(fields, "actor", "token") {
		return Application{}, world.LedgerCredential{}, proof, errors.New("runtime auditor credential is invalid")
	}
	app, err := registry.Open(ctx, row.ResourceID, state)
	if err != nil || app.VerifyAuditor == nil || app.VerifyPrefix == nil || app.Listen == nil || app.Close == nil {
		if app.Close != nil {
			_ = app.Close()
		}
		return Application{}, world.LedgerCredential{}, proof, errors.New("runtime domain application cannot open its private state")
	}
	proof, err = app.VerifyAuditor(ctx, credential)
	if err != nil || !matchesProof(row, proof) {
		_ = app.Close()
		return Application{}, world.LedgerCredential{}, world.LedgerVerification{}, errors.New("runtime auditor role, world identity or history validation failed")
	}
	return app, credential, proof, nil
}

func matchesProof(row Instance, proof world.LedgerVerification) bool {
	return proof.WorldID == row.WorldID && proof.GenesisSHA256 == row.GenesisSHA256 && proof.Revision >= 0 && proof.Events == proof.Revision && validHash(proof.StateSHA256) && validHash(proof.HeadSHA256)
}

func (registry Registry) Review(ctx context.Context, root string, plan Plan, now time.Time) (PreparedPlan, error) {
	prepared, err := Prepare(plan)
	if err != nil {
		return PreparedPlan{}, err
	}
	if err := registry.Validate(prepared.Plan, now); err != nil {
		return PreparedPlan{}, err
	}
	for _, row := range prepared.Plan.Instances {
		app, _, _, err := registry.OpenInstance(ctx, root, row)
		if err != nil {
			return PreparedPlan{}, fmt.Errorf("instance %s: %w", row.ID, err)
		}
		if err := app.Close(); err != nil {
			return PreparedPlan{}, errors.New("runtime review could not close domain state")
		}
	}
	return prepared, nil
}

// Selection schedules only requested running applications. A slot represents
// one actual listener; no CPU or memory entitlement is inferred from this cap.
func Selection(plan Plan) map[string]bool {
	rows := slices.Clone(plan.Instances)
	slices.SortFunc(rows, func(a, b Instance) int {
		if a.Priority != b.Priority {
			return b.Priority - a.Priority
		}
		return strings.Compare(a.ID, b.ID)
	})
	selected := map[string]bool{}
	for _, row := range rows {
		if row.Desired == "running" && len(selected) < plan.MaxRunning {
			selected[row.ID] = true
		}
	}
	return selected
}
