// Package app implements the Sahara command-line entry point.
package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/access"
	"github.com/Coff0xc/sahara/internal/agentgateway"
	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/gateway"
	"github.com/Coff0xc/sahara/internal/gatewayext"
	"github.com/Coff0xc/sahara/internal/httpserver"
	"github.com/Coff0xc/sahara/internal/lureproto"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/publicai"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/terminal"
	"github.com/Coff0xc/sahara/internal/trial"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const maxReportBytes = 64 << 20

// Run executes one CLI command. It never prints secret values.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		writeUsage(stderr)
		return errors.New("a command is required")
	}
	switch args[0] {
	case "help", "-h", "--help":
		return runHelp(args[1:], stdout)
	case "version":
		if len(args) == 2 && args[1] == "--json" {
			return json.NewEncoder(stdout).Encode(struct {
				Version       string `json:"version"`
				ControlSchema int    `json:"control_schema"`
			}{Version: control.Version, ControlSchema: store.SchemaVersion})
		}
		if len(args) != 1 {
			return errors.New("usage: sahara version [--json]")
		}
		_, err := fmt.Fprintf(stdout, "sahara %s\n", control.Version)
		return err
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "setup-auto":
		return runSetupAuto(ctx, args[1:], stdout, stderr)
	case "setup":
		return runSetup(ctx, args[1:], os.Stdin, stdout, stderr)
	case "wizard":
		return runWizard(ctx, args[1:], stdout, stderr)
	case "private-dir":
		return runPrivateDir(ctx, args[1:], stdout, stderr)
	case "local":
		return runPersonal(ctx, args[1:], stdout, stderr)
	case "start":
		return runStartSite(ctx, args[1:], stdout, stderr)
	case "site-autostart":
		return runSiteAutostart(ctx, args[1:], stdout, stderr)
	case "status":
		return runSiteStatus(ctx, args[1:], stdout, stderr)
	case "support-report":
		return runSupportReport(ctx, args[1:], stdout, stderr)
	case "sites-status":
		return runSitesStatus(ctx, args[1:], stdout, stderr)
	case "sites-history":
		return runSitesHistory(ctx, args[1:], stdout, stderr)
	case "pilot":
		return runPilot(ctx, args[1:], stdout, stderr)
	case "status-template":
		return runStatusTemplate(args[1:], os.Stdin, stdout, stderr)
	case "source-indicators":
		return runSourceIndicators(args[1:], stdout, stderr)
	case "quarantine":
		return runQuarantine(ctx, args[1:], stdout)
	case "fact-benchmark":
		return runFactBenchmark(ctx, args[1:], stdout)
	case "study-baseline":
		return runBehaviorStudy(ctx, args[1:], stdout)
	case "_site-role":
		return runSiteChild(ctx, args[1:], os.Stdin, stdout)
	case "doctor":
		return runDoctor(ctx, args[1:], stdout, stderr)
	case "self-test":
		return runSelfTest(ctx, args[1:], stdout, stderr)
	case "scenario":
		return runScenario(args[1:], stdout, stderr)
	case "world":
		return runWorld(ctx, args[1:], stdout, stderr)
	case "trial":
		return runTrial(ctx, args[1:], stdout, stderr)
	case "defense-lab":
		return runDefenseLab(ctx, args[1:], stdout, stderr)
	case "advise":
		return runAdvice(ctx, args[1:], stdout, stderr)
	case "ai-journal":
		return runAIJournal(ctx, args[1:], stdout, stderr)
	case "ai-backup":
		return runAIBackup(ctx, args[1:], stdout, stderr)
	case "ai-migrate":
		return runAIMigrate(ctx, args[1:], stdout, stderr)
	case "ai-verify":
		return runAIVerify(ctx, args[1:], stdout, stderr)
	case "agent-deadletter":
		return runAgentDeadletter(ctx, args[1:], stdout, stderr)
	case "outbox-verify":
		return runOutboxVerify(ctx, args[1:], stdout, stderr)
	case "control-recovery-verify":
		return runControlRecoveryVerify(ctx, args[1:], stdout, stderr)
	case "regional-history":
		return runRegionalHistory(ctx, args[1:], stdout, stderr)
	case "regional-review":
		return runRegionalReview(ctx, args[1:], stdout, stderr)
	case "regional-activity":
		return runRegionalActivity(ctx, args[1:], stdout, stderr)
	case "archive-outbox":
		return runArchiveOutbox(args[1:], stdout, stderr)
	case "prune-archived-outbox":
		return runPruneArchivedOutbox(ctx, args[1:], stdout, stderr)
	case "restore-archived-outbox":
		return runRestoreArchivedOutbox(ctx, args[1:], stdout, stderr)
	case "verify-archive":
		return runVerifyArchive(args[1:], stdout, stderr)
	case "scenario-verify":
		return runScenarioVerify(args[1:], stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], stderr)
	case "backup":
		return runBackup(ctx, args[1:], stdout, stderr)
	case "checkpoint":
		return runCheckpoint(ctx, args[1:], stdout, stderr)
	case "site-access-check":
		return runSiteAccessCheck(ctx, args[1:], stdout, stderr)
	case "site-access-proof":
		return runSiteAccessProof(ctx, args[1:], stdout, stderr)
	case "access-baseline":
		return runAccessBaseline(ctx, args[1:], stdout, stderr)
	case "control-snapshot":
		return runControlSnapshot(ctx, args[1:], stdout, stderr)
	case "site-snapshot":
		return runSiteSnapshot(ctx, args[1:], stdout, stderr)
	case "site-backups":
		return runSiteBackups(ctx, args[1:], stdout, stderr)
	case "backup-wizard":
		return runBackupWizard(ctx, args[1:], stdout)
	case "upgrade-wizard":
		return runUpgradeWizard(ctx, args[1:], stdout)
	case "control-upgrade":
		return runControlUpgrade(ctx, args[1:], stdout, stderr)
	case "site-upgrade":
		return runSiteUpgrade(ctx, args[1:], stdout, stderr)
	case "site-retire":
		return runSiteRetire(ctx, args[1:], stdout, stderr)
	case "site-recover":
		return runRecoverSite(ctx, args[1:], stdout, stderr)
	case "update":
		return runUpdate(ctx, args[1:], stdout, stderr)
	case "service-account":
		return runServiceAccount(ctx, args[1:], stdout, stderr)
	case "operator":
		return runOperator(ctx, args[1:], os.Stdin, stdout, stderr)
	case "directory-review":
		return runDirectoryReview(ctx, args[1:], stdout, stderr)
	case "notification-preview":
		return runNotificationPreview(args[1:], os.Stdin, stdout, stderr)
	case "notification-fingerprint":
		return runNotificationFingerprint(args[1:], os.Stdin, stdout, stderr)
	case "storage":
		return runStorage(ctx, args[1:], stdout, stderr)
	case "capacity-plan":
		return runCapacityPlan(args[1:], stdout)
	case "report":
		return runOpsReport(ctx, args[1:], stdout, stderr)
	case "analytics":
		return runAnalytics(ctx, args[1:], stdout, stderr)
	case "siem":
		return runSIEM(ctx, args[1:], stdout, stderr)
	case "fleet":
		if len(args) < 2 {
			return errors.New("fleet requires keygen, prepare, activate, status, install, doctor or serve")
		}
		switch args[1] {
		case "prepare", "activate", "status":
			return runFleetAdmin(ctx, args[1:], stdout, stderr)
		default:
			return runFleetNode(ctx, args[1:], stdout, stderr)
		}
	case "rollback-export":
		return runRollbackExport(ctx, args[1:], stdout, stderr)
	case "restore":
		return runRestore(ctx, args[1:], stdout, stderr)
	case "verify-audit":
		return runVerifyAudit(ctx, args[1:], stdout, stderr)
	case "case-key":
		return runCaseKey(args[1:], stderr)
	case "defense-review":
		return runDefenseReview(ctx, args[1:], stdout, stderr)
	case "case-verify":
		return runCaseVerify(args[1:], stdout, stderr)
	case "case-compare":
		return runCaseCompare(ctx, args[1:], stdout, stderr)
	case "verify-report":
		return runVerifyReport(ctx, args[1:], stdout, stderr)
	case "terminal-health":
		return runTerminalHealth(args[1:], stdout, stderr)
	case "health":
		return runProbe(ctx, args[1:], stdout, stderr)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func writeUsage(writer io.Writer) {
	_, _ = io.WriteString(writer, "Sahara distributed AI honeypot\n\n"+
		"Usage:\n"+
		"  sahara help [COMMAND | --list | --find WORD] [--json]\n"+
		"  sahara init [--output .env]\n"+
		"  sahara wizard --install-dir NEW_ABS_DIR --program-sha256 HEX\n"+
		"  sahara wizard --site NEW_DIR\n"+
		"  sahara local [--site DIR] [--show-path | --status | --doctor | --sample]\n"+
		"  sahara self-test [--json] [--output NEW.self-test.json]\n"+
		"  sahara private-dir check --dir ABS_DIR [--json]\n"+
		"  sahara private-dir create --dir NEW_ABS_DIR [--json]\n"+
		"  sahara site-autostart plan|status|enable|remove --site DIR [--confirm] [--json]  (current user only)\n"+
		"  sahara status-template [--sample | --sample-v2 | --file ABS_PATH]\n"+
		"  sahara source-indicators --state-dir DIR --file ABS_PATH --sha256 DIGEST\n"+
		"  sahara quarantine init|import|verify|list|show|review|analysis|hold|unhold|expire [options] (see quarantine --help)\n"+
		"  sahara fact-benchmark [--version ID] [--suite original|holdout|unseen|blind|audit|field] [--collect] [--seed 1..2147483647] [--pairs 12..200] [--expect-sha256 HEX] [--output NEW.json] [--require-improvement] [--require-current-majority] [--require-safety] [--require-shared] [quality gates]\n"+
		"  sahara fact-benchmark --verify FILE [--version ID] [--suite original|holdout|unseen|blind|audit|field] [--collect] [--seed N] [--pairs N] [--expect-sha256 HEX] [--require-improvement] [--require-current-majority] [--require-safety] [--require-shared] [quality gates]\n"+
		"  sahara study-baseline example|register|predict|score [options] (see study-baseline --help)\n"+
		"  sahara start --site DIR [--restart-limit 0..5 [--recover-wal]]\n"+
		"  sahara sites-status --config FILE.sites.json [--json] [--html NEW.html]\n"+
		"  sahara sites-history init|sample|report [options] (see sites-history --help)\n"+
		"  sahara pilot keygen|plan|witness|sample|verify [options] (see pilot --help)\n"+
		"  sahara status --site DIR [--json]\n"+
		"  "+supportUsage+"\n"+
		"  sahara setup-auto [--site NEW_DIR] [--json | --start-publish]\n"+
		"  sahara setup [--site NEW_DIR] [--node-id ID] [--control-port N] [--http-port N] [--ssh-port N] [--max-nodes N] [--swarm-slots N] [--enable-mcp] [--sensor-https] [--require-evidence-approval] [--interactive | --json]\n"+
		"  sahara doctor [--site DIR] [--json]\n"+
		"  sahara storage report "+storageScopeUsage+"\n"+
		"  sahara capacity-plan --offline DURATION --disk-mib M --sensor RATE,BURST,CONTROL,QUEUE [--json]  (see capacity-plan --help)\n"+
		"  sahara storage check "+storageScopeUsage+" [--warn-percent 80] [--critical-percent 95] [--queue-age 15m] [--warn-days 7] [--min-free-mib 256] [--backup-age DURATION] [--format json|prometheus] (backup age check off by default)\n"+
		"  "+storageRetainUsage+"\n"+
		"  sahara report [--site DIR | --state-dir DIR] --directory DIR [--timezone Asia/Shanghai] [--end YYYY-MM-DD] [--days 7] [--format both|json|html] [--interval 24h]\n"+
		"  sahara report (--site DIR | --state-dir DIR) --directory DIR --timezone ZONE --period day|week|month [--week-start WEEKDAY (required for week)] [--period-start YYYY-MM-DD | --follow] [--format both|json|html]\n"+
		"  sahara report verify [--site DIR | --state-dir DIR] --directory REPORT_DIR\n"+
		"  sahara analytics sites --source DIR --trust TRUST_FILE [--postgres-sql NEW.sql]\n"+
		"  sahara analytics plan --source ECS_DIR --store DIR [--from-page N --through-page N]\n"+
		"  sahara analytics ingest --source ECS_DIR --store DIR --from-page N --through-page N --approve-sha256 HEX\n"+
		"  sahara analytics status --store DIR\n"+
		"  sahara analytics query --store DIR --from DATE --to DATE [--bucket hour|day|month] [--protocol NAME]\n"+
		"  sahara analytics retain --store DIR --before YYYY-MM-01 [--approve-sha256 HEX]\n"+
		"  sahara siem pull --url URL --token-file FILE --directory DIR [--format ecs|elastic|splunk] [--follow]\n"+
		"  sahara siem import --file FILE --source UUID --authorization UUID --directory DIR\n"+
		"  sahara siem import-status --directory DIR\n"+
		"  sahara siem status --directory DIR\n"+
		"  sahara siem deliver --directory DIR --url HTTPS_ORIGIN --credential-file FILE.token [--receiver-ip IP] [--ca-file FILE.pem]\n"+
		"  sahara siem delivery-status --directory DIR\n"+
		"  sahara siem wazuh (--site SITE | --state-dir DIR) --directory ECS_DIR --output PRIVATE_DIR [--continue-from OLD_PRIVATE_DIR] [--rotate-bytes N] [--max-bytes N] [--max-files N] [--min-free-bytes N] [--interval 30s]\n"+
		"  sahara siem wazuh-status (--site SITE | --state-dir DIR) --directory ECS_DIR --output PRIVATE_DIR\n"+
		"  sahara fleet keygen --key NEW.key\n"+
		"  sahara fleet prepare --origin HTTPS_ORIGIN --ca-file FILE.pem --token-file ADMIN.token --plan PLAN.json --output NEW_DIR\n"+
		"  sahara fleet activate --origin HTTPS_ORIGIN --ca-file FILE.pem --token-file ADMIN.token --directory DIR --confirm-sha256 SHA256\n"+
		"  sahara fleet status --origin HTTPS_ORIGIN --ca-file FILE.pem --token-file ADMIN.token --directory DIR\n"+
		"  sahara fleet install --bundle FILE --sha256 HEX --id ID --origin HTTPS_ORIGIN --key FILE.key --node NEW_DIR [--http-port 8080 --ssh-port 2222]\n"+
		"  sahara fleet doctor --node DIR --key FILE.key [--recover]\n"+
		"  sahara fleet serve sensor|terminal --node DIR --key FILE.key\n"+
		"  sahara fleet witness --origin HTTPS_ORIGIN --ca-file CA.pem --token-file ADMIN.token --directory BATCH --output NEW.fleet.json\n"+
		"  sahara fleet backup --key DEVICE.key --node OLD_DIR --archive NEW.tar.age\n"+
		"  sahara fleet verify-backup --origin HTTPS_ORIGIN --ca-file CA.pem --directory BATCH --key DEVICE.key --archive FILE.tar.age --confirm-sha256 HEX --id ID\n"+
		"  sahara fleet restore|finish --origin HTTPS_ORIGIN --ca-file CA.pem --directory BATCH --key DEVICE.key --archive FILE.tar.age --confirm-sha256 HEX --id ID --token-file ADMIN.token --node NEW_OR_PENDING --witness FILE.fleet.json --witness-sha256 HEX --confirm-isolated-current\n"+
		"  sahara site-upgrade --site OLD_DIR --output NEW_DIR --key FILE --backup NEW.tar.age\n"+
		"  sahara upgrade-wizard [--site ABS_DIR]  interactive offline setup site upgrade from schema 22 to 23\n"+
		"  sahara control-upgrade --state-dir OLD_DIR --output NEW_DIR --key FILE.key --backup NEW.tar.age [--apply]\n"+
		"  sahara control-upgrade --state-dir AUTH_DIR --backup FILE.tar.age --key FILE.key --verify --backup-sha256 HEX [--restore-to NEW_DIR --accept-identity-rollback]\n"+
		"  sahara site-retire check|disable|verify|enable --site DIR --archive FILE.tar.age --key FILE.key [--confirm]\n"+
		"  sahara site-recover --site DIR\n"+
		"  "+updatePreflightUsage+"\n"+
		"  sahara update prepare --bundle DIR --trust FILE --trust-sha256 HEX --sequence N --expires UTC\n"+
		"  sahara update verify|stage --bundle DIR --cache DIR --trust FILE --trust-sha256 HEX\n"+
		"  sahara update status --cache DIR --trust FILE --trust-sha256 HEX\n"+
		"  sahara update install|activate|rollback --root DIR --site DIR --cache DIR --trust FILE --trust-sha256 HEX --head new|HEX --sequence N --program-sha256 HEX --snapshot ARCHIVE --key FILE [--confirm]\n"+
		"  sahara update installed --root DIR --site DIR --cache DIR --trust FILE --trust-sha256 HEX --head HEX\n"+
		"  "+updateReconcileUsage+"\n"+
		"  sahara notification-preview [--sample]\n"+
		"  "+notificationFingerprintUsage+"\n"+
		"  sahara backup-wizard [--site ABS_DIR]   interactive offline backup, verify or restore rehearsal\n"+
		"  "+siteBackupsUsage+"\n"+
		"  sahara site-snapshot keygen --key FILE\n"+
		"  sahara site-snapshot create --site DIR --key FILE --output FILE\n"+
		"  sahara site-snapshot verify --input FILE --key FILE [--renew-sensor-https]\n"+
		"  sahara site-snapshot restore --input FILE --key FILE --restore-to NEW_DIR --accept-identity-rollback [--renew-sensor-https]\n"+
		"  sahara site-access-check --current DIR --restored DIR --archive FILE.tar.age --key FILE.key [--sensor-https-receipt HEX] [--json] [--strict]\n"+
		"  sahara site-access-proof keygen|issue|verify [options]  (verify supports --sensor-https-receipt HEX)\n"+
		"  sahara access-baseline keygen|capture|verify|inspect [options]  (see access-baseline --help)\n"+
		"  sahara control-snapshot create|verify|restore [options]  (see control-snapshot --help)\n"+
		"  "+directoryUsage+"\n"+
		"  sahara operator create [--site DIR | --state-dir DIR] --id ID --role ROLE --output NEW.token [--ttl 720h] [--password-stdin]\n"+
		"  sahara operator rotate [--site DIR | --state-dir DIR] --id ID --revision N --output NEW.token [--ttl 720h] [--password-stdin]\n"+
		"  sahara operator oidc-check --state-dir ABS_DIR [--oidc-file ABS.oidc.json]\n"+
		"  sahara operator enroll --state-dir DIR --id ID --role ROLE --subject-stdin [--ttl 720h]\n"+
		"  sahara operator renew --state-dir DIR --id ID --revision N [--ttl 720h]\n"+
		"  sahara operator list|history|role|suspend|resume|revoke [--site DIR | --state-dir DIR] [--id ID] [--role ROLE] [--revision N]\n"+
		"  sahara serve control|sensor|terminal --site DIR\n"+
		"  sahara serve control [--host HOST] [--port PORT]\n"+
		"  sahara serve control --tenant-manifest ABS_JSON [--host HOST] [--port PORT]\n"+
		"  sahara serve sensor  [--host HOST] [--port PORT]\n"+
		"  sahara serve terminal\n"+
		"  sahara serve agent [--host 127.0.0.1] [--port PORT]\n"+
		"  sahara serve access [--host 127.0.0.1] [--port 9082]\n"+
		"  sahara serve local-dns [--port 15353]\n"+
		"  sahara serve local-postgres [--port 15432]\n"+
		"  sahara serve local-modbus [--port 1502]\n"+
		"  sahara serve local-mqtt [--port 11883]\n"+
		"  sahara serve aidecoy --gateway FILE --state-dir DIR [--host HOST] [--port PORT]\n"+
		"  sahara serve trial [--site SITE | --host 127.0.0.1 --port 9085]\n"+
		"  sahara scenario synthesize --input FILE [--revision NUMBER]\n"+
		"  sahara world preview|import --site SITE --spec FILE --input FILE [--approve-sha256 DIGEST]\n"+
		"  sahara world diff --site SITE --before FILE --after FILE\n"+
		"  sahara world ledger init|apply|preview|snapshot|history|verify|advise|serve --state-dir DIR ...\n"+
		"  sahara world maintenance init|apply|preview|snapshot|history|verify|advise|serve --state-dir DIR ...\n"+
		"  sahara world booking init|apply|preview|snapshot|history|verify|advise|serve --state-dir DIR ...\n"+
		"  sahara world training init|apply|preview|snapshot|history|verify|serve --state-dir DIR ...\n"+
		"  sahara world print init|apply|preview|snapshot|history|verify|serve --state-dir DIR ...\n"+
		"  sahara world shipment example --dir NEW_LOCAL_DIR\n"+
		"  sahara world shipment init|apply|preview|snapshot|history|replay|verify|serve --state-dir DIR ... (replay --revision N)\n"+
		"  sahara world resource list | verify --id RESOURCE --sha256 DIGEST\n"+
		"  sahara world resource backup|restore --id RESOURCE --state-dir DIR --artifact FILE --credential PRIVATE_JSON [--sha256 DIGEST]\n"+
		"  sahara world resource runtime init|preview|apply|status|history|run --root PRIVATE_DIR ...\n"+
		"  sahara scenario generate --spec FILE --output DIRECTORY\n"+
		"  sahara scenario preview --spec FILE | diff --spec FILE --against FILE\n"+
		"  sahara trial create --harness ID --source SOURCE --boundary TEXT --provision FILE\n"+
		"  sahara trial normal-observations --task ID --output FILE\n"+
		"  sahara trial adapter --provision FILE --identity FILE --observations FILE\n"+
		"  sahara trial status TRIAL_ID | list\n"+
		"  sahara trial seal --output REPORT.json TRIAL_ID\n"+
		"  sahara trial export --output REPORT.json TRIAL_ID\n"+
		"  sahara trial backup --output FILE\n"+
		"  sahara trial restore --input FILE --state-dir DIR\n"+
		"  sahara trial abort --reason TEXT TRIAL_ID\n"+
		"  sahara trial run --mode selftest --output REPORT.json\n"+
		"  sahara trial verify REPORT.json\n"+
		"  sahara defense-lab compare --input FILE [--history FILE] [--require POLICY]\n"+
		"  sahara defense-lab history --input FILE\n"+
		"  sahara defense-lab workspace --help\n"+
		"  sahara advise --input FILE [--endpoint LOOPBACK_URL --model NAME]\n"+
		"  sahara ai-backup --database FILE --output FILE\n"+
		"  sahara ai-journal archive --state-dir DIR --archive NEW.ai-journal.age --key FILE.key\n"+
		"  sahara ai-journal verify --archive FILE.ai-journal.age --key FILE.key --sha256 HEX [--state-dir DIR]\n"+
		"  sahara ai-journal restore --archive FILE.ai-journal.age --key FILE.key --sha256 HEX --restore-to NEW_DIR [--max-events N]\n"+
		"  sahara ai-migrate --database FILE --output NEW_FILE --max-events N\n"+
		"  sahara agent-deadletter list|audit --state-dir DIR [--after CURSOR] [--limit 1..50]\n"+
		"  sahara agent-deadletter archive --state-dir DIR --item REF --archive NEW.agent.age --key FILE.key\n"+
		"  sahara agent-deadletter verify --archive FILE.agent.age --key FILE.key\n"+
		"  sahara agent-deadletter resolve --state-dir DIR --item REF --archive FILE.agent.age --key FILE.key --confirm-sha256 HEX --decision retire|requeue --approval-file FILE.token\n"+
		"  sahara ai-verify --database FILE\n"+
		"  sahara outbox-verify --database FILE\n"+
		"  sahara archive-outbox --database FILE --output DIR --checkpoint FILE [--segment-bytes N] [--capacity N]\n"+
		"  sahara prune-archived-outbox --database FILE --archive DIR --checkpoint FILE [--capacity N]\n"+
		"  sahara restore-archived-outbox --database FILE --archive DIR --checkpoint FILE [--capacity N]\n"+
		"  sahara verify-archive --archive DIR --checkpoint FILE\n"+
		"  sahara scenario-verify --bundle FILE --gateway FILE\n"+
		"  sahara backup [--state-dir DIR] DESTINATION\n"+
		"  sahara checkpoint [--site DIR | --state-dir DIR] --directory DIR [--interval 24h --keep 7] [--record-status]\n"+
		"  sahara checkpoint [--site DIR | --state-dir DIR] --verify FILE [--restore-to NEW_DIR]\n"+
		"  sahara service-account issue [--site DIR | --state-dir DIR] --id ID --role monitor|siem --output FILE [--ttl 720h]\n"+
		"  sahara service-account list|revoke [--site DIR | --state-dir DIR] [--id ID]\n"+
		"  sahara rollback-export --baseline V15 --snapshot CURRENT --output NEW\n"+
		"  sahara restore [--from-replica] [--state-dir DIR] SOURCE\n"+
		"  sahara verify-audit [--site DIR | --state-dir DIR]\n"+
		"  sahara control-recovery-verify --database DB\n"+
		"  sahara regional-history import --source ABS_DB --manifest ABS_JSON --manifest-sha256 HEX --witness ABS_JSON --witness-sha256 HEX (--sqlite-target ABS_DB | --postgres-config ABS_JSON) --isolated-target\n"+
		"  sahara regional-history verify --manifest ABS_JSON --manifest-sha256 HEX --witness ABS_JSON --witness-sha256 HEX (--sqlite-target ABS_DB | --postgres-config ABS_JSON) --isolated-target\n"+
		"  sahara regional-review init --config ABS_JSON\n"+
		"  sahara regional-review verify --config ABS_JSON [--expect-head SHA256]\n"+
		"  sahara regional-activity preview --state-dir DIR\n"+
		"  sahara regional-activity init --config ABS_JSON\n"+
		"  sahara regional-activity migrate --state-dir DIR --config ABS_JSON --expect-source-head SHA256 [--expect-pair-commit UUID]\n"+
		"  sahara regional-activity verify --config ABS_JSON [--expect-head SHA256]\n"+
		"  sahara verify-report REPORT.json\n"+
		"  sahara case-key --private FILE --public FILE\n"+
		"  sahara case-key --site STOPPED_SITE --public FILE\n"+
		"  sahara case-verify --public FILE [--coverage] CASE.json\n"+
		"  sahara case-verify --public FILE --manifest FILE [--sign-site SITE | --sign-seed FILE] [--sources FILE] [--attachment FILE ...] CASE.json ...\n"+
		"  sahara case-compare --public FILE.pub [--json] [--html NEW.case-compare.html] [--language zh|en] LEFT.json RIGHT.json\n"+
		"  sahara defense-review plan|audit|verify|queue\n"+
		"  sahara defense-review verify-regression --case FILE --case-public FILE --report FILE\n"+
		"  sahara terminal-health [--check-banner] [--host 127.0.0.1] [--port PORT]\n"+
		"  sahara health --url URL\n"+
		"  sahara version [--json]\n")
}

