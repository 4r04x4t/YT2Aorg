package supportbundle

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// logFields are the fields of the program's own log lines that may go into a bundle.
// The others, and every field that a later version adds, are left out: they hold links,
// paths, collections and names.
var logFields = map[string]bool{
	"time": true, "level": true, "msg": true, "error": true, "error_type": true, "panic_type": true, "problem": true,
	"reason": true, "state": true, "status": true, "code": true, "try": true, "wait": true, "waited": true, "patience": true,
	"retry_every": true, "until": true, "bytes": true, "jobs": true, "job_id": true, "streams": true, "segments": true,
	"segment": true, "site": true, "version": true, "duration": true, "method": true, "route": true, "missing": true,
	"refused": true, "room": true, "room_lasts": true, "repair": true, "decide_with": true, "detail": true, "workers": true, "live_workers": true,
}

// numericFields hold sizes and counts, in which a long number is no chat.
var numericFields = map[string]bool{"bytes": true, "room": true, "time": true, "until": true, "jobs": true, "segments": true}

// journalRE is a line of journalctl: time, program and process, message.
var journalRE = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\S+ [\w.@()-]+(?:\[\d+\])?: )(.*)$`)

// Log cleans the log of the service, line by line.
func (s *Scrubber) Log(text string) string {
	var out strings.Builder
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		prefix, message := "", line
		if parts := journalRE.FindStringSubmatch(line); parts != nil {
			prefix, message = parts[1], parts[2]
		}
		out.WriteString(prefix + s.message(printable(message)) + "\n")
	}
	return out.String()
}

func (s *Scrubber) message(message string) string {
	if strings.HasPrefix(message, "{") {
		if cleaned, ok := s.jsonFields(message); ok {
			return cleaned
		}
	}
	if fields, ok := textFields(message); ok {
		words := make([]string, len(fields))
		for i, field := range fields {
			words[i] = field.name + "=" + quoteValue(s.field(field.name, field.value))
		}
		return strings.Join(words, " ")
	}
	return s.Text(message)
}

func (s *Scrubber) field(name, value string) string {
	if !logFields[name] {
		s.Removed++
		return markLeftOut
	}
	if name == "time" {
		return value
	}
	return s.clean(value, !numericFields[name])
}

// jsonFields cleans one line of log.format: json.
func (s *Scrubber) jsonFields(line string) (string, bool) {
	var fields map[string]any
	if err := json.Unmarshal([]byte(line), &fields); err != nil {
		return "", false
	}
	for name, value := range fields {
		text, isText := value.(string)
		if !isText {
			encoded, err := json.Marshal(value)
			if err != nil {
				return "", false
			}
			text = string(encoded)
		}
		fields[name] = s.field(name, text)
	}
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(fields); err != nil {
		return "", false
	}
	return strings.TrimSuffix(out.String(), "\n"), true
}

type logField struct{ name, value string }

var fieldNameRE = regexp.MustCompile(`^([A-Za-z_][\w.]*)=`)

// textFields splits a line that log/slog wrote as text. Anything else is no such line,
// and is cleaned as free text.
func textFields(line string) (fields []logField, ok bool) {
	if !strings.HasPrefix(line, "time=") || !strings.Contains(line, " level=") {
		return nil, false
	}
	for rest := line; rest != ""; {
		name := fieldNameRE.FindStringSubmatch(rest)
		if name == nil {
			return nil, false
		}
		rest = rest[len(name[0]):]
		var value string
		if quoted, err := strconv.QuotedPrefix(rest); err == nil {
			if value, err = strconv.Unquote(quoted); err != nil {
				return nil, false
			}
			rest = rest[len(quoted):]
		} else {
			value, _, _ = strings.Cut(rest, " ")
			rest = rest[len(value):]
		}
		if rest != "" && rest[0] != ' ' {
			return nil, false
		}
		rest = strings.TrimPrefix(rest, " ")
		fields = append(fields, logField{name[1], value})
	}
	return fields, true
}

func quoteValue(value string) string {
	if value == "" || strings.ContainsAny(value, " \"=\n\t") {
		return strconv.Quote(value)
	}
	return value
}

// plainVariables are the settings of a service that are no secrets.
var plainVariables = []string{"HOME", "YT2AORG_HOME", "IA_CONFIG_FILE", "PATH", "LANG", "YT2AORG_LANG"}

// variableRE finds one setting, which may stand in quotes as a whole.
var variableRE = regexp.MustCompile(`"([A-Za-z_]\w*)=[^"]*"?|'([A-Za-z_]\w*)=[^']*'?|([A-Za-z_]\w*)=(?:"[^"]*"?|'[^']*'?|\S*)`)

// Unit cleans the definition of the service. An administrator may have written a token
// into it, although that is no place for one.
func (s *Scrubber) Unit(text string) string {
	var out strings.Builder
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch strings.TrimSpace(name) {
		case "Environment":
			value = variableRE.ReplaceAllStringFunc(value, func(setting string) string {
				parts := variableRE.FindStringSubmatch(setting)
				name := parts[1] + parts[2] + parts[3]
				if slices.Contains(plainVariables, name) {
					return s.Text(setting)
				}
				s.Removed++
				return name + "=" + markLeftOut
			})
			line = "Environment=" + value
		case "SetCredential", "SetCredentialEncrypted":
			s.Removed++
			line = name + "=" + markLeftOut
		default:
			line = s.Text(line)
		}
		out.WriteString(printable(line) + "\n")
	}
	return out.String()
}

// printable drops control characters, which could change a terminal.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' || r == 0x7f {
			return -1
		}
		return r
	}, text)
}
