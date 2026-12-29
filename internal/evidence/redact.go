package evidence

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/model"
)

const redaction = "[redacted]"

var (
	assignmentKey = regexp.MustCompile("(?i)(\"(?:[^\"\\\\]|\\\\.)*\"|'[^'\\r\\n]*'|[a-z0-9_.-]+)[ \\t]*[:=][ \\t]*")
	bearerValue   = regexp.MustCompile(`(?i)\bbearer[ \t]+`)
	longPassword  = regexp.MustCompile(`(?i)(?:^|[ \t;|&])--password(?:=|[ \t]+)`)
	mysqlCommand  = regexp.MustCompile(`(?i)(?:^|[ \t/;|&])(?:mysql|mysqldump|mariadb|mariadb-dump)(?:[ \t]|$)`)
	shortPassword = regexp.MustCompile(`(?i)(?:^|[ \t;|&])(-p)[^ \t\r\n]`)
	privateKey    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
)

func sensitiveKey(key string) bool {
	key = strings.ToLower(key)
	if strings.HasSuffix(key, "_key") || strings.HasSuffix(key, "-key") || strings.HasSuffix(key, "_pwd") {
		return true
	}
	key = strings.NewReplacer("_", "", "-", "", ".", "").Replace(key)
	if key == "key" || key == "pwd" || key == "jwt" || key == "sid" || key == "session" {
		return true
	}
	for _, name := range []string{"password", "passwd", "passphrase", "secret", "token", "apikey", "authorization", "cookie", "credential", "privatekey", "accesskey", "sessionid", "sessionkey"} {
		if strings.Contains(key, name) {
			return true
		}
	}
	return false
}

func structuredSensitiveKey(key string) bool {
	return sensitiveKey(key) || strings.EqualFold(key, "auth")
}

// redactText handles structured JSON separately so unrelated fields remain
// useful. In free text a credential can contain whitespace and punctuation;
// mask the rest of its line when its value boundary is ambiguous.
func redactText(value string) string {
	trimmed := strings.TrimSpace(value)
	if (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Valid([]byte(trimmed)) {
		var object any
		decoder := json.NewDecoder(strings.NewReader(trimmed))
		decoder.UseNumber()
		if decoder.Decode(&object) == nil {
			clean, changed := redactJSON(object)
			if !changed && canonical.ValidateUniqueJSONKeys([]byte(trimmed)) == nil {
				return value
			}
			if encoded, err := json.Marshal(clean); err == nil {
				return string(encoded)
			}
		}
	}
	return redactPlain(value)
}

func redactJSON(value any) (any, bool) {
	changed := false
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if structuredSensitiveKey(key) {
				if text, ok := item.(string); !ok || text != redaction {
					typed[key] = redaction
					changed = true
				}
				continue
			}
			clean, redacted := redactJSON(item)
			typed[key] = clean
			changed = changed || redacted
		}
	case []any:
		for i, item := range typed {
			clean, redacted := redactJSON(item)
			typed[i] = clean
			changed = changed || redacted
		}
	case string:
		clean := redactPlain(typed)
		return clean, clean != typed
	}
	return value, changed
}

func redactPlain(value string) string {
	lines := strings.Split(privateKey.ReplaceAllString(value, redaction), "\n")
	continuation := false
	for i, line := range lines {
		if continuation && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			lines[i] = redaction
			continue
		}
		urls := urlPattern.FindAllStringIndex(line, -1)
		end := credentialBoundary(line, urls)
		continuation = end >= 0
		if continuation {
			line = line[:end] + redaction
		}
		lines[i] = urlPattern.ReplaceAllStringFunc(line, redactURL)
	}
	return strings.Join(lines, "\n")
}

func credentialBoundary(line string, urls [][]int) int {
	end := -1
	for _, match := range assignmentKey.FindAllStringSubmatchIndex(line, -1) {
		insideURL := false
		for _, span := range urls {
			if match[0] >= span[0] && match[0] < span[1] {
				insideURL = true
				break
			}
		}
		if insideURL {
			continue
		}
		key := line[match[2]:match[3]]
		if strings.HasPrefix(key, "\"") {
			var decoded string
			if json.Unmarshal([]byte(key), &decoded) == nil {
				key = decoded
			}
		}
		if sensitiveKey(strings.Trim(key, "\"'")) {
			end = match[1]
			break
		}
	}
	for _, pattern := range []*regexp.Regexp{bearerValue, longPassword} {
		if match := pattern.FindStringIndex(line); match != nil && (end < 0 || match[1] < end) {
			end = match[1]
		}
	}
	if mysqlCommand.MatchString(line) {
		if match := shortPassword.FindStringSubmatchIndex(line); match != nil && (end < 0 || match[3] < end) {
			end = match[3]
		}
	}
	return end
}

func redactURL(raw string) string {
	// Older captures used a literal redaction marker in userinfo.
	legacy := strings.Replace(raw, "://[redacted]@", "://%5Bredacted%5D@", 1)
	parsed, err := url.Parse(legacy)
	if err != nil {
		return redaction
	}
	changed := legacy != raw
	if parsed.User != nil {
		parsed.User = url.User(redaction)
		changed = true
	}
	if parsed.RawQuery != "" {
		query, err := url.ParseQuery(parsed.RawQuery)
		if err != nil {
			parsed.RawQuery = "redacted"
			changed = true
		} else {
			for key, values := range query {
				for i, value := range values {
					if structuredSensitiveKey(key) {
						values[i] = redaction
					} else if end := credentialBoundary(value, nil); end >= 0 {
						values[i] = value[:end] + redaction
					}
					changed = changed || values[i] != value
				}
			}
			if changed {
				parsed.RawQuery = query.Encode()
			}
		}
	}
	if end := credentialBoundary(parsed.Fragment, nil); end >= 0 {
		parsed.Fragment = parsed.Fragment[:end] + redaction
		parsed.RawFragment = ""
		changed = true
	}
	if changed {
		return parsed.String()
	}
	return raw
}

// RedactForExport sanitizes a decrypted copy using the current policy. The
// encrypted record, original input hash and capture metadata remain intact.
func RedactForExport(value model.Evidence) model.Evidence {
	summary := value.Summary
	marker := ""
	for _, suffix := range []string{captureClipped, captureChecked} {
		if strings.HasSuffix(summary, suffix) {
			marker = suffix
			summary = strings.TrimSuffix(summary, suffix)
			break
		}
	}
	value.Summary = clip(redactText(summary), 2048-len(marker)) + marker
	if value.Terminal != nil {
		record := *value.Terminal
		record.CWD = clip(redactText(record.CWD), 256)
		record.Stdin = clip(redactText(record.Stdin), 1024)
		record.Stdout = clip(redactText(record.Stdout), 2048)
		record.Stderr = clip(redactText(record.Stderr), 2048)
		value.Terminal = &record
	}
	return value
}
