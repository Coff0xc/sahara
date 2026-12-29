package terminal

import (
	"strconv"
	"strings"
	"time"
)

// date reads one instant. Unsupported syntax must fail before redirection.
func (value *Shell) date(args []string) CommandResult {
	now := value.Tree.now()
	format := ""
	end := false
	for _, arg := range args {
		switch {
		case !end && (arg == "-u" || arg == "--utc"):
			now = now.UTC()
		case !end && arg == "--":
			end = true
		case strings.HasPrefix(arg, "+") && format == "":
			format = arg
		default:
			return toolError("date", "unsupported option or extra operand")
		}
	}
	if format == "" {
		return CommandResult{Stdout: now.Format("Mon Jan  2 15:04:05 MST 2006") + "\n"}
	}
	var out strings.Builder
	for i := 1; i < len(format); i++ {
		if format[i] != '%' {
			out.WriteByte(format[i])
			continue
		}
		i++
		if i == len(format) {
			return toolError("date", "incomplete format")
		}
		switch format[i] {
		case '%':
			out.WriteByte('%')
		case 's':
			out.WriteString(strconv.FormatInt(now.Unix(), 10))
		case 'F':
			out.WriteString(now.Format(time.DateOnly))
		case 'T':
			out.WriteString(now.Format(time.TimeOnly))
		case 'z':
			out.WriteString(now.Format("-0700"))
		case 'Z':
			out.WriteString(now.Format("MST"))
		default:
			return toolError("date", "unsupported format")
		}
	}
	out.WriteByte('\n')
	return CommandResult{Stdout: out.String()}
}
