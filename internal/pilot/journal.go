package pilot

import (
	"bytes"
	"crypto/ed25519"
	"strconv"
	"time"
)

type Queue struct {
	State    string   `json:"state"`
	Pending  *int64   `json:"pending"`
	Recovery *Counter `json:"durable"`
}

type Counter struct {
	SinceUS int64 `json:"tracked_since_us"`
	Refused int64 `json:"capacity_refusals"`
}

type Device struct {
	Identity string `json:"member_binding"`
	HTTP     Queue  `json:"http"`
	SSH      Queue  `json:"ssh"`
}

type Observation struct {
	Control   string   `json:"control"`
	Reason    string   `json:"reason"`
	Free      *int64   `json:"free_bytes"`
	ElapsedMS int64    `json:"probe_ms"`
	Devices   []Device `json:"devices"`
	Limited   bool     `json:"reported_capacity_or_node_limit"`
}

func stateOK(s string) bool { return s == "ready" || s == "unavailable" || s == "unknown" }

func (o Observation) valid(p Plan, at int64) bool {
	if !stateOK(o.Control) || o.ElapsedMS < 0 || o.ElapsedMS > 60000 || o.Free != nil && *o.Free < 0 {
		return false
	}
	switch o.Reason {
	case "ok":
		if len(o.Devices) != p.Spec.Nodes {
			return false
		}
	case "inactive", "unavailable", "clock", "stale", "role_unconfirmed", "incomplete", "unauthorized", "invalid_response", "tls", "configuration", "membership", "version", "superseded":
		if o.Control != "unknown" || len(o.Devices) != 0 {
			return false
		}
	default:
		return false
	}
	previous := ""
	for _, d := range o.Devices {
		if !hexID(d.Identity, 32) || d.Identity <= previous {
			return false
		}
		previous = d.Identity
		for _, q := range []Queue{d.HTTP, d.SSH} {
			if !stateOK(q.State) || q.Pending != nil && (*q.Pending < 0 || *q.Pending > 200000) || q.State == "ready" && (q.Pending == nil || *q.Pending != 0) {
				return false
			}
			if c := q.Recovery; c != nil && (c.SinceUS <= 0 || c.SinceUS > (at+120)*1e6 || c.Refused < 0 || c.Refused > 1<<52) {
				return false
			}
		}
	}
	return true
}

type Record struct {
	Format    string      `json:"format"`
	Plan      string      `json:"plan_sha256"`
	Previous  string      `json:"previous"`
	Candidate string      `json:"candidate_sha256"`
	Source    string      `json:"source_binding"`
	Slot      int         `json:"slot"`
	At        int64       `json:"observed_utc"`
	Probe     Observation `json:"observation"`
}
type Day struct {
	Number  int
	Records []Record
	Head    string
}

func ReadDay(p Plan, pin string, day int, raw []byte) (Day, error) {
	if p.validate() != nil || !hexID(pin, 64) || day < 1 || day > Days || len(raw) > MaxDayBytes || len(raw) > 0 && raw[len(raw)-1] != '\n' {
		return Day{}, ErrHistory
	}
	d := Day{Number: day, Head: Digest([]byte("sahara/pilot/day/v1/" + pin + "/" + strconv.Itoa(day)))}
	last := (day-1)*p.SamplesPerDay() - 1
	now := time.Now().Unix()
	for len(raw) > 0 {
		line, rest, ok := bytes.Cut(raw, []byte{'\n'})
		if !ok || len(line) == 0 || len(line) > MaxLineBytes || len(d.Records) >= p.SamplesPerDay() {
			return Day{}, ErrHistory
		}
		r, err := authenticated[Record](line, p.Observer)
		if err != nil || r.Format != "sahara-pilot-sample-v1" || r.Plan != pin || r.Previous != d.Head ||
			r.Slot <= last || r.Slot >= day*p.SamplesPerDay() || p.Slot(r.At) != r.Slot || r.At < p.Created || r.At > now ||
			r.Candidate != p.Spec.Candidate || r.Source != p.Profile || !r.Probe.valid(p, r.At) {
			return Day{}, ErrHistory
		}
		last = r.Slot
		d.Head = Digest(line)
		d.Records = append(d.Records, r)
		raw = rest
	}
	return d, nil
}

