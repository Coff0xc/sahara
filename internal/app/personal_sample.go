package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

var (
	errSampleStopped = errors.New("未能核对正在运行的个人站点，未发送示例。请先启动站点并用 local --status 确认三个服务就绪。")
	errSampleUnknown = errors.New("未能确认示例访问的完整记录。请求可能已写入或排队，请先查看站点状态和事件检索，不要连续重发。")
)

// recordPersonalSample never creates a site or changes service settings. The
// single request goes through the usual sensor and delivery pipeline. Only a
// matching, newly committed observation with both an evidence row and export
// sequence can produce a reference. No raw evidence is requested or opened.
func recordPersonalSample(ctx context.Context, dir string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	root, err := storage.CanonicalDirectory(dir)
	if err != nil || runSiteStatus(ctx, []string{"--site", root, "--json"}, io.Discard, io.Discard) != nil {
		return errSampleStopped
	}
	site, err := readLocalSite(root)
	if err != nil {
		return errSampleStopped
	}
	cfg, err := site.roleConfig(root, "sensor")
	if err != nil || cfg.PrivacyKey == "" || cfg.SensorID != site.NodeID+"-http" {
		return errSampleStopped
	}

	path := filepath.Join(root, "control", "control.db")
	var before os.FileInfo
	for _, suffix := range []string{"", "-wal", "-shm"} {
		f, err := storage.OpenPrivate(path + suffix)
		if err != nil {
			return errSampleStopped
		}
		info, err := f.Stat()
		if errors.Join(err, f.Close()) != nil {
			return errSampleStopped
		}
		if suffix == "" {
			before = info
		}
	}
	db, err := openVerificationDatabase(path)
	if err != nil {
		return errSampleStopped
	}
	defer db.Close()
	var schema int
	var high int64
	var stream string
	const snapshot = `SELECT uuid,COALESCE((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0) FROM siem_stream WHERE id=1`
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema) != nil || schema != store.SchemaVersion ||
		db.QueryRowContext(ctx, snapshot).Scan(&stream, &high) != nil || stream == "" || high < 0 ||
		ctx.Err() != nil || roleOwnership(root, "control") != "held" {
		return errSampleStopped
	}
	if _, err := fmt.Fprintln(out, "将向本机 HTTP 采集器发送一次合成访问。记录会按本站策略留存并计入统计。"); err != nil {
		return err
	}
	agent := "Sahara-Local-Sample/1 " + rand.Text()
	start := time.Now()
	status, err := localStatusProbe(ctx, root, site, agent)
	finish := time.Now()
	if err != nil || status != http.StatusOK || roleOwnership(root, "control") != "held" {
		return errSampleUnknown
	}
	// A half-hour grouping boundary may pass while the request is in flight.
	first := privacy.HTTPGroup(cfg.PrivacyKey, "127.0.0.1", agent, start)
	last := privacy.HTTPGroup(cfg.PrivacyKey, "127.0.0.1", agent, finish)
	const receipt = `SELECT COUNT(*),COALESCE(MIN(e.id),'') FROM sessions s
	JOIN events e ON e.session_id=s.id
	JOIN requests r ON r.event_id=e.id
	JOIN event_evidence ev ON ev.event_id=e.id
	JOIN siem_offsets so ON so.kind='interaction' AND so.source_id=e.id
	JOIN siem_stream st ON st.id=1
	WHERE s.sensor_id=? AND s.session_key IN (?,?) AND s.transport='http'
	AND ev.node_id=? AND length(ev.sealed)>0 AND e.method='GET' AND e.target='status'
	AND e.seq=1 AND so.sequence>? AND st.uuid=?`
	var count int
	var id string
	err = db.QueryRowContext(ctx, receipt, cfg.SensorID, first, last, site.NodeID, high, stream).Scan(&count, &id)
	after, statErr := os.Lstat(path)
	parsed, parseErr := uuid.Parse(id)
	if err != nil || count != 1 || statErr != nil || !os.SameFile(before, after) || parseErr != nil || parsed.String() != id || parsed == uuid.Nil {
		return errSampleUnknown
	}
	_, err = fmt.Fprintf(out, "示例访问已确认。HTTP 200，中心已保存一条事件、加密证据和导出序号。\n事件 ID  %s\n在控制台打开“事件检索”，把此 ID 粘贴到“精确事件 ID”，点击“检索”后选择“查看会话”。\n", id)
	return err
}
