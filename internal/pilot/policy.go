// Package pilot verifies a 30-day observation schedule. It has no network,
// filesystem or service management authority. It does not infer continuous
// availability between probes or authenticate the physical deployment.
package pilot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	Days         = 30
	DaySeconds   = 86400
	MaxNodes     = 32
	MaxDayBytes  = 8 << 20
	MaxLineBytes = 24 << 10
	SpecFormat   = "sahara-pilot-spec-v1"
)

var (
	ErrPolicy  = errors.New("invalid 30-day pilot plan, candidate, topology, budgets, or independent key")
	ErrTrust   = errors.New("pilot signature, approval, plan pin or custody evidence could not be verified")
	ErrWindow  = errors.New("outside the authorized observation or independent review window")
	ErrHistory = errors.New("pilot record is inconsistent, out of order, changed or from another plan")
	ErrSlot    = errors.New("slot already sampled or clock moved backwards")
)

type Maintenance struct {
	First int `json:"first_slot"`
	End   int `json:"end_slot_exclusive"`
}

type Spec struct {
	Format        string        `json:"format"`
	Site          string        `json:"site"`
	Scope         string        `json:"scope"`
	Topology      string        `json:"topology"`
	Nodes         int           `json:"nodes"`
	Start         int64         `json:"start_utc"`
	Step          int           `json:"slot_seconds"`
	MaxDown       int           `json:"max_unplanned_slots"`
	MaxUnknown    int           `json:"max_unknown_slots"`
	MaxRefused    int64         `json:"max_capacity_refusals"`
	Maintenance   []Maintenance `json:"maintenance"`
	Candidate     string        `json:"candidate_sha256"`
	Configuration string        `json:"deployment_manifest_sha256"`
	Authorization string        `json:"authorization_sha256"`
	Objectives    *Objectives   `json:"objectives,omitempty"`
}

type Plan struct {
	Format   string            `json:"format"`
	Spec     Spec              `json:"spec"`
	Created  int64             `json:"created_utc"`
	Version  string            `json:"observer_version"`
	Schema   int               `json:"observer_schema"`
	Profile  string            `json:"source_binding"`
	Observer ed25519.PublicKey `json:"observer"`
	Reviewer ed25519.PublicKey `json:"reviewer"`
}

func Digest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func hexID(value string, n int) bool {
	if len(value) != n || value == strings.Repeat("0", n) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && value == strings.ToLower(value)
}
func (p Plan) SamplesPerDay() int { return DaySeconds / p.Spec.Step }
func (p Plan) End() int64         { return p.Spec.Start + Days*DaySeconds }
func (p Plan) Slot(at int64) int {
	if at < p.Spec.Start || at >= p.End() {
		return -1
	}
	return int((at - p.Spec.Start) / int64(p.Spec.Step))
}

func (p Plan) validate() error {
	s := p.Spec
	if s.Objectives != nil && !s.Objectives.valid(s.Site) {
		return ErrPolicy
	}
	if p.Format != "sahara-pilot-plan-v1" || s.Format != SpecFormat || !hexID(s.Site, 32) ||
		(s.Scope != "field" && s.Scope != "synthetic") || (s.Topology != "personal" && s.Topology != "single" && s.Topology != "split") ||
		s.Nodes < 1 || s.Nodes > MaxNodes || s.Topology != "split" && s.Nodes != 1 ||
		p.Created <= 0 || s.Start <= 0 || s.Start > 4102444800 || s.Start%DaySeconds != 0 || s.Start > p.Created+90*DaySeconds ||
		s.Scope == "field" && s.Start <= p.Created || s.Scope == "synthetic" && s.Start+DaySeconds <= p.Created ||
		(s.Step != 300 && s.Step != 900) || s.MaxDown < 0 || s.MaxUnknown < 0 || s.MaxRefused < 0 || s.MaxRefused > 1<<52 ||
		len(s.Maintenance) > 120 || s.Maintenance == nil || !hexID(s.Candidate, 64) || !hexID(s.Configuration, 64) || !hexID(s.Authorization, 64) ||
		len(p.Version) == 0 || len(p.Version) > 64 || p.Schema < 1 || !hexID(p.Profile, 64) ||
		len(p.Observer) != ed25519.PublicKeySize || len(p.Reviewer) != ed25519.PublicKeySize || p.Observer.Equal(p.Reviewer) {
		return ErrPolicy
	}
	total := p.SamplesPerDay() * Days
	left, previous := total, 0
	for _, w := range s.Maintenance {
		if w.First < previous || w.End <= w.First || w.End > total {
			return ErrPolicy
		}
		left -= w.End - w.First
		previous = w.End
	}
	if left < 1 || s.MaxDown >= left || s.MaxUnknown >= left-s.MaxDown {
		return ErrPolicy
	}
	return nil
}

type envelope[T any] struct {
	Body      T      `json:"body"`
	Signature []byte `json:"signature"`
}

func sign[T any](value T, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, ErrTrust
	}
	b, err := json.Marshal(value)
	if err != nil {
		return nil, ErrTrust
	}
	return json.Marshal(envelope[T]{value, ed25519.Sign(key, b)})
}
func authenticated[T any](raw []byte, key ed25519.PublicKey) (T, error) {
	var e envelope[T]
	var empty T
	if len(raw) == 0 || len(raw) > MaxLineBytes || len(key) != ed25519.PublicKeySize || json.Unmarshal(raw, &e) != nil {
		return empty, ErrTrust
	}
	encoded, err := json.Marshal(e)
	if err != nil || !bytes.Equal(encoded, raw) {
		return empty, ErrTrust
	}
	body, err := json.Marshal(e.Body)
	if err != nil || !ed25519.Verify(key, body, e.Signature) {
		return empty, ErrTrust
	}
	return e.Body, nil
}

func Create(spec Spec, version string, schema int, profile string, observer ed25519.PrivateKey, reviewer ed25519.PublicKey) ([]byte, error) {
	if len(observer) != ed25519.PrivateKeySize {
		return nil, ErrPolicy
	}
	p := Plan{Format: "sahara-pilot-plan-v1", Spec: spec, Created: time.Now().Unix(), Version: version, Schema: schema, Profile: profile,
		Observer: observer.Public().(ed25519.PublicKey), Reviewer: reviewer}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return sign(p, observer)
}

func Open(raw []byte, pin string) (Plan, error) {
	var e envelope[Plan]
	if len(raw) > MaxLineBytes || Digest(raw) != pin || json.Unmarshal(raw, &e) != nil {
		return Plan{}, ErrTrust
	}
	p, err := authenticated[Plan](raw, e.Body.Observer)
	if err != nil || p.validate() != nil || p.Created > time.Now().Unix() {
		return Plan{}, ErrPolicy
	}
	return p, nil
}
