package quarantine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

const sampleText = "completely synthetic document for an offline handling exercise\n"

type exercise struct {
	t                                   *testing.T
	now                                 time.Time
	root, key, input, event, head, item string
}

func newExercise(t *testing.T) *exercise {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"keys", "inbox"} {
		if err = privatefile.Mkdir(filepath.Join(base, dir)); err != nil {
			t.Fatal(err)
		}
	}
	f := &exercise{t: t, now: time.Date(2026, 1, 3, 15, 16, 17, 23, time.UTC), root: filepath.Join(base, "vault"),
		key: filepath.Join(base, "keys", "one.qkey"), input: filepath.Join(base, "inbox", "approved.sample"), event: uuid.NewString()}
	if err = privatefile.WriteExclusive(f.input, []byte(sampleText)); err != nil {
		t.Fatal(err)
	}
	r := f.ok(f.request("init"))
	if r.Retained != 0 || r.Capacity != 1<<20 || r.Retention != 2 || !pin(r.Head) || !id(r.Vault) {
		t.Fatal("init")
	}
	return f
}

func (f *exercise) request(action string) Request {
	q := Request{Action: action, Directory: f.root, Key: f.key, Head: f.head}
	switch action {
	case "init":
		q.Head = ""
		q.CapacityMiB = 1
		q.RetentionDays = 2
	case "list":
		q.Filter = "all"
		q.Limit = 2
	case "import":
		q.Input = f.input
		q.EventID = f.event
		q.SHA256 = digest([]byte(sampleText))
	case "show", "hold", "unhold", "review", "expire":
		q.ID = f.item
	}
	if action == "review" {
		q.Review = "inconclusive"
	}
	if action == "expire" {
		q.SHA256 = digest([]byte(sampleText))
	}
	return q
}

func (f *exercise) clock() time.Time { return f.now }
func (f *exercise) ok(q Request) Report {
	f.t.Helper()
	r, err := run(f.t.Context(), q, f.clock)
	if err != nil {
		f.t.Fatalf("%s failed: %v", q.Action, err)
	}
	if !pin(r.Head) || r.Action != q.Action || r.BodiesVerified != r.Retained || (r.Head == f.head) != q.readonly() {
		f.t.Fatal("invalid report")
	}
	f.head = r.Head
	if r.Sample != nil {
		f.item = r.Sample.ID
	}
	return r
}
func (f *exercise) fails(q Request, want error) {
	f.t.Helper()
	r, err := run(f.t.Context(), q, f.clock)
	if !errors.Is(err, want) || r.Head != "" || r.Sample != nil {
		f.t.Fatalf("expected %s to refuse with %v, got %v", q.Action, want, err)
	}
}

func TestQuarantineLifecycle(t *testing.T) {
	f := newExercise(t)
	original := f.request("import")
	r := f.ok(original)
	if r.Sample == nil || r.Sample.ID == f.event || r.Sample.Review != "pending" || r.Sample.Shape != "utf8_without_nul" ||
		r.Sample.EventID != f.event || r.Sample.Bytes != int64(len(sampleText)) || r.Pending != 1 {
		t.Fatal("import")
	}
	f.fails(original, ErrChanged)
	f.fails(f.request("import"), ErrDuplicate)
	f.fails(f.request("expire"), ErrRetain)
	f.now = f.now.Add(-time.Second)
	f.fails(f.request("verify"), ErrTime)
	f.now = r.Sample.Due
	f.fails(f.request("expire"), ErrRetain)
	f.ok(f.request("hold"))
	f.fails(f.request("hold"), ErrState)
	r = f.ok(f.request("review"))
	if r.Held != 1 || r.Due != 1 || r.Eligible != 0 || r.Pending != 0 {
		t.Fatal("held")
	}
	f.fails(f.request("review"), ErrState)
	f.fails(f.request("expire"), ErrRetain)
	q := f.request("review")
	q.Review = "benign"
	f.ok(q)
	f.ok(f.request("unhold"))
	f.fails(f.request("unhold"), ErrState)
	wrong := f.request("expire")
	wrong.SHA256 = digest([]byte("another file"))
	f.fails(wrong, ErrState)
	if r = f.ok(f.request("show")); len(r.History) != 5 || !r.Sample.Eligible || r.Sample.Revision != 5 || r.Eligible != 1 || r.Held != 0 {
		t.Fatal("history")
	}
	r = f.ok(f.request("expire"))
	if r.Retained != 0 || r.RetainedBytes != 0 || r.Expired != 1 || !r.Sample.Expired || r.Sample.Revision != 6 {
		t.Fatal("expiry")
	}
	for _, a := range []string{"review", "hold", "expire"} {
		f.fails(f.request(a), ErrState)
	}
	before := f.item
	f.ok(f.request("import"))
	if before == f.item {
		t.Fatal("reused ID")
	}
	if raw, err := os.ReadFile(f.input); err != nil || !bytes.Equal(raw, []byte(sampleText)) {
		t.Fatal("changed original")
	}
	stored, err := os.ReadFile(filepath.Join(f.root, FileName))
	if err != nil {
		t.Fatal(err)
	}
	keyRaw, err := os.ReadFile(f.key)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{sampleText, f.event, f.item, original.SHA256, f.key, f.input, string(keyRaw), "inconclusive"} {
		if bytes.Contains(stored, []byte(v)) {
			t.Fatal("cleartext in database")
		}
	}
}