func runInit(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("init", flag.ContinueOnError)
	flags.SetOutput(stderr)
	output := flags.String("output", ".env", "deployment environment file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("init accepts only --output")
	}
	secrets, err := newSecrets(6)
	if err != nil {
		return err
	}
	evidenceKey, err := fernet.GenerateKey()
	if err != nil {
		return err
	}
	document := strings.Join([]string{
		"# Sahara deployment secrets. Keep private (0600 on Unix, restricted ACL on Windows) and never commit.",
		"TRAP_STATE_DIR=data",
		"TRAP_ADMIN_TOKEN=" + secrets[0],
		"TRAP_APPROVER_TOKEN=" + secrets[5],
		"TRAP_SENSOR_TOKEN=" + secrets[1],
		"TRAP_PRIVACY_KEY=" + secrets[2],
		"TRAP_AUDIT_KEY=" + secrets[3],
		"TRAP_EVIDENCE_KEY=" + evidenceKey,
		"TRAP_SENSOR_ID=edge-01",
		"TRAP_ALLOW_LEGACY_SENSORS=false",
		"TRAP_CONTROL_URL=http://127.0.0.1:9000",
		"TRAP_CONTROL_ALLOW_HTTP=false",
		"TRAP_CONTROL_TLS_CERT=",
		"TRAP_CONTROL_TLS_KEY=",
		"TRAP_SENSOR_TLS_CERT=",
		"TRAP_SENSOR_TLS_KEY=",
		"TRAP_SENSOR_TLS_CA=",
		"TRAP_TRIAL_PORT=9085",
		"TRAP_TRIAL_TLS_CERT=",
		"TRAP_TRIAL_TLS_KEY=",
		"TRAP_TRIAL_ALLOW_HTTP=false",
		"TRAP_AGENT_ENABLED=true",
		"TRAP_AGENT_PORT=9090",
		"TRAP_RETENTION_DAYS=7",
		"TRAP_MAX_EVENTS=100000",
		"TRAP_SPOOL_LIMIT=10000",
		"TRAP_MINIMUM_DISK_MB=64",
		"",
	}, "\n")
	if err := writeExclusiveFile(*output, []byte(document)); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Created %s. Read TRAP_ADMIN_TOKEN from the file; no secrets were printed.\n", *output)
	return err
}

