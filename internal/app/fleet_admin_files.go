package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const fleetAdminManifest = "batch.fleet.json"

var (
	errFleetAdminPath = errors.New("expected private local paths outside managed state and other batches, prepare requires a new output directory")
	errFleetAdminIO   = errors.New("could not publish and verify all fleet files, keep any partial output private and do not activate it")
)

// Hand-written plans omit the independently configured origin and CA.
type fleetPlanInput struct {
	Format  string         `json:"format"`
	Minutes int            `json:"minutes"`
	Nodes   []fleet.Target `json:"nodes"`
}

// Compare parsed members to the typed wire form. Reject case-folded aliases,
// nulls, missing fields and unknown members, but accept any key order.
func decodeFleetJSON(data []byte, dst any) bool {
	if !utf8.Valid(data) || canonical.ValidateUniqueJSONKeys(data) != nil || json.Unmarshal(data, dst) != nil {
		return false
	}
	canonicalData, err := json.Marshal(dst)
	if err != nil {
		return false
	}
	read := func(b []byte) any {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var obj any
		_ = d.Decode(&obj) // both documents have already been decoded or marshaled
		return obj
	}
	return reflect.DeepEqual(read(data), read(canonicalData))
}

func fleetAdminPath(name string, newOnly bool) (string, error) {
	path, err := fleetPath(name, newOnly)
	if err != nil {
		return "", errFleetAdminPath
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, fleetAdminManifest)); !errors.Is(err, os.ErrNotExist) {
			return "", errFleetAdminPath
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return path, nil
}

func readFleetAdminFile(name string, limit int64) ([]byte, error) {
	path, err := fleetAdminPath(name, false)
	if err != nil {
		return nil, err
	}
	raw, err := readUpdateFile(path, limit)
	if err != nil {
		return nil, errFleetAdminPath
	}
	return raw, nil
}

func fleetDirectoryIdentity(path string) (os.FileInfo, error) {
	dir, err := os.Open(path)
	if err != nil {
		return nil, errFleetAdminPath
	}
	defer dir.Close()
	// Windows path stats can load the file ID lazily at the first comparison.
	// Obtain the identity from the open object before any long-running work.
	info, err := dir.Stat()
	current, currentErr := os.Lstat(path)
	if err != nil || currentErr != nil || !current.IsDir() || !os.SameFile(info, current) || privatefile.CheckDirectory(path) != nil {
		return nil, errFleetAdminPath
	}
	return info, nil
}

func fleetDirectoryUnchanged(path string, expected os.FileInfo) bool {
	current, err := fleetDirectoryIdentity(path)
	return err == nil && expected != nil && os.SameFile(expected, current)
}

type fleetOutput struct {
	path   string
	parent os.FileInfo
}

func pinFleetOutput(path string) (fleetOutput, error) {
	resolved, err := fleetAdminPath(path, true)
	if err != nil || resolved != path {
		return fleetOutput{}, errFleetAdminPath
	}
	parent, err := fleetDirectoryIdentity(filepath.Dir(path))
	if err != nil {
		return fleetOutput{}, err
	}
	return fleetOutput{path: path, parent: parent}, nil
}

func (o fleetOutput) unchanged(newOnly bool) bool {
	path, err := fleetAdminPath(o.path, newOnly)
	return err == nil && path == o.path && fleetDirectoryUnchanged(filepath.Dir(path), o.parent)
}

func (o fleetOutput) mkdir(ctx context.Context) (os.FileInfo, error) {
	if ctx.Err() != nil || !o.unchanged(true) {
		return nil, errFleetAdminPath
	}
	parent, err := os.OpenRoot(filepath.Dir(o.path))
	if err != nil {
		return nil, errFleetAdminPath
	}
	defer parent.Close()
	if now, err := parent.Stat("."); err != nil || !os.SameFile(o.parent, now) || ctx.Err() != nil {
		return nil, errFleetAdminPath
	}
	if err := makePrivateDir(parent, o.path); err != nil {
		return nil, errFleetAdminPath
	}
	child, err := parent.Stat(filepath.Base(o.path))
	actual, actualErr := fleetDirectoryIdentity(o.path)
	if err != nil || actualErr != nil || !os.SameFile(child, actual) || !o.unchanged(false) {
		return nil, errFleetAdminIO
	}
	return actual, nil
}

