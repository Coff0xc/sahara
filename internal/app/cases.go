package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

func runCaseKey(args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("case-key", flag.ContinueOnError)
	flags.SetOutput(stderr)
	site := flags.String("site", "", "enable case signing on a stopped local site")
	privatePath := flags.String("private", "", "new signer seed file")
	publicPath := flags.String("public", "", "new trusted public key file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*privatePath == "") == (*site == "") || *publicPath == "" || filepath.Clean(*privatePath) == filepath.Clean(*publicPath) {
		return errors.New("case-key requires --public and exactly one of --private or --site")
	}
	if *site != "" {
		return enableSiteSigning(*site, *publicPath)
	}
	return createCaseKey(*privatePath, *publicPath)
}

func enableSiteSigning(dir, public string) error {
	root, err := storage.CanonicalDirectory(dir)
	if err != nil {
		return err
	}
	public, err = snapshotPath(public, true)
	if err != nil || snapshotUnder(root, public) {
		return errors.New("choose a new public key file outside the site")
	}
	release, err := stopGuard(root)
	if err != nil {
		return err
	}
	defer release()
	site, err := readLocalSite(root)
	if err != nil {
		return err
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		return err
	}
	if cfg.CaseSigningKeyFile != "" {
		return errors.New("this site already has a case signing key")
	}
	control := filepath.Join(root, "control")
	name := filepath.Join(control, ".env")
	original, err := readUpdateFile(name, 64<<10)
	if err != nil {
		return err
	}
	const line = "\nTRAP_CASE_SIGNING_KEY_FILE=case-signing.key\n"
	if len(original)+len(line) > 64<<10 || bytes.Contains(original, []byte("TRAP_CASE_SIGNING_KEY_FILE=")) {
		return errors.New("control configuration already declares a signer or has insufficient space")
	}
	tmp := filepath.Join(control, ".case-config-"+rand.Text())
	if err = privatefile.WriteExclusive(tmp, append(original, line...)); err != nil {
		return err
	}
	defer os.Remove(tmp)
	seed := filepath.Join(control, "case-signing.key")
	if err = createCaseKey(seed, public); err != nil {
		return err
	}
	current, err := readUpdateFile(name, 64<<10)
	if err == nil && !bytes.Equal(current, original) {
		err = errors.New("control configuration changed during enrollment")
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		return errors.Join(err, os.Remove(seed), os.Remove(public))
	}
	return syncUpdateDir(control)
}

func createCaseKey(privatePath, publicPath string) error {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	writeKey := func(path string, key []byte, mode os.FileMode) error {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, writeErr := fmt.Fprintln(file, hex.EncodeToString(key))
		err = errors.Join(writeErr, file.Close())
		if err != nil {
			return errors.Join(err, os.Remove(path))
		}
		return nil
	}
	if err := privatefile.WriteExclusive(privatePath, []byte(hex.EncodeToString(private.Seed())+"\n")); err != nil {
		return err
	}
	if err := writeKey(publicPath, public, 0o644); err != nil {
		return errors.Join(err, os.Remove(privatePath))
	}
	return nil
}

func runCaseVerify(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("case-verify", flag.ContinueOnError)
	flags.SetOutput(stderr)
	publicPath := flags.String("public", "", "trusted public key supplied by the site")
	coverage := flags.Bool("coverage", false, "print retained evidence coverage for one signed case")
	manifest := flags.String("manifest", "", "verify an ordered case manifest against all input files")
	seed := flags.String("sign-seed", "", "create a new signed manifest using this private seed")
	site := flags.String("sign-site", "", "sign a new manifest with the enrolled local control key")
	sources := flags.String("sources", "", "authorized JSON source references for a new manifest")
	var attachments []string
	flags.Func("attachment", "redacted local JSON document, repeat in source order", func(s string) error {
		if s == "" || len(attachments) >= casework.MaxSources {
			return errArchivePath
		}
		attachments = append(attachments, s)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *site != "" && *seed != "" {
		return errors.New("choose either --sign-site or --sign-seed")
	}
	signing := *site != "" || *seed != ""
	if *manifest != "" {
		if *coverage || flags.NArg() < 1 || flags.NArg() > casework.MaxSegments || *publicPath == "" || *sources != "" && !signing {
			return errors.New("invalid manifest options")
		}
		return runCaseManifest(stdout, *publicPath, *manifest, *seed, *site, *sources, flags.Args(), attachments)
	}
	if flags.NArg() != 1 || *publicPath == "" || signing || *sources != "" || len(attachments) > 0 {
		return errors.New("case-verify requires --public FILE and one case bundle")
	}
	bundle, err := readVerifiedCase(flags.Arg(0), *publicPath)
	if err != nil {
		return err
	}
	if *coverage {
		return json.NewEncoder(stdout).Encode(casework.Coverage(bundle.Snapshot))
	}
	_, err = fmt.Fprintf(stdout, "Verified %s revision %d, %d events, %d evidence gaps, %d shadow findings\n",
		bundle.Snapshot.Case.ID, bundle.Snapshot.Case.Revision, len(bundle.Snapshot.Facts),
		len(bundle.Snapshot.Gaps), len(bundle.Snapshot.Findings))
	return err
}

func readVerifiedCase(path, publicPath string) (casework.Bundle, error) {
	public, err := casework.ReadKey(publicPath, ed25519.PublicKeySize)
	if err != nil {
		return casework.Bundle{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return casework.Bundle{}, err
	}
	defer file.Close()
	return casework.Verify(file, ed25519.PublicKey(public))
}
