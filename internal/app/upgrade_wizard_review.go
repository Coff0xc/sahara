package app

import "time"

// site-access-check intentionally compares two current-schema sites. The
// old database has no evidence_access_requests table. For an upgrade require
// all preexisting rows, including every existing policy, to be identical,
// and independently check all three added tables are present and empty.
func (w *upgradeWizard) reviewUpgrade(src accessSite, backup checkedBackup) error {
	ctx := w.ctx
	if !src.unchanged(ctx) || w.site.check() != nil || !backup.unchanged(ctx) {
		return errBackupChanged
	}
	next, err := loadAccessSite(ctx, w.target, false)
	if err != nil || !sameRestoredFiles(src.manifest, next.manifest) || compareOwnerAccess(src, next).Status != "matched" {
		return errUpgradeReview
	}
	before, err := measureControl(ctx, src.dbPath)
	if err != nil {
		return errUpgradeReview
	}
	after, err := measureControl(ctx, next.dbPath)
	if err != nil || !retainedSiteTables(before, after, true) || len(after.Tables) != len(before.Tables)+3 ||
		!sameAccessHistory(ctx, src, next, before.Stream, after.Stream) {
		return errUpgradeReview
	}
	db, err := snapshotDatabase(next.dbPath)
	if err != nil {
		return errUpgradeReview
	}
	var empty bool
	err = db.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM evidence_access_requests)
	  AND NOT EXISTS (SELECT 1 FROM investigation_case_assignments)
	  AND NOT EXISTS (SELECT 1 FROM investigation_case_assignment_history)`).Scan(&empty)
	if db.Close() != nil || err != nil || !empty {
		return errUpgradeReview
	}

	now := time.Now().UTC()
	for _, read := range []func(accessSite) (accessIdentities, error){
		func(s accessSite) (accessIdentities, error) { return s.operators(ctx, now) },
		func(s accessSite) (accessIdentities, error) { return s.services(now) },
		func(s accessSite) (accessIdentities, error) { return s.nodes(ctx) },
	} {
		left, err := read(src)
		if err != nil {
			return errUpgradeReview
		}
		right, err := read(next)
		if err != nil || compareAccessIDs(left, right).Status != "matched" {
			return errUpgradeReview
		}
	}
	if !src.unchanged(ctx) || !next.unchanged(ctx) || !backup.unchanged(ctx) {
		return errBackupChanged
	}
	return w.say("已核对人员、服务账号、节点、管理配置、原有策略和审计。三张新增表为空，SIEM 已换流。")
}