func newSecrets(count int) ([]string, error) {
	result := make([]string, count)
	seen := map[string]bool{}
	for index := range result {
		for {
			raw := make([]byte, 48)
			if _, err := rand.Read(raw); err != nil {
				return nil, err
			}
			value := base64.RawURLEncoding.EncodeToString(raw)
			if !seen[value] {
				seen[value] = true
				result[index] = value
				break
			}
		}
	}
	return result, nil
}

func writeExclusiveFile(path string, body []byte) error {
	directory := filepath.Dir(path)
	if err := privatefile.MkdirAll(directory); err != nil {
		return err
	}
	return privatefile.WriteExclusive(path, body)
}

func runServe(ctx context.Context, args []string, stderr io.Writer) error {
	if len(args) > 0 && localProtocolPorts[args[0]] != 0 {
		return serveLocalProtocol(ctx, args[0], args[1:], stderr)
	}
	if len(args) > 0 && args[0] == "aidecoy" {
		return serveAIDecoy(ctx, args[1:], stderr)
	}
	if len(args) > 0 && args[0] == "access" {
		return serveAccess(ctx, args[1:], stderr)
	}
	if len(args) == 0 {
		return errors.New("serve requires control, sensor, terminal, agent, publicai, gateway, trial, access, local-dns, local-postgres, local-modbus, or local-mqtt")
	}
	role := args[0]
	if role != "control" && role != "sensor" && role != "terminal" && role != "agent" && role != "publicai" && role != "gateway" && role != "trial" {
		return errors.New("serve role must be control, sensor, terminal, agent, publicai, gateway, trial, access, local-dns, local-postgres, local-modbus, or local-mqtt")
	}
	flags := flag.NewFlagSet("serve "+role, flag.ContinueOnError)
	flags.SetOutput(stderr)
	hostDefault := strings.TrimSpace(os.Getenv("SAHARA_BIND"))
	if hostDefault == "" {
		hostDefault = "127.0.0.1"
	}
	host := flags.String("host", hostDefault, "listen address")
	port := flags.Int("port", 0, "listen port")
	stateDir := flags.String("state-dir", "", "state directory override")
	site := flags.String("site", "", "isolated loopback site created by setup")
	tenantManifest := flags.String("tenant-manifest", "", "private shared control tenant manifest")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("serve has unexpected positional arguments")
	}
	var siteSet, stateSet, tenantSet bool
	flags.Visit(func(f *flag.Flag) {
		siteSet = siteSet || f.Name == "site"
		stateSet = stateSet || f.Name == "state-dir"
		tenantSet = tenantSet || f.Name == "tenant-manifest"
	})
	if tenantSet {
		if role != "control" || *tenantManifest == "" || stateSet || siteSet {
			return errors.New("serve control --tenant-manifest requires a private manifest and cannot be combined with site or state-directory overrides")
		}
		if *port == 0 {
			*port = 9000
		}
		if *port < 1 || *port > 65535 {
			return errors.New("listen port is outside 1-65535")
		}
		return serveTenantCenter(ctx, *tenantManifest, net.JoinHostPort(*host, strconv.Itoa(*port)))
	}
	if siteSet {
		if flags.NFlag() != 1 || *site == "" {
			return errors.New("serve --site requires a directory and cannot be combined with overrides")
		}
		if role == "trial" {
			return serveSiteTrial(ctx, *site)
		}
		return serveLocalRole(ctx, *site, role)
	}
	cfg, err := config.Load(*stateDir)
	if err != nil {
		return err
	}
	if cfg.SensorTLSCert != "" && role != "sensor" {
		return errors.New("sensor TLS settings require the sensor role")
	}
	if role != "gateway" {
		release, err := holdStandaloneServeAccess(cfg.StateDir)
		if err != nil {
			return err
		}
		defer release()
	}
	if *port == 0 {
		switch role {
		case "control":
			*port = 9000
		case "sensor":
			*port = cfg.HTTPPort
		case "terminal":
			*port = cfg.SSHPort
		case "agent":
			*port = cfg.AgentPort
		case "publicai":
			*port = 9084
		case "gateway":
			*port = 9099
		case "trial":
			*port = cfg.TrialPort
		}
	}
	if *port < 1 || *port > 65535 {
		return errors.New("listen port is outside 1-65535")
	}
	address := net.JoinHostPort(*host, strconv.Itoa(*port))
	if role == "trial" && !strings.EqualFold(*host, "localhost") &&
		(net.ParseIP(*host) == nil || !net.ParseIP(*host).IsLoopback()) && cfg.TrialTLSCert == "" && !cfg.TrialAllowHTTP {
		return errors.New("a non-loopback trial listener requires TLS or explicit TRAP_TRIAL_ALLOW_HTTP=true")
	}
	switch role {
	case "control":
		// A --site launch takes its own exclusive role lock. Only the
		// independent --state-dir path needs a maintenance lease here.
		releaseProfile, err := controlProfileLease(cfg.StateDir, false)
		if err != nil {
			return err
		}
		defer releaseProfile()
		return serveControl(ctx, cfg, address)
	case "sensor":
		return serveSensor(ctx, cfg, address)
	case "agent":
		return serveAgent(ctx, cfg, address)
	case "publicai":
		return servePublicAI(ctx, cfg, address)
	case "gateway":
		return serveGateway(ctx, cfg, address)
	case "trial":
		return serveTrial(ctx, cfg, address)
	default:
		return serveTerminal(ctx, cfg, address)
	}
}

