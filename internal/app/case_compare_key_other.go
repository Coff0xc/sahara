//go:build !unix

package app

import (
	"os"

	"github.com/Coff0xc/sahara/internal/storage"
)

func caseVerificationKeyInfo(path string) (os.FileInfo, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errCaseCompareKey
	}
	defer f.Close()
	return f.Stat()
}
