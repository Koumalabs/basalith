package config

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode"
)

// DefaultFile is the configuration file written by the installer.
const DefaultFile = "/etc/basalith/basalith.conf"

// ParseFile reads the KEY=value format accepted by systemd's EnvironmentFile=.
// Empty lines and those starting with # are ignored; a value
// may be between double quotes, with \" and \\ escaped. Errors
// give the line number, never its content (it may be secret).
func ParseFile(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t\"") {
			return nil, fmt.Errorf("line %d: expected KEY=value", n)
		}
		val, err := parseValue(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		out[key] = val
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading failed: %w", err)
	}
	return out, nil
}

func parseValue(raw string) (string, error) {
	if strings.HasPrefix(raw, "'") {
		return "", fmt.Errorf("single quotes are not supported, use double quotes")
	}
	if !strings.HasPrefix(raw, `"`) {
		return raw, nil
	}
	var b strings.Builder
	for i := 1; i < len(raw); i++ {
		switch c := raw[i]; c {
		case '\\':
			i++
			if i >= len(raw) || (raw[i] != '"' && raw[i] != '\\') {
				return "", fmt.Errorf("unknown escape (only \\\" and \\\\ are allowed)")
			}
			b.WriteByte(raw[i])
		case '"':
			if strings.TrimSpace(raw[i+1:]) != "" {
				return "", fmt.Errorf("text after the closing quote")
			}
			return b.String(), nil
		default:
			b.WriteByte(c)
		}
	}
	return "", fmt.Errorf("closing quote missing")
}

// FormatFile writes the values in the ParseFile format: sorted keys, values
// always between quotes.
// A value containing a line break or another control character
// is refused (the error names the key, never the value).
func FormatFile(values map[string]string) ([]byte, error) {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.IndexFunc(values[k], unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("the value of %s contains a control character (line break, tab...)", k)
		}
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + `="` + r.Replace(values[k]) + "\"\n")
	}
	return []byte(b.String()), nil
}