func TestQuarantineSelectionAndPagination(t *testing.T) {
	f := newExercise(t)
	var ids []string
	for i := 0; i < 3; i++ {
		f.event = uuid.NewString()
		res := f.ok(f.request("import"))
		ids = append(ids, res.Sample.ID)
		f.now = f.now.Add(time.Hour)
	}
	event := f.event
	f.ok(f.request("review"))
	f.ok(f.request("hold"))
	f.now = f.now.Add(47 * time.Hour)
	q := f.request("list")
	r := f.ok(q)
	if r.Matches != 3 || len(r.Items) != 2 || r.Items[0].ID != ids[2] || r.Items[1].ID != ids[1] || r.NextOffset != 2 || r.AsOf == nil {
		t.Fatal("first page")
	}
	q.Offset = r.NextOffset
	f.fails(q, ErrRequest)
	q.AsOf = *r.AsOf
	f.now = f.now.Add(time.Hour)
	page := f.ok(q)
	if page.NextOffset != 0 || len(page.Items) != 1 || page.Items[0].ID != ids[0] || !page.AsOf.Equal(*r.AsOf) {
		t.Fatal("last page")
	}
	for filter, want := range map[string]int{"retained": 3, "pending": 2, "held": 1, "due": 3, "eligible": 0, "expired": 0} {
		sel := f.request("list")
		sel.Filter = filter
		if r := f.ok(sel); r.Matches != want {
			t.Fatalf("filter %s = %d", filter, r.Matches)
		}
	}
	one := f.request("list")
	one.EventID = event
	one.SHA256 = digest([]byte(sampleText))
	if r := f.ok(one); r.Matches != 1 || r.Items[0].ID != ids[2] {
		t.Fatal("event filter")
	}
	one.SHA256 = digest([]byte("other"))
	if r := f.ok(one); r.Matches != 0 || len(r.Items) != 0 {
		t.Fatal("digest filter")
	}
	f.ok(f.request("unhold"))
	f.fails(q, ErrChanged)
	sel := f.request("list")
	sel.Filter = "eligible"
	if r := f.ok(sel); r.Matches != 1 || r.Items[0].ID != ids[2] {
		t.Fatal("due after release")
	}
}

