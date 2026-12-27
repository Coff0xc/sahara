package delivery

import (
	"net/url"

	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

// outboxDSN keeps filesystem names separate from SQLite URI options. In
// particular, percent escapes and fragments in a state directory are literal.
func outboxDSN(path string) (string, error) {
	return sqliteutil.DSN(path, url.Values{
		"mode":    {"rw"},
		"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)", "synchronous(FULL)"},
		"_txlock": {"immediate"},
	})
}

func outboxReadDSN(path string) (string, error) {
	return sqliteutil.DSN(path, url.Values{
		"mode":    {"ro"},
		"_pragma": {"busy_timeout(5000)", "query_only(1)"},
		"_txlock": {"deferred"},
	})
}