func (c fleetAdmin) plan() (fleet.Plan, error) {
	raw, err := readFleetAdminFile(c.planFile, 96<<10)
	if err != nil {
		return fleet.Plan{}, err
	}
	var input fleetPlanInput
	if !decodeFleetJSON(raw, &input) {
		return fleet.Plan{}, fleet.ErrPlan
	}
	p := fleet.Plan{Format: input.Format, Minutes: input.Minutes, Nodes: input.Nodes, Origin: c.origin, CA: c.ca}
	return p, p.Validate(time.Now())
}

func fleetDeliveryFile(id string) string {
	return "node-" + id + ".fleet.age"
}

func (c fleetAdmin) save(ctx context.Context, b fleet.Batch) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	data, err := json.Marshal(b)
	if err != nil || b.Validate() != nil {
		return errFleetAdminIO
	}
	identity, err := c.output.mkdir(ctx)
	if err != nil {
		return errFleetAdminIO
	}
	stable := func() bool { return c.output.unchanged(false) && fleetDirectoryUnchanged(c.dir, identity) }
	// Publish the batch manifest last. A partial directory is never reused.
	for _, item := range b.Nodes {
		if ctx.Err() != nil || !stable() || privatefile.WriteExclusive(filepath.Join(c.dir, fleetDeliveryFile(item.ID)), item.Bundle) != nil {
			return errFleetAdminIO
		}
	}
	if ctx.Err() != nil || !stable() || privatefile.WriteExclusive(filepath.Join(c.dir, fleetAdminManifest), data) != nil ||
		!stable() || syncUpdateDir(c.dir) != nil || syncUpdateDir(filepath.Dir(c.dir)) != nil {
		return errFleetAdminIO
	}
	if got, err := c.load(); err != nil || got.Digest() != b.Digest() || !stable() {
		return errFleetAdminIO
	}
	return nil
}

func (c fleetAdmin) load() (fleet.Batch, error) {
	root, err := storage.CanonicalDirectory(c.dir)
	if err != nil || root != c.dir {
		return fleet.Batch{}, errFleetAdminPath
	}
	raw, err := readUpdateFile(filepath.Join(root, fleetAdminManifest), fleet.MaxBatchBytes)
	var b fleet.Batch
	if err != nil || !utf8.Valid(raw) || json.Unmarshal(raw, &b) != nil || b.Validate() != nil ||
		fleet.SHA256(raw) != b.Digest() || b.Origin != c.origin || !bytes.Equal(c.ca, b.CA) {
		return fleet.Batch{}, fleet.ErrBatch
	}
	dir, err := os.Open(root)
	if err != nil {
		return fleet.Batch{}, errFleetAdminPath
	}
	defer dir.Close()
	entries, err := dir.ReadDir(len(b.Nodes) + 2)
	if err != nil || len(entries) != len(b.Nodes)+1 {
		return fleet.Batch{}, fleet.ErrBatch
	}
	expected := map[string]bool{fleetAdminManifest: true}
	for _, item := range b.Nodes {
		name := fleetDeliveryFile(item.ID)
		expected[name] = true
		blob, err := readUpdateFile(filepath.Join(root, name), fleet.MaxBundleBytes)
		if err != nil || !bytes.Equal(item.Bundle, blob) {
			return fleet.Batch{}, fleet.ErrBatch
		}
	}
	for _, entry := range entries {
		if !expected[entry.Name()] {
			return fleet.Batch{}, fleet.ErrBatch
		}
	}
	return b, nil
}