func TestQuarantineInputLimitsAndConcurrency(t *testing.T) {
	f := newExercise(t)
	q := f.request("import")
	q.SHA256 = strings.Repeat("0", 64)
	f.fails(q, ErrDigest)
	for i, content := range [][]byte{nil, bytes.Repeat([]byte("a"), MaxFile+1), bytes.Repeat([]byte("b"), (1<<20)+1), {255, 1}, {0, 3}} {
		large := f.request("import")
		large.SHA256 = digest(content)
		large.Input = filepath.Join(filepath.Dir(f.input), uuid.NewString()+".sample")
		if err := privatefile.WriteExclusive(large.Input, content); err != nil {
			t.Fatal(err)
		}
		switch i {
		case 0, 1:
			f.fails(large, ErrDigest)
		case 2:
			f.fails(large, ErrCapacity)
		default:
			want := []string{"other_bytes", "contains_nul"}[i-3]
			if got := f.ok(large); got.Sample.Shape != want {
				t.Fatal("shape")
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r, err := run(ctx, f.request("hold"), f.clock); !errors.Is(err, context.Canceled) || r.Head != "" {
		t.Fatal("cancellation")
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	outcomes := make([]error, 2)
	for i, a := range []string{"review", "hold"} {
		q := f.request(a)
		wg.Go(func() { <-start; _, outcomes[i] = run(t.Context(), q, f.clock) })
	}
	close(start)
	wg.Wait()
	if (outcomes[0] == nil) == (outcomes[1] == nil) {
		t.Fatalf("expected exactly one concurrent operation: %v", outcomes)
	}
	for _, e := range outcomes {
		if !slices.Contains([]error{nil, ErrChanged, ErrPrivate, ErrUnavailable}, e) {
			t.Fatal(e)
		}
	}
	f.fails(f.request("verify"), ErrChanged)
	latest := f.request("verify")
	latest.Head = ""
	r, err := run(t.Context(), latest, f.clock)
	if err != nil || r.LedgerEntries != 4 || r.Retained != 2 {
		t.Fatalf("inconsistent final state: %v", err)
	}
}

func TestQuarantineRejectsCorruption(t *testing.T) {
	for name, change := range map[string]string{
		"damaged_receipt":   "UPDATE journal SET sealed='damaged' WHERE seq=2",
		"reordered_receipt": "UPDATE journal SET sealed=(SELECT sealed FROM journal WHERE seq=1) WHERE seq=2",
		"missing_receipt":   "DELETE FROM journal WHERE seq=2",
		"missing_content":   "DELETE FROM bodies",
		"orphan":            "INSERT INTO bodies SELECT 40,sealed FROM bodies",
		"changed_body":      "UPDATE bodies SET sealed=sealed||'x'",
		"wrong_schema":      "CREATE TABLE unrelated(value TEXT)",
		"other_version":     "PRAGMA user_version=2",
	} {
		t.Run(name, func(t *testing.T) {
			f := newExercise(t)
			f.ok(f.request("import"))
			f.ok(f.request("hold"))
			db, err := open(filepath.Join(f.root, FileName), false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.ExecContext(t.Context(), change); err != nil {
				t.Fatal(err)
			}
			if db.Close() != nil {
				t.Fatal("close")
			}
			f.fails(f.request("verify"), ErrInvalid)
			f.fails(f.request("review"), ErrInvalid)
		})
	}
}

func TestQuarantinePrivateMaterial(t *testing.T) {
	f := newExercise(t)
	f.fails(f.request("init"), ErrPrivate)
	q := f.request("import")
	q.Input = filepath.Join(filepath.Dir(f.key), "unrelated.sample")
	f.fails(q, ErrPrivate)
	q = f.request("import")
	q.Input = f.key
	f.fails(q, ErrPrivate)
	q = f.request("import")
	q.Input = filepath.Join(filepath.Dir(f.input), "alias.sample")
	if err := os.Link(f.input, q.Input); err == nil {
		f.fails(q, ErrPrivate)
	}
	q = f.request("verify")
	raw, err := os.ReadFile(f.key)
	if err != nil {
		t.Fatal(err)
	}
	var k keyFile
	if json.Unmarshal(raw, &k) != nil {
		t.Fatal("key")
	}
	fresh, err := generateKey()
	if err != nil {
		t.Fatal(err)
	}
	var other keyFile
	if json.Unmarshal(fresh, &other) != nil {
		t.Fatal("key")
	}
	k.Body = other.Body
	mixed, _ := json.Marshal(k)
	for _, v := range [][]byte{fresh, mixed, append(raw, '\n')} {
		q.Key = filepath.Join(filepath.Dir(f.key), uuid.NewString()+".qkey")
		if privatefile.WriteExclusive(q.Key, v) != nil {
			t.Fatal("key fixture")
		}
		f.fails(q, ErrInvalid)
	}
	if err := privatefile.WriteExclusive(filepath.Join(f.root, "other"), []byte("unused")); err != nil {
		t.Fatal(err)
	}
	f.fails(f.request("verify"), ErrPrivate)
}
