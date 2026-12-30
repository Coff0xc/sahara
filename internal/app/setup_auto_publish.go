package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

type setupAutoPlan struct {
	Revision int                 `json:"revision"`
	Cards    []store.ReleaseCard `json:"cards"`
}

type setupAutoPreview struct {
	setupAutoPlan
	OK     bool   `json:"ok"`
	Reason string `json:"reason"`
	Digest string `json:"plan_sha256"`
}

var errSetupApproval = errors.New("当前策略不允许直接发布，请按站点授权和审批流程操作")
var errSetupChanged = errors.New("新站计划或注册信息已变化，请核对版本和节点，未自动重试")

// Only the new site's supervisor can call this step. Pin the address to the
// manifest made in this invocation, never to a URL supplied by the caller.
func (s setupAutoResult) publish(ctx context.Context, runner *localSupervisor, admin string, out io.Writer) error {
	if runner.site != s.localSite || runner.root != s.Directory || len(runner.children) != len(localRoles) || admin == "" {
		return errSetupChanged
	}
	addr := s.address("control")
	transport := &http.Transport{
		DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != addr {
				return nil, errSetupChanged
			}
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
			if err != nil {
				return nil, err
			}
			// Check ownership after connecting, before sending any authorization.
			for _, child := range runner.children {
				select {
				case <-child.done:
					conn.Close()
					return nil, errSetupChanged
				default:
				}
			}
			if roleOwnership(s.Directory, "control") != "held" {
				conn.Close()
				return nil, errSetupChanged
			}
			return conn, nil
		},
	}
	defer transport.CloseIdleConnections()
	if _, err := fmt.Fprintln(out, "正在等待本机节点心跳并核对四层草案…"); err != nil {
		return err
	}
	if err := s.publishPlan(ctx, transport, admin, time.Second); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "已发布版本 1，节点 %s 已回执并通过检查。控制台 http://%s，登录时使用新站 control/.env 中的管理员令牌，请勿分享。\n", s.NodeID, addr)
	return err
}

func (s setupAutoResult) matches(plan setupAutoPlan, revision int) bool {
	if plan.Revision != revision || len(plan.Cards) != 1 {
		return false
	}
	card := plan.Cards[0]
	return card.Node == s.NodeID && card.Generation == 1 && card.Language == "auto" && !card.RequirePurchase && !card.RequireArtifact &&
		len(card.Services) > 0 && slices.Equal(card.Services, s.Services)
}

func (s setupAutoResult) publishPlan(ctx context.Context, transport http.RoundTripper, admin string, interval time.Duration) error {
	// RoundTrip does not follow redirects. Only GETs may be polled. A lost
	// acknowledgement must not cause a second publish or a new revision.
	call := func(ctx context.Context, query string, change any, result any) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		method := http.MethodGet
		var body io.Reader
		if change != nil {
			raw, err := json.Marshal(change)
			if err != nil {
				return err
			}
			method, body = http.MethodPut, bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, "http://"+s.address("control")+"/api/v1/swarm"+query, body)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+admin)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			return errors.New("无法核对本机控制台响应，请检查发布记录")
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusForbidden, http.StatusUnauthorized:
			return errSetupApproval
		case http.StatusConflict:
			return errSetupChanged
		case http.StatusOK:
			if boundedSiteJSON(resp.Body, result) {
				return nil
			}
		}
		return errors.New("本机控制台未返回有效确认，请检查发布记录")
	}
	wait := func(check func(context.Context) (bool, error), failure string) error {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		for {
			if err := ctx.Err(); err != nil {
				return errors.New(failure)
			}
			ok, err := check(ctx)
			if err != nil || ok {
				return err
			}
			select {
			case <-ctx.Done():
				return errors.New(failure)
			case <-time.After(interval):
			}
		}
	}
	var digest string
	err := wait(func(ctx context.Context) (bool, error) {
		var preview setupAutoPreview
		if err := call(ctx, "?view=auto", nil, &preview); err != nil {
			return false, err
		}
		if preview.Reason == "approval_required" {
			return false, errSetupApproval
		}
		if !preview.OK && preview.Reason == "no_capacity" && preview.Revision == 0 {
			return false, nil
		}
		hash, err := hex.DecodeString(preview.Digest)
		if err != nil || len(hash) != 32 || !preview.OK || preview.Reason != "ok" || !s.matches(preview.setupAutoPlan, 0) {
			return false, errSetupChanged
		}
		digest = preview.Digest
		return true, nil
	}, "节点心跳或容量未就绪，未提交发布，请检查节点状态与策略")
	if err != nil {
		return err
	}
	var ack setupAutoPreview
	change := map[string]any{"action": "auto", "expected": 0, "confirm": true, "plan_sha256": digest}
	if err := call(ctx, "", change, &ack); err != nil {
		return err
	}
	if !ack.OK || ack.Digest != digest || !s.matches(ack.setupAutoPlan, 1) {
		return errSetupChanged
	}
	return wait(func(ctx context.Context) (bool, error) {
		var status struct {
			Plan  setupAutoPlan   `json:"plan"`
			Ready map[string]bool `json:"ready"`
		}
		if err := call(ctx, "?light=1", nil, &status); err != nil {
			return false, err
		}
		if !s.matches(status.Plan, 1) {
			return false, errSetupChanged
		}
		return status.Ready[s.NodeID], nil
	}, "版本 1 已保存，尚未收到就绪回执，请检查节点与发布历史")
}