// A sample can only be signed in the slot in which its probe started and
// finished. There is deliberately no import or timestamp override command.
func NewSample(p Plan, pin string, d Day, slot int, o Observation, key ed25519.PrivateKey) ([]byte, error) {
	at := time.Now().Unix()
	if p.Slot(at) != slot || slot < 0 || d.Number != slot/p.SamplesPerDay()+1 {
		return nil, ErrWindow
	}
	if len(d.Records) > 0 && slot <= d.Records[len(d.Records)-1].Slot {
		return nil, ErrSlot
	}
	if len(key) != ed25519.PrivateKeySize || !key.Public().(ed25519.PublicKey).Equal(p.Observer) || !o.valid(p, at) {
		return nil, ErrHistory
	}
	r := Record{Format: "sahara-pilot-sample-v1", Plan: pin, Previous: d.Head, Candidate: p.Spec.Candidate, Source: p.Profile, Slot: slot, At: at, Probe: o}
	line, err := sign(r, key)
	if err != nil || len(line) > MaxLineBytes {
		return nil, ErrHistory
	}
	return append(line, '\n'), nil
}

type Receipt struct {
	Format  string        `json:"format"`
	Plan    string        `json:"plan_sha256"`
	Day     int           `json:"day"`
	Count   int           `json:"count"`
	Head    string        `json:"head"`
	At      int64         `json:"reviewed_utc"`
	Metrics *Measurements `json:"measurements,omitempty"`
}

func (r Receipt) valid(p Plan, pin string, d Day, now int64) bool {
	if r.Format != "sahara-pilot-witness-v1" || r.Plan != pin || r.Day != d.Number || r.Day < 0 || r.Day > Days || r.At < p.Created || r.At > now {
		return false
	}
	if r.Day == 0 {
		return r.Metrics == nil && r.Count == 0 && r.Head == pin && (r.At < p.Spec.Start || p.Spec.Scope == "synthetic" && r.At < p.Spec.Start+DaySeconds)
	}
	if r.Metrics != nil && !r.Metrics.valid(p, pin, r.Day) {
		return false
	}
	end := p.Spec.Start + int64(r.Day)*DaySeconds
	return r.Head == d.Head && r.Count == len(d.Records) && r.At >= end && r.At < end+DaySeconds
}

func Witness(p Plan, pin string, d Day, key ed25519.PrivateKey) ([]byte, error) {
	return WitnessWithMetrics(p, pin, d, key, nil)
}

func WitnessWithMetrics(p Plan, pin string, d Day, key ed25519.PrivateKey, metrics *Measurements) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize || !key.Public().(ed25519.PublicKey).Equal(p.Reviewer) {
		return nil, ErrTrust
	}
	r := Receipt{Format: "sahara-pilot-witness-v1", Plan: pin, Day: d.Number, Count: len(d.Records), Head: d.Head, At: time.Now().Unix()}
	r.Metrics = metrics
	if metrics != nil && !metrics.valid(p, pin, d.Number) {
		return nil, ErrPolicy
	}
	if d.Number == 0 {
		r.Head = pin
	}
	if !r.valid(p, pin, d, r.At) {
		return nil, ErrWindow
	}
	return sign(r, key)
}

func VerifyWitness(p Plan, pin string, d Day, raw []byte) error {
	r, err := authenticated[Receipt](raw, p.Reviewer)
	if err != nil || !r.valid(p, pin, d, time.Now().Unix()) {
		return ErrTrust
	}
	return nil
}

// EqualPlanKey checks a DER-decoded key against an independently pinned
// plan without copying secrets into the plan or any probe output.
func (p Plan) EqualPlanKey(priv ed25519.PrivateKey, review bool) bool {
	if len(priv) != ed25519.PrivateKeySize {
		return false
	}
	pub := p.Observer
	if review {
		pub = p.Reviewer
	}
	return pub.Equal(priv.Public())
}
