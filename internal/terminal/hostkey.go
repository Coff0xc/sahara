package terminal

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"golang.org/x/crypto/ssh"
)

const hostKeyName = "ssh_host_ed25519_key"

func loadHostSigners(stateDir string) ([]ssh.Signer, error) {
	if err := privatefile.MkdirAll(stateDir); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(stateDir, hostKeyName)
	raw, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		if err := createHostKey(keyPath); err != nil {
			return nil, err
		}
		raw, err = os.ReadFile(keyPath)
	}
	if err != nil {
		return nil, fmt.Errorf("read SSH host key: %w", err)
	}
	if len(raw) == 0 || len(raw) > 64<<10 {
		return nil, errors.New("SSH host key is empty or exceeds the size limit")
	}
	if err := os.Chmod(keyPath, 0o600); err != nil {
		return nil, fmt.Errorf("restrict SSH host key permissions: %w", err)
	}
	if _, err := privatefile.StatRegular(keyPath); err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse SSH host key: %w", err)
	}
	signers := []ssh.Signer{signer}

	legacy := filepath.Join(stateDir, "terminal-state", "lib", "ssh_host_rsa_key")
	if legacyRaw, readErr := os.ReadFile(legacy); readErr == nil && len(legacyRaw) <= 64<<10 {
		if legacySigner, parseErr := ssh.ParsePrivateKey(legacyRaw); parseErr == nil {
			signers = append(signers, legacySigner)
		}
	}
	return signers, nil
}

func createHostKey(path string) error {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(private, "sahara")
	if err != nil {
		return err
	}
	encoded := pem.EncodeToMemory(block)
	if err := privatefile.WriteExclusive(path, encoded); err != nil {
		return fmt.Errorf("create SSH host key: %w", err)
	}
	return nil
}
