//go:build !windows

package privatefile

import "os"

func CheckDatabase(path string) error {
	return CheckDatabaseDirectory(path)
}

func CreateExclusive(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
}

func Mkdir(path string) error {
	return os.Mkdir(path, 0o700)
}

func CheckDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return &os.PathError{Op: "check private directory", Path: path, Err: errNotPrivate}
	}
	return nil
}

func StatRegular(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, &os.PathError{Op: "check private file", Path: path, Err: errNotPrivate}
	}
	return info, nil
}

// SQLite creates Unix WAL and shared-memory companions using the database
// file's permissions. Keep the existing Unix database-directory contract.
func CheckDatabaseDirectory(path string) error {
	return nil
}
