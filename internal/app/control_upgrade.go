package app

import (
	"errors"
)

var (
	errControlUpgradeArgs      = errors.New("control-upgrade requires --state-dir OLD --output NEW --key FILE.key --backup NEW.tar.age [--apply], or --state-dir AUTH --key FILE.key --backup FILE.tar.age --verify --backup-sha256 HEX [--restore-to NEW --accept-identity-rollback]")
	errControlUpgradeScope     = errors.New("require a stopped, unpaired standalone schema 22 control directory with a private local .env, or only a private .env for --verify")
	errControlUpgradeLayout    = errors.New("unsupported standalone database layout or version; do not start a new binary on the original database")
	errControlUpgradeBusy      = errors.New("stop all control writers, roles and database clients, then check for a clean shutdown before control-upgrade")
	errControlUpgradeSpace     = errors.New("insufficient or unverifiable space for the encrypted backup and isolated upgrade rehearsal")
	errControlUpgradeReconcile = errors.New("control data, SIEM offsets or target schema did not reconcile; do not use the output")
)
