package unpack

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
)

// property is one entry of a server.properties file, with its original lines.
type property struct {
	key, value string
	raw        string
}

// readProperties splits a Java properties file. It understands escapes and
// continued lines, because `rcon\.password` and `rcon.password` are the same key.
// Comments have no key.
func readProperties(text string) (out []property) {
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
	for i := 0; i < len(lines); i++ {
		raw, line := lines[i], strings.TrimLeft(lines[i], " \t\f")
		if line == "" {
			continue
		}
		if line[0] == '#' || line[0] == '!' {
			out = append(out, property{raw: raw})
			continue
		}
		for continued(line) && i+1 < len(lines) {
			i++
			raw += "\n" + lines[i]
			line = line[:len(line)-1] + strings.TrimLeft(lines[i], " \t\f")
		}
		if continued(line) {
			line, raw = line[:len(line)-1], strings.TrimSuffix(raw, `\`)
		}
		end := 0
		for end < len(line) && !strings.ContainsRune("=: \t\f", rune(line[end])) {
			if line[end] == '\\' {
				end++
			}
			end++
		}
		end = min(end, len(line))
		value := strings.TrimLeft(line[end:], " \t\f")
		if value != "" && (value[0] == '=' || value[0] == ':') {
			value = strings.TrimLeft(value[1:], " \t\f")
		}
		out = append(out, property{unescape(line[:end]), unescape(value), raw})
	}
	return out
}

func continued(s string) bool {
	return (len(s)-len(strings.TrimRight(s, `\`)))%2 == 1
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			var c rune
			n := 0
			for ; n < 4 && i+1 < len(s); n++ {
				d := strings.IndexByte("0123456789abcdef", s[i+1]|0x20)
				if d < 0 {
					break
				}
				c, i = c<<4|rune(d), i+1
			}
			b.WriteRune(c)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// The platform decides these, so the values of the old server must not survive.
var platformKeys = []string{"online-mode", "server-ip", "server-port", "enable-status", "level-name", "enable-rcon", "enable-query"}

func platformKey(k string) bool {
	return slices.Contains(platformKeys, k) || strings.HasPrefix(k, "rcon.") || strings.HasPrefix(k, "query.") ||
		strings.HasPrefix(k, "management-server-")
}

// cleanProperties removes the platform's entries and sets the main world.
func cleanProperties(text, level string) string {
	var b strings.Builder
	for _, p := range readProperties(text) {
		if !platformKey(p.key) {
			b.WriteString(p.raw + "\n")
		}
	}
	return b.String() + "level-name=" + escapeValue(level) + "\n"
}

func escapeValue(s string) string {
	var b strings.Builder
	for i, c := range s {
		switch {
		case c == '\\' || (i == 0 && c == ' '):
			b.WriteString(`\` + string(c))
		case c > 0x7e:
			for _, u := range utf16Units(c) {
				b.WriteString(u)
			}
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

func utf16Units(c rune) []string {
	units := utf16.AppendRune(nil, c)
	out := make([]string, len(units))
	for i, u := range units {
		out[i] = fmt.Sprintf(`\u%04x`, u)
	}
	return out
}
