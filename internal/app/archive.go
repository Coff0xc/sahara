package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Coff0xc/sahara/internal/archive"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
)

func runArchiveOutbox(args []string, stdout, stderr io.Writer) error {
	capacityDefault, err := archiveCapacityDefault()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("archive-outbox", flag.ContinueOnError)
	flags.SetOutput(stderr)
	database := flags.String("database", "", "existing node outbox SQLite database")
	destination := flags.String("output", "", "new archive directory")
	checkpoint := flags.String("checkpoint", "", "new checkpoint file outside the archive directory")
	segmentBytes := flags.Int("segment-bytes", archive.DefaultSegmentSize, "maximum plaintext bytes per segment (1024..16777216)")
	capacity := flags.Int("capacity", capacityDefault, "configured outbox lane capacity (10..100000)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *database == "" || *destination == "" || *segmentBytes < 1024 || *segmentBytes > archive.MaxSegmentSize || *capacity < 10 || *capacity > 100000 {
		return errors.New("usage: archive-outbox --database FILE --output DIR --checkpoint FILE [--segment-bytes N] [--capacity N]")
	}
	if info, err := os.Lstat(*database); err != nil || !info.Mode().IsRegular() {
		return errors.New("outbox database must be an existing regular file")
	}
	key := os.Getenv("TRAP_EVIDENCE_KEY")
	if key == "" {
		return errors.New("TRAP_EVIDENCE_KEY is required")
	}
	release, err := holdSiteAccess("", filepath.Dir(*database))
	if err != nil {
		return err
	}
	defer release()
	outbox, err := delivery.OpenOutbox(context.Background(), *database, *capacity)
	if err != nil {
		return err
	}
	defer outbox.Close()
	manifest, err := outbox.Archive(context.Background(), *destination, *checkpoint, key, *segmentBytes)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Archive verified: archive_id=%s records=%d segments=%d manifest_sha256=%s\n", manifest.ArchiveID, manifest.RecordCount, manifest.SegmentCount, manifestDigest(*destination))
	return err
}

func runPruneArchivedOutbox(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	capacityDefault, err := archiveCapacityDefault()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("prune-archived-outbox", flag.ContinueOnError)
	flags.SetOutput(stderr)
	database := flags.String("database", "", "existing node outbox SQLite database")
	destination := flags.String("archive", "", "verified archive directory")
	checkpoint := flags.String("checkpoint", "", "external checkpoint file")
	capacity := flags.Int("capacity", capacityDefault, "configured outbox lane capacity (10..100000)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *database == "" || *destination == "" || *checkpoint == "" || *capacity < 10 || *capacity > 100000 {
		return errors.New("usage: prune-archived-outbox --database FILE --archive DIR --checkpoint FILE [--capacity N]")
	}
	if info, err := os.Lstat(*database); err != nil || !info.Mode().IsRegular() {
		return errors.New("outbox database must be an existing regular file")
	}
	key := os.Getenv("TRAP_EVIDENCE_KEY")
	if key == "" {
		return errors.New("TRAP_EVIDENCE_KEY is required")
	}
	release, err := holdSiteAccess("", filepath.Dir(*database))
	if err != nil {
		return err
	}
	defer release()
	outbox, err := delivery.OpenOutbox(ctx, *database, *capacity)
	if err != nil {
		return err
	}
	defer outbox.Close()
	removed, err := outbox.PruneArchive(ctx, *destination, *checkpoint, key)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Archived outbox rows pruned after verification: %d\n", removed)
	return err
}

func runRestoreArchivedOutbox(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	capacityDefault, err := archiveCapacityDefault()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("restore-archived-outbox", flag.ContinueOnError)
	flags.SetOutput(stderr)
	database := flags.String("database", "", "existing node outbox SQLite database")
	destination := flags.String("archive", "", "verified archive directory")
	checkpoint := flags.String("checkpoint", "", "external checkpoint file")
	capacity := flags.Int("capacity", capacityDefault, "configured outbox lane capacity (10..100000)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *database == "" || *destination == "" || *checkpoint == "" || *capacity < 10 || *capacity > 100000 {
		return errors.New("usage: restore-archived-outbox --database FILE --archive DIR --checkpoint FILE [--capacity N]")
	}
	if info, err := os.Lstat(*database); err != nil || !info.Mode().IsRegular() {
		return errors.New("outbox database must be an existing regular file")
	}
	key := os.Getenv("TRAP_EVIDENCE_KEY")
	if key == "" {
		return errors.New("TRAP_EVIDENCE_KEY is required")
	}
	release, err := holdSiteAccess("", filepath.Dir(*database))
	if err != nil {
		return err
	}
	defer release()
	outbox, err := delivery.OpenOutbox(ctx, *database, *capacity)
	if err != nil {
		return err
	}
	defer outbox.Close()
	inserted, err := outbox.RestoreArchive(ctx, *destination, *checkpoint, key)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Verified archive rows restored idempotently: %d\n", inserted)
	return err
}

func archiveCapacityDefault() (int, error) {
	if raw, ok := os.LookupEnv("TRAP_SPOOL_LIMIT"); ok {
		capacity, err := strconv.Atoi(raw)
		if err != nil || capacity < 10 || capacity > 100000 {
			return 0, errors.New("TRAP_SPOOL_LIMIT must be between 10 and 100000")
		}
		return capacity, nil
	}
	return config.Defaults().SpoolLimit, nil
}

func runVerifyArchive(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("verify-archive", flag.ContinueOnError)
	flags.SetOutput(stderr)
	destination := flags.String("archive", "", "archive directory")
	checkpoint := flags.String("checkpoint", "", "external checkpoint file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *destination == "" || *checkpoint == "" {
		return errors.New("usage: verify-archive --archive DIR --checkpoint FILE")
	}
	key := os.Getenv("TRAP_EVIDENCE_KEY")
	if key == "" {
		return errors.New("TRAP_EVIDENCE_KEY is required")
	}
	manifest, err := archive.VerifyEach(*destination, key, *checkpoint, func(archive.Record) error { return nil })
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Archive verified: archive_id=%s records=%d segments=%d manifest_sha256=%s\n", manifest.ArchiveID, manifest.RecordCount, manifest.SegmentCount, manifestDigest(*destination))
	return err
}

func manifestDigest(directory string) string {
	data, err := os.ReadFile(directory + string(os.PathSeparator) + "manifest.json")
	if err != nil {
		return "unavailable"
	}
	return archive.ManifestDigest(data)
}