func serveAccess(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("serve access", flag.ContinueOnError)
	flags.SetOutput(stderr)
	host := flags.String("host", "127.0.0.1", "loopback listen address")
	port := flags.Int("port", 9082, "listen port")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !net.ParseIP(*host).IsLoopback() || *port < 1 || *port > 65535 {
		return errors.New("access requires a loopback listen address and port 1-65535")
	}
	gateway, err := access.New(os.Getenv("TRAP_ACCESS_USER"), os.Getenv("TRAP_ACCESS_PASSWORD_HASH"), os.Getenv("TRAP_ACCESS_ORIGIN"), "http://127.0.0.1:9000")
	if err != nil {
		return err
	}
	slog.Info("access_started", "component", "access")
	return httpserver.Run(ctx, httpserver.Defaults(net.JoinHostPort(*host, strconv.Itoa(*port))), gateway.Handler())
}

func serveControl(ctx context.Context, cfg config.Config, address string) error {
	if err := checkWriterSchema(ctx, cfg.StateDir); err != nil {
		return err
	}
	server, err := control.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer server.Close()
	_, server.ManagedLocal = ctx.Value(siteReadyKey{}).(func() error)
	slog.Info("control_started", "component", "control", "version", control.Version, "address", address)
	err = server.Serve(ctx, address)
	if err != nil {
		return err
	}
	slog.Info("control_stopped", "component", "control")
	return nil
}

