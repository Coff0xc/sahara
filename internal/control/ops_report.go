package control

import (
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/opsreport"
)

func (s *Server) opsReportRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/reports/operations", s.admin(http.HandlerFunc(s.operationsReport)))
}

type reportOptions struct {
	window           opsreport.Window
	format, language string
}

func parseReportOptions(raw string, now time.Time) (reportOptions, bool) {
	if len(raw) > 512 {
		return reportOptions{}, false
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return reportOptions{}, false
	}
	for key, values := range q {
		switch key {
		case "timezone", "end", "days", "format", "language", "period", "period_start", "week_start":
		default:
			return reportOptions{}, false
		}
		if len(values) != 1 || values[0] == "" {
			return reportOptions{}, false
		}
	}
	options := reportOptions{format: q.Get("format"), language: q.Get("language")}
	if options.format == "" {
		options.format = "json"
	}
	if options.language == "" {
		options.language = "zh"
	}
	if options.format != "json" && options.format != "html" || options.language != "zh" && options.language != "en" {
		return reportOptions{}, false
	}
	zone := q.Get("timezone")
	if period := q.Get("period"); period != "" {
		if zone == "" || q.Has("end") || q.Has("days") {
			return reportOptions{}, false
		}
		options.window, err = opsreport.NewCalendarWindow(zone, period, q.Get("week_start"), q.Get("period_start"), now)
	} else {
		if q.Has("week_start") || q.Has("period_start") {
			return reportOptions{}, false
		}
		if zone == "" {
			zone = "UTC"
		}
		days := 7
		if q.Has("days") {
			days, err = strconv.Atoi(q.Get("days"))
			if err != nil {
				return reportOptions{}, false
			}
		}
		options.window, err = opsreport.NewWindow(zone, q.Get("end"), days, now)
	}
	return options, err == nil
}

func (s *Server) operationsReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	options, valid := parseReportOptions(r.URL.RawQuery, now)
	if !valid || r.Method != http.MethodGet {
		api.Error(w, 422, "invalid_report_options")
		return
	}
	window, format := options.window, options.format
	ctx := r.Context()
	var report opsreport.Report
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		var e error
		report, e = opsreport.Generate(ctx, tx, window, now, s.Config.RetentionDays, []byte(s.Config.AuditKey))
		return e
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	body, err := opsreport.RenderLanguage(report, format, options.language)
	if err != nil {
		api.Error(w, 500, "report_render_failed")
		return
	}
	// Do not disclose any result unless the existing attributed, replicated
	// audit transaction has committed successfully.
	detail := map[string]any{
		"format": format, "timezone": window.Timezone, "days": window.Days, "start": window.Start.UnixMilli(), "end_exclusive": window.End.UnixMilli(),
	}
	if c := window.Calendar; c != nil {
		detail["period"], detail["period_start"] = c.Period, c.StartDate
		detail["previous_start"] = window.PreviousStart.UnixMilli()
		if c.WeekStart != "" {
			detail["week_start"] = c.WeekStart
		}
	}
	if options.language != "zh" || window.Calendar != nil {
		detail["language"] = options.language
	}
	if err := s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, "operations_report_read", detail)
	}); err != nil {
		s.storageError(w, err)
		return
	}
	w.Header().Set("Content-Language", options.language)
	if format == "html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="sahara-operations.html"`)
	} else {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	_, _ = w.Write(body)
}
