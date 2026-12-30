package atomicview

import (
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// Only a local operator can select the directory. The resource always comes
// from the registry and each alias needs its own approved file.
func readLocalBundle(resource, suffix string) []byte {
	dir := os.Getenv("SAHARA_COMPONENT_DIR")
	if dir == "" || !filepath.IsAbs(dir) || strings.HasPrefix(filepath.ToSlash(dir), "//") ||
		(suffix != ".json" && suffix != ".page.json") || !bizsim.Registered(resource) ||
		strings.ContainsAny(resource, "/\\:") || !filepath.IsLocal(resource) {
		return nil
	}
	dir = filepath.Clean(dir)
	if dir == filepath.Dir(dir) {
		return nil
	}
	for part := dir; part != filepath.Dir(part); part = filepath.Dir(part) {
		st, err := os.Lstat(part)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	name := resource + suffix
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxBytes {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil || len(data) > MaxBytes {
		return nil
	}
	return data
}

type compiledView struct {
	digest [sha256.Size]byte
	html   string
}

// At most one validated fragment per registered ID. Never key a hit on file
// timestamps, directory names, or sizes: same-size replacements are common.
var localViews sync.Map

// Template reads the exact file on every request. A missing or invalid file
// cannot serve an earlier override. Raw local input is never cached.
func Template(resource string) string {
	if data := readLocalBundle(resource, ".json"); len(data) > 0 {
		digest := sha256.Sum256(data)
		if item, ok := localViews.Load(resource); ok {
			if cached := item.(compiledView); cached.digest == digest {
				return cached.html
			}
		}
		if v, err := Compile(data); err == nil && v.Resource() == resource {
			localViews.Store(resource, compiledView{digest, v.Template()})
			return v.Template()
		}
	}
	if _, ok := localViews.Load(resource); ok {
		localViews.Delete(resource)
	}
	return templates[resource]
}