func openHTTPSensorWithScenario(ctx context.Context, cfg config.Config, component string) (*sensor.Runtime, *scenario.Bundle, error) {
	// The public model adapter reuses the HTTP runtime but has no business workspace.
	if component != "sensor" {
		cfg.SimFlowEnabled = false
	}
	runtime, err := sensor.NewHTTP(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	if cfg.CorrelationKey == "" {
		slog.Warn("correlation_key_fallback", "component", component,
			"detail", "TRAP_CORRELATION_KEY is unset; credential chains are per-node and may be incomplete across nodes")
	}
	bundle, err := loadScenarioBundle(cfg.ScenarioBundle)
	if err != nil {
		_ = runtime.Close()
		return nil, nil, err
	}
	if err := runtime.SetScenarioBundle(bundle, cfg.ScenarioRole); err != nil {
		_ = runtime.Close()
		return nil, nil, err
	}
	return runtime, bundle, nil
}

func serveSensor(ctx context.Context, cfg config.Config, address string) error {
	if err := validateSwarmListener(cfg, address); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	certificate, err := loadSensorTLS(cfg)
	if err != nil {
		return err
	}
	if certificate != nil {
		name, _, _ := strings.Cut(host, "%")
		if ip := net.ParseIP(name); (ip.IsLoopback() || strings.EqualFold(name, "localhost")) && certificate.Leaf.VerifyHostname(name) != nil {
			return errors.New("sensor TLS certificate does not cover the loopback listener")
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runtime, _, err := openHTTPSensorWithScenario(runCtx, cfg, "sensor")
	if err != nil {
		return err
	}
	lures, err := lureproto.ListenHostTLS(runtime, host, certificate)
	if err != nil {
		_ = runtime.Close()
		return err
	}
	runtime.LureReport = lures.Report
	runtime.ProtocolServices = lures.ProtocolServices
	stopLocal, err := runtime.StartLocalModels(runCtx, cancel)
	if err != nil {
		_ = lures.Close()
		_ = runtime.Close()
		return err
	}
	defer stopLocal()
	runtime.WorkflowBuild = control.Version
	done := runtime.Start(runCtx)
	defer func() {
		cancel()
		_ = lures.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			slog.Warn("sensor_sync_stop_timeout", "component", "sensor")
		}
		_ = runtime.Close()
	}()
	lureDone := make(chan error, 1)
	go func() {
		err := lures.Serve(runCtx)
		if err != nil {
			cancel()
		}
		lureDone <- err
	}()
	serverConfig := httpserver.Defaults(address)
	serverConfig.TLSCertificate = certificate
	serverConfig.OnListening = runtime.SetListening
	serverConfig.Traffic = &runtime.Traffic
	slog.Info("sensor_started", "component", "sensor", "address", address, "tls", certificate != nil)
	httpErr := httpserver.Run(runCtx, serverConfig, runtime.Handler())
	cancel()
	return errors.Join(httpErr, <-lureDone)
}

func serveAgent(ctx context.Context, cfg config.Config, address string) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	gateway, err := agentgateway.New(runCtx, cfg)
	if err != nil {
		return err
	}
	done := gateway.Start(runCtx)
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			slog.Warn("agent_sync_stop_timeout", "component", "agent")
		}
		_ = gateway.Close()
	}()
	serverConfig := httpserver.Defaults(address)
	slog.Info("agent_gateway_started", "component", "agent", "address", address)
	return httpserver.Run(runCtx, serverConfig, gateway.Handler())
}

