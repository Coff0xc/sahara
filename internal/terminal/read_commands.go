package terminal

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// All inputs are either the current pipeline's bytes or immutable strings
// looked up in VirtualTree. The real filesystem is never consulted.
type readOptions struct {
	files []string
	flags string
	count int
	sign  byte
}

func readArgs(name string, args []string) (readOptions, bool) {
	opts := readOptions{count: 10}
	end := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if end || arg == "-" || !strings.HasPrefix(arg, "-") {
			opts.files = append(opts.files, arg)
			continue
		}
		if arg == "--" {
			end = true
			continue
		}
		if name == "cat" || name == "wc" {
			valid := "nbs"
			if name == "wc" {
				valid = "lwmc"
			}
			for _, flag := range arg[1:] {
				if !strings.ContainsRune(valid, flag) {
					return opts, false
				}
				if !strings.ContainsRune(opts.flags, flag) {
					opts.flags += string(flag)
				}
			}
			continue
		}
		if arg == "-q" {
			opts.flags = arg
			continue
		}
		var raw string
		switch {
		case arg == "-n" || arg == "--lines":
			i++
			if i == len(args) {
				return opts, false
			}
			raw = args[i]
		case strings.HasPrefix(arg, "--lines="):
			raw = strings.TrimPrefix(arg, "--lines=")
		case strings.HasPrefix(arg, "-n"):
			raw = arg[2:]
		case len(arg) > 1 && arg[1] >= '0' && arg[1] <= '9':
			raw = arg[1:]
		default:
			return opts, false
		}
		opts.sign = 0
		if len(raw) > 0 && (raw[0] == '+' || raw[0] == '-') {
			opts.sign = raw[0]
			raw = raw[1:]
		}
		count, err := strconv.ParseUint(raw, 10, 31)
		if err != nil {
			return opts, false
		}
		opts.count = int(count)
	}
	if name == "wc" && opts.flags == "" {
		opts.flags = "lwc"
	}
	return opts, true
}

func (s *Shell) readCommand(name string, args []string, incoming string) CommandResult {
	opts, ok := readArgs(name, args)
	if !ok {
		return CommandResult{Status: 1, Stderr: name + ": invalid option or line count\n"}
	}
	sources, err := s.toolSources(opts.files, incoming)
	if err != nil {
		return s.fileError(name, err)
	}
	out := toolOutput{fileBuffer: true}
	switch name {
	case "cat":
		writeCat(&out, sources, opts.flags)
	case "head", "tail":
		for i, src := range sources {
			if len(sources) > 1 && opts.flags != "-q" {
				if i > 0 {
					out.write("\n")
				}
				out.write("==> " + src.name + " <==\n")
			}
			out.write(selectLines(name, src.text, opts))
		}
	case "wc":
		writeCounts(&out, sources, opts)
	}
	return CommandResult{Stdout: out.String()}
}

// Find a byte boundary in the original text. Splitting and rejoining would
// invent newlines for empty files and unterminated final lines.
func selectLines(name, text string, opts readOptions) string {
	lines := strings.Count(text, "\n")
	if len(text) > 0 && text[len(text)-1] != '\n' {
		lines++
	}
	cut := opts.count
	if name == "tail" {
		if opts.sign == '+' {
			cut = max(0, cut-1)
		} else {
			cut = lines - cut
		}
	} else if opts.sign == '-' {
		cut = lines - cut
	}
	offset := 0
	for n := 0; n < cut && offset < len(text); n++ {
		_, rest, _ := strings.Cut(text[offset:], "\n")
		offset = len(text) - len(rest)
	}
	if name == "tail" {
		return text[offset:]
	}
	return text[:offset]
}

func writeCat(out *toolOutput, sources []toolSource, flags string) {
	nonempty, number, squeeze := strings.Contains(flags, "b"), strings.Contains(flags, "n"), strings.Contains(flags, "s")
	line, atStart, emptyBefore := 0, true, false
	for _, src := range sources {
		text := src.text
		for len(text) > 0 && !out.full() {
			part, rest, newline := strings.Cut(text, "\n")
			empty := atStart && part == ""
			if !(empty && emptyBefore && squeeze) {
				if atStart && ((nonempty && !empty) || (number && !nonempty)) {
					line++
					out.write(fmt.Sprintf("%6d\t", line))
				}
				out.write(part)
				if newline {
					out.write("\n")
				}
			}
			text, atStart, emptyBefore = rest, newline, empty
		}
	}
}

func writeCounts(out *toolOutput, sources []toolSource, opts readOptions) {
	type counts [4]int
	write := func(c counts, label string) {
		var fields []string
		for i, flag := range "lwmc" {
			if strings.ContainsRune(opts.flags, flag) {
				fields = append(fields, strconv.Itoa(c[i]))
			}
		}
		if label != "" {
			fields = append(fields, label)
		}
		out.write(strings.Join(fields, " ") + "\n")
	}
	var total counts
	for i, src := range sources {
		c := counts{strings.Count(src.text, "\n"), len(strings.Fields(src.text)), utf8.RuneCountInString(src.text), len(src.text)}
		for j, n := range c {
			total[j] += n
		}
		label := ""
		if len(opts.files) > 0 {
			label = opts.files[i]
		}
		write(c, label)
	}
	if len(sources) > 1 {
		write(total, "total")
	}
}

func shellHelp(args []string) CommandResult {
	if len(args) == 0 {
		return CommandResult{Stdout: "Synthetic terminal. Limited syntax and options. Commands run only in the simulation.\n" +
			"Session: cd  echo  env  exit  export  false  printf  pwd  true  which\n" +
			"Virtual files: ls  cat  head  tail  wc  find  grep  awk  sed  mkdir  touch  rm\n" +
			"Simulated system: date  hostname  id  ps  ss  uname  uptime  whoami\n" +
			"Orders: orderctl list  (see orderctl help for reservations and history)\n" +
			"Use help NAME for cd, pwd, ls, cat, head, tail, wc or exit.\n"}
	}
	if len(args) == 1 && args[0] == "orderctl" {
		return CommandResult{Stdout: orderHelp}
	}
	usage := map[string]string{
		"cd":   "cd [-L|-P] [--] [directory|-]",
		"pwd":  "pwd [-L|-P]",
		"ls":   "ls [-1aAld] [--] [file ...]",
		"cat":  "cat [-nbs] [--] [file ...]",
		"head": "head [-q] [-n N] [--] [file ...]",
		"tail": "tail [-q] [-n N] [--] [file ...]",
		"wc":   "wc [-lwmc] [--] [file ...]",
		"exit": "exit [status]",
	}
	if len(args) != 1 || usage[args[0]] == "" {
		return CommandResult{Status: 1, Stderr: "help: no matching topic\n"}
	}
	return CommandResult{Stdout: usage[args[0]] + "\n"}
}
