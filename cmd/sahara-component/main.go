// sahara-component validates and stages offline, authorized synthetic views.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/atomicview"
)

const usage = "usage: sahara-component map --authorized resource source.html editor.html | bindings resource | convert --authorized resource fragment.html new.json | check package.json | preview package.json new.html | import package.json existing-directory"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Restrict both ends to ordinary local paths beneath the working directory.
// Reject links before opening; Root also confines lookups during a rename.
func local(root *os.Root, name string) bool {
	if !filepath.IsLocal(name) || strings.ContainsAny(name, ":\x00") || filepath.Clean(name) != name {
		return false
	}
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func run(args []string) error {
	if len(args) == 2 && args[0] == "bindings" {
		fields, actions, ok := atomicview.Bindings(args[1])
		if !ok {
			return errors.New("unsupported resource")
		}
		fmt.Println("data-field", strings.Join(fields, " "))
		fmt.Println("data-action", strings.Join(actions, " "))
		return nil
	}
	convert := len(args) == 5 && args[0] == "convert" && args[1] == "--authorized"
	mapping := len(args) == 5 && args[0] == "map" && args[1] == "--authorized"
	if !(mapping || convert || len(args) == 2 && args[0] == "check" || len(args) == 3 && (args[0] == "preview" || args[0] == "import")) {
		return errors.New(usage)
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return errors.New("cannot open working directory")
	}
	defer root.Close()
	src, ext := filepath.FromSlash(args[1]), ".json"
	if convert || mapping {
		src, ext = filepath.FromSlash(args[3]), ".html"
	}
	if !local(root, src) || filepath.Ext(src) != ext {
		return errors.New("expected a local relative " + ext + " path")
	}
	limit := int64(atomicview.MaxBytes)
	if mapping {
		limit = atomicview.MaxStaticBytes
	}
	info, err := root.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return fmt.Errorf("expected a regular file of at most %d KiB", limit/1024)
	}
	f, err := root.Open(src)
	if err != nil {
		return errors.New("unable to open component")
	}
	opened, openErr := f.Stat()
	if openErr != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		f.Close()
		return errors.New("component changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	f.Close()
	if err != nil {
		return errors.New("unable to read component")
	}
	dest := filepath.FromSlash(args[len(args)-1])
	if mapping {
		if filepath.Ext(dest) != ".html" || !local(root, dest) {
			return errors.New("expected a local new .html editor")
		}
		m, err := atomicview.Recognize(args[2], data, true)
		if err != nil {
			return err
		}
		editor, err := mappingEditor(m)
		if err != nil {
			return err
		}
		return createOutput(root, dest, editor, m.Resource)
	}
	var view atomicview.View
	if convert {
		view, err = atomicview.ImportHTML(args[2], data, true)
	} else {
		view, err = atomicview.Compile(data)
	}
	if err != nil {
		return err
	}
	if args[0] == "check" {
		fmt.Println("valid synthetic component", view.Resource())
		return nil
	}
	if convert {
		if filepath.Ext(dest) != ".json" {
			return errors.New("conversion requires a new .json file")
		}
		data = view.JSON()
	} else if args[0] == "import" {
		if !local(root, dest) {
			return errors.New("expected a local relative directory")
		}
		dest = filepath.Join(dest, view.Resource()+".json")
		data = view.JSON()
	} else {
		if filepath.Ext(dest) != ".html" {
			return errors.New("preview requires a new .html file")
		}
		data, err = preview(view)
		if err != nil {
			return err
		}
	}
	return createOutput(root, dest, data, view.Resource())
}

func createOutput(root *os.Root, dest string, data []byte, resource string) error {
	if !local(root, dest) {
		return errors.New("expected a local relative output path")
	}
	out, err := root.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("cannot create output (directory must exist, file must be new)")
	}
	_, err = out.Write(data)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		return errors.New("incomplete output, discard it")
	}
	fmt.Println("wrote synthetic component", resource)
	return nil
}
