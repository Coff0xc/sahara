package app

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

var errArchivePath = errors.New("case-verify requires private local JSON files and a new manifest when signing")

func openArchiveFile(name string) (io.ReadCloser, error) {
	path, ok := caseComparePath(name, ".json", false)
	if !ok {
		return nil, errArchivePath
	}
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errArchivePath
	}
	return file, nil
}

func runCaseManifest(stdout io.Writer, publicPath, manifest, seed, sources string, files, attachments []string) error {
	public, err := casework.ReadKey(publicPath, ed25519.PublicKeySize)
	if err != nil {
		return errCaseCompareKey
	}
	input := casework.ArchiveInputs{
		Segments: len(files), Segment: func(i int) (io.ReadCloser, error) { return openArchiveFile(files[i]) },
		Attachments: len(attachments), Attachment: func(i int) (io.ReadCloser, error) { return openArchiveFile(attachments[i]) },
	}
	if seed == "" {
		file, err := openArchiveFile(manifest)
		if err != nil {
			return err
		}
		defer file.Close()
		archive, err := casework.VerifyManifest(file, input, public)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(archive)
	}
	target, ok := caseComparePath(manifest, ".json", true)
	if !ok {
		return errArchivePath
	}
	destination, err := pinFleetOutput(target)
	if err != nil {
		return errArchivePath
	}
	var refs []casework.SourceRef
	if sources != "" {
		file, err := openArchiveFile(sources)
		if err != nil {
			return err
		}
		refs, err = casework.ReadSources(file)
		if file.Close() != nil || err != nil {
			return errors.New("invalid case source list")
		}
	}
	data, err := readFleetAdminFile(seed, ed25519.SeedSize*2+2)
	if err != nil {
		return errArchivePath
	}
	defer clear(data)
	key, err := hex.DecodeString(strings.TrimSpace(string(data)))
	defer clear(key)
	if err != nil || len(key) != ed25519.SeedSize {
		return errors.New("invalid private case seed")
	}
	private := ed25519.NewKeyFromSeed(key)
	defer clear(private)
	index, err := casework.SignManifest(input, refs, public, private)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(index)
	if err != nil || !destination.unchanged(true) || privatefile.WriteExclusive(target, raw) != nil || !destination.unchanged(false) || syncUpdateDir(filepath.Dir(target)) != nil {
		return errors.New("could not publish the private case manifest")
	}
	return json.NewEncoder(stdout).Encode(index.Archive)
}