func servePublicAI(ctx context.Context, cfg config.Config, address string) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runtime, bundle, err := openHTTPSensorWithScenario(runCtx, cfg, "publicai")
	if err != nil {
		return err
	}
	publicaiCfg := publicai.DefaultConfig()
	publicaiCfg.EnableOllama = cfg.PublicAIOllama
	if bundle != nil {
		if bundle.Spec.ModelID != "" {
			publicaiCfg.Model = bundle.Spec.ModelID
		}
		if bundle.Spec.ProjectName != "" {
			publicaiCfg.ServiceName = bundle.Spec.ProjectName
		}
	} else if cfg.NarrativeProfile != "" {
		publicaiCfg.ServiceName = runtime.Persona.Service
	}
	if cfg.PublicAILatencyMS > 0 {
		publicaiCfg.LatencyMedian = time.Duration(cfg.PublicAILatencyMS) * time.Millisecond
	}
	adapter, err := publicai.New(runtime, publicaiCfg)
	if err != nil {
		_ = runtime.Close()
		return err
	}
	defer adapter.Close()
	done := runtime.Start(runCtx)
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			slog.Warn("publicai_sync_stop_timeout", "component", "publicai")
		}
		_ = runtime.Close()
	}()
	serverConfig := httpserver.Defaults(address)
	slog.Info("publicai_started", "component", "publicai", "address", address)
	return httpserver.Run(runCtx, serverConfig, adapter.Handler())
}

