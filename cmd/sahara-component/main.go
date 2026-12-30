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

const usage = "usage: sahara-component bindings resource | convert --authorized resource fragment.html new.json | check package.json | preview package.json new.html | import package.json existing-directory"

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
	if !(convert || len(args) == 2 && args[0] == "check" || len(args) == 3 && (args[0] == "preview" || args[0] == "import")) {
		return errors.New(usage)
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return errors.New("cannot open working directory")
	}
	defer root.Close()
	src, ext := filepath.FromSlash(args[1]), ".json"
	if convert {
		src, ext = filepath.FromSlash(args[3]), ".html"
	}
	if !local(root, src) || filepath.Ext(src) != ext {
		return errors.New("expected a local relative " + ext + " path")
	}
	info, err := root.Lstat(src)
	if err != nil || !info.Mode().IsRegular() || info.Size() > atomicview.MaxBytes {
		return errors.New("expected a regular file of at most 16 KiB")
	}
	f, err := root.Open(src)
	if err != nil {
		return errors.New("unable to open component")
	}
	data, err := io.ReadAll(io.LimitReader(f, atomicview.MaxBytes+1))
	f.Close()
	if err != nil {
		return errors.New("unable to read component")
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
	dest := filepath.FromSlash(args[len(args)-1])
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
	fmt.Println("wrote synthetic component", view.Resource())
	return nil
}