// serveGateway runs the Envoy external_processor decision endpoint. It shares
// the control store so rules edited in the workbench apply immediately.
func serveGateway(ctx context.Context, cfg config.Config, address string) error {
	release, err := HoldGatewayControl(ctx, cfg.StateDir)
	if err != nil {
		return err
	}
	defer release()
	database, err := store.OpenWriter(ctx, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey, cfg.RecoveryReplica)
	if err != nil {
		return err
	}
	defer database.Close()
	defaultCluster := os.Getenv("TRAP_GATEWAY_DEFAULT_CLUSTER")
	if defaultCluster == "" {
		defaultCluster = "default"
	}
	decider, err := gateway.NewDecider(database, nil, 30*time.Minute, gateway.ActionMirror, func(sni, host string) string {
		return defaultCluster
	})
	if err != nil {
		return err
	}
	decider.SourceRef = func(ip string) string { return privacy.Digest(cfg.PrivacyKey, "source-v1:"+ip, 32) }
	extract := func(ctx context.Context, md map[string]string) (gateway.Input, bool) {
		// x-sahara-source is injected by the Lua filter after stripping any
		// client-supplied copy, so it is trusted over forwarded headers.
		peer := md["x-sahara-source"]
		if net.ParseIP(peer) == nil {
			peer = md["source_ip"]
		}
		if net.ParseIP(peer) == nil {
			peer = md["x-envoy-external-address"]
		}
		if net.ParseIP(peer) == nil {
			return gateway.Input{}, false
		}
		port := 443
		if raw := md["x-sahara-port"]; raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil {
				port = parsed
			}
		}
		return gateway.Input{SourceIP: peer, SNI: md["sni"], Host: md[":authority"], Method: md[":method"],
			Path: md[":path"], UserAgent: md["user-agent"], Port: port}, true
	}
	recorder := func(ctx context.Context, in gateway.Input, v gateway.Verdict) {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := decider.Record(cctx, in, v); err != nil {
			slog.Warn("gateway_decision_not_recorded", "component", "gateway", "error_class", "store")
		}
	}
	server := gatewayext.New(decider, address, extract, recorder)
	server.Debug = os.Getenv("TRAP_GATEWAY_DEBUG") == "true"
	grpcServer := grpc.NewServer(grpc.MaxRecvMsgSize(1<<20), grpc.MaxSendMsgSize(1<<20))
	gatewayext.Register(grpcServer, server)
	healthpb.RegisterHealthServer(grpcServer, health.NewServer())
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		grpcServer.GracefulStop()
	}()
	slog.Info("gateway_started", "component", "gateway", "address", address, "default_cluster", defaultCluster)
	return grpcServer.Serve(listener)
}

func serveTerminal(ctx context.Context, cfg config.Config, address string) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runtime, err := sensor.NewTerminal(runCtx, cfg)
	if err != nil {
		return err
	}
	if cfg.CorrelationKey == "" {
		slog.Warn("correlation_key_fallback", "component", "terminal",
			"detail", "TRAP_CORRELATION_KEY is unset; credential chains are per-node and may be incomplete across nodes")
	}
	planted, err := loadTerminalScenario(runtime, cfg.ScenarioBundle, cfg.ScenarioRole)
	if err != nil {
		_ = runtime.Close()
		return err
	}
	if cfg.SSHRequirePlanted && len(planted) == 0 {
		_ = runtime.Close()
		return errors.New("TRAP_SSH_REQUIRE_PLANTED requires a scenario with credentials for the selected SSH role")
	}
	server, err := terminal.NewServer(runtime)
	if err != nil {
		cancel()
		_ = runtime.Close()
		return err
	}
	server.Credentials = planted
	runtime.WorkflowBuild = control.Version
	done := runtime.Start(runCtx)
	defer func() {
		shutdownCtx, stopShutdown := context.WithTimeout(context.Background(), 10*time.Second)
		shutdownErr := server.Shutdown(shutdownCtx)
		stopShutdown()
		if shutdownErr != nil {
			slog.Warn("terminal_connection_stop_timeout", "component", "terminal")
		}
		cancel()
		stopped := false
		select {
		case <-done:
			stopped = true
		case <-time.After(5 * time.Second):
			slog.Warn("terminal_sync_stop_timeout", "component", "terminal")
		}
		if stopped && shutdownErr == nil {
			drainCtx, stopDrain := context.WithTimeout(context.Background(), 5*time.Second)
			if err := runtime.Synchronize(drainCtx); err != nil {
				slog.Warn("terminal_final_drain_failed", "component", "terminal", "delivery", "queued")
			} else {
				slog.Info("terminal_final_drain_completed", "component", "terminal")
			}
			stopDrain()
		}
		_ = runtime.Close()
	}()
	slog.Info("terminal_started", "component", "terminal", "address", address)
	return server.Serve(runCtx, address)
}

func runBackup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "state directory override")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("backup requires one destination")
	}
	cfg, err := config.Load(*stateDir)
	if err != nil {
		return err
	}
	if err := cfg.RequireSecrets("control"); err != nil {
		return err
	}
	release, err := holdSiteAccess("", cfg.StateDir)
	if err != nil {
		return err
	}
	defer release()
	if err := outsideControl(cfg.StateDir, flags.Arg(0)); err != nil {
		return err
	}
	if err := snapshotControl(ctx, cfg, flags.Arg(0)); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Created a consistent control database backup. Back up the deployment environment and TLS keys separately.")
	return err
}

func runRestore(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	fromReplica := flags.Bool("from-replica", false, "recover from a stopped independent control replica")
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "empty destination state directory")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("restore requires one source backup")
	}
	cfg, err := config.Load(*stateDir)
	if err != nil {
		return err
	}
	if err := cfg.RequireSecrets("control"); err != nil {
		return err
	}
	restore := backup.Restore
	if *fromReplica {
		restore = restoreReplica
	}
	target, err := restore(ctx, flags.Arg(0), cfg.StateDir, cfg.AuditKey)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Restored and verified %s. Restore the matching deployment environment and TLS keys before starting the center.\n", target)
	return err
}

func runVerifyAudit(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("verify-audit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	site := flags.String("site", "", "site created by setup")
	stateDir := flags.String("state-dir", "", "state directory override")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("verify-audit accepts only --site or --state-dir")
	}
	cfg, err := controlConfig(*site, *stateDir)
	if err != nil {
		return err
	}
	if err := cfg.RequireSecrets("control"); err != nil {
		return err
	}
	release, err := holdSiteAccess(*site, cfg.StateDir)
	if err != nil {
		return err
	}
	defer release()
	path := filepath.Join(cfg.StateDir, "control.db")
	if _, err = privatefile.StatRegular(path); err != nil || privatefile.CheckDatabase(path) != nil {
		return errors.New("verify-audit needs an existing private control database")
	}
	quiet, err := guardQuietPrevious(ctx, path)
	if err != nil {
		return err
	}
	open := openVerificationDatabase
	if quiet != nil {
		defer quiet.release()
		open = snapshotDatabase
	}
	db, err := open(path)
	if err != nil {
		return errors.New("cannot open control database for read-only audit verification")
	}
	defer db.Close()
	database := store.Store{DB: db, AuditKey: []byte(cfg.AuditKey)}
	valid, err := database.VerifyAudit(ctx)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("audit verification failed")
	}
	if quiet != nil && !quiet.unchanged(ctx) {
		return errSnapshotChanged
	}
	_, err = fmt.Fprintln(stdout, "Audit chain verified. Use an external checkpoint to detect whole-tail truncation.")
	return err
}

func runVerifyReport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("verify-report", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "state directory override")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("verify-report requires one JSON file")
	}
	cfg, err := config.Load(*stateDir)
	if err != nil {
		return err
	}
	if err := requireAuditKey(cfg); err != nil {
		return err
	}
	file, err := os.Open(flags.Arg(0))
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxReportBytes+1))
	if err != nil {
		return err
	}
	if len(raw) == 0 || len(raw) > maxReportBytes {
		return errors.New("report is empty or exceeds 64 MiB")
	}
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return errors.New("report JSON is ambiguous or invalid")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var report evidence.SignedReport
	if err := decoder.Decode(&report); err != nil {
		return errors.New("report JSON is invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("report has trailing JSON")
	}
	if !evidence.VerifyReport([]byte(cfg.AuditKey), report) {
		return errors.New("report verification failed")
	}
	if report.Payload["format"] == trial.Format {
		if err := trial.VerifyReport(report, []byte(cfg.AuditKey)); err != nil {
			return fmt.Errorf("trial event verification failed: %w", err)
		}
		_, err := fmt.Fprintln(stdout, "Trial report HMAC, adapter event signatures, controller receipts, and event chain verified. This does not attest to runtime behavior or observation completeness.")
		return err
	}
	_, err = fmt.Fprintln(stdout, "Investigation report signature and SHA-256 verified.")
	return err
}

func runTerminalHealth(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("terminal-health", flag.ContinueOnError)
	flags.SetOutput(stderr)
	stateDir := flags.String("state-dir", "", "state directory override")
	host := flags.String("host", "127.0.0.1", "SSH listener host")
	port := flags.Int("port", 0, "SSH listener port")
	checkBanner := flags.Bool("check-banner", false, "also open an SSH connection for explicit banner diagnosis")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("terminal-health has unexpected positional arguments")
	}
	cfg, err := config.Load(*stateDir)
	if err != nil {
		return err
	}
	if *port == 0 {
		*port = cfg.SSHPort
	}
	file, err := os.Open(filepath.Join(cfg.StateDir, "terminal-health.json"))
	if err != nil {
		return errors.New("terminal health snapshot is unavailable")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 64<<10))
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	var health struct {
		Updated          float64        "json:\"updated\""
		Pending          int            "json:\"pending\""
		DeliveryFailures uint64         "json:\"delivery_failures\""
		Terminal         sensor.Metrics "json:\"terminal\""
		Listening        bool           "json:\"listening\""
	}
	if err := decoder.Decode(&health); err != nil || health.Pending < 0 {
		return errors.New("terminal health snapshot is invalid")
	}
	now := float64(time.Now().UnixNano()) / 1e9
	if health.Updated <= 0 || now-health.Updated > 30 || health.Updated-now > 5 {
		return errors.New("terminal health snapshot is stale")
	}
	if health.Pending != 0 {
		return errors.New("terminal delivery queue is not drained")
	}
	if !health.Listening {
		return errors.New("terminal SSH listener is unavailable")
	}
	if !*checkBanner {
		_, err = fmt.Fprintln(stdout, "Terminal delivery and listener status are healthy.")
		return err
	}
	address := net.JoinHostPort(*host, strconv.Itoa(*port))
	connection, err := net.DialTimeout("tcp", address, 2*time.Second)
	if err != nil {
		return err
	}
	defer connection.Close()
	_ = connection.SetReadDeadline(time.Now().Add(2 * time.Second))
	banner := make([]byte, 256)
	count, err := connection.Read(banner)
	if err != nil || count == 0 || !strings.HasPrefix(string(banner[:count]), "SSH-2.0-") {
		return errors.New("terminal SSH banner is unavailable")
	}
	_, err = fmt.Fprintln(stdout, "Terminal delivery and SSH listener are healthy.")
	return err
}

func runProbe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("health", flag.ContinueOnError)
	flags.SetOutput(stderr)
	rawURL := flags.String("url", "", "health endpoint URL")
	timeout := flags.Duration("timeout", 3*time.Second, "request timeout")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("health has unexpected positional arguments")
	}
	parsed, err := url.Parse(*rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return errors.New("health URL must be an absolute HTTP(S) URL")
	}
	if *timeout <= 0 || *timeout > 30*time.Second {
		return errors.New("health timeout must be between 0 and 30 seconds")
	}
	requestCtx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("health endpoint returned HTTP %d", response.StatusCode)
	}
	_, err = fmt.Fprintln(stdout, "HTTP health endpoint is ready.")
	return err
}
