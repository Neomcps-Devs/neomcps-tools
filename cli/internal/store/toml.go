package store

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// config.toml is read and written by this small TOML 1.0 codec: comments, [table] headers, bare, quoted and dotted
// keys, basic and literal strings, integers, floats, booleans, dates and times (kept as written) and arrays, on one
// line or several. It refuses what config.toml never needs (multi-line strings, inline tables, arrays of tables) with
// the line number, so a hand edit is never misread. Writing keeps every key and value; comments are not kept.

// tomlTable is a table with its keys in the order they were read or added. A value is a string, bool, int64,
// float64, tomlDatetime, []any or *tomlTable.
type tomlTable struct {
	keys []string
	vals map[string]any
}

// tomlDatetime is a TOML date, time or date-time, kept as written.
type tomlDatetime string

func newTable() *tomlTable { return &tomlTable{vals: map[string]any{}} }

func (t *tomlTable) get(k string) (any, bool) {
	v, ok := t.vals[k]
	return v, ok
}

// set stores v under k; a new key goes last, an existing one keeps its place.
func (t *tomlTable) set(k string, v any) {
	if _, ok := t.vals[k]; !ok {
		t.keys = append(t.keys, k)
	}
	t.vals[k] = v
}

func (t *tomlTable) remove(k string) {
	if _, ok := t.vals[k]; !ok {
		return
	}
	delete(t.vals, k)
	for i, key := range t.keys {
		if key == k {
			t.keys = append(t.keys[:i], t.keys[i+1:]...)
			return
		}
	}
}

// tomlParser reads one document.
type tomlParser struct {
	src  []byte
	pos  int
	line int
	root *tomlTable
	cur  *tomlTable
	// headers are the tables a [header] opened; a second header for one of them is an error.
	headers map[*tomlTable]bool
}

// parseTOML reads src into its root table.
func parseTOML(src []byte) (*tomlTable, error) {
	if !utf8.Valid(src) {
		return nil, fmt.Errorf("the file is not UTF-8")
	}
	p := &tomlParser{src: src, line: 1, root: newTable(), headers: map[*tomlTable]bool{}}
	p.cur = p.root
	for {
		p.skipBlank()
		if p.eof() {
			return p.root, nil
		}
		var err error
		switch p.peek() {
		case '\n', '\r', '#':
		case '[':
			err = p.header()
		default:
			err = p.keyValue()
		}
		if err == nil {
			err = p.endOfLine()
		}
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", p.line, err)
		}
	}
}

func (p *tomlParser) eof() bool { return p.pos >= len(p.src) }

func (p *tomlParser) peek() byte {
	if p.eof() {
		return 0
	}
	return p.src[p.pos]
}

func (p *tomlParser) hasPrefix(s string) bool { return bytes.HasPrefix(p.src[p.pos:], []byte(s)) }

// skipBlank skips spaces and tabs.
func (p *tomlParser) skipBlank() {
	for !p.eof() && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t') {
		p.pos++
	}
}

// newline consumes "\n" or "\r\n"; false when neither is next.
func (p *tomlParser) newline() bool {
	switch {
	case p.hasPrefix("\n"):
		p.pos++
	case p.hasPrefix("\r\n"):
		p.pos += 2
	default:
		return false
	}
	p.line++
	return true
}

// comment skips a comment up to (not including) the end of its line.
func (p *tomlParser) comment() {
	for !p.eof() && p.src[p.pos] != '\n' && !p.hasPrefix("\r\n") {
		p.pos++
	}
}

// endOfLine ends a statement: blanks, an optional comment, then a newline or the end of the file.
func (p *tomlParser) endOfLine() error {
	p.skipBlank()
	if p.peek() == '#' {
		p.comment()
	}
	if p.eof() || p.newline() {
		return nil
	}
	return fmt.Errorf("unexpected %q after the value", p.peek())
}

// header reads [a.b."c"] and makes it the current table.
func (p *tomlParser) header() error {
	p.pos++
	if p.peek() == '[' {
		return fmt.Errorf("arrays of tables ([[...]]) are not supported")
	}
	path, err := p.key()
	if err != nil {
		return err
	}
	p.skipBlank()
	if p.peek() != ']' {
		return fmt.Errorf("expected ] to close the table header")
	}
	p.pos++
	t, err := p.descend(p.root, path)
	if err != nil {
		return err
	}
	if p.headers[t] {
		return fmt.Errorf("table [%s] is defined twice", joinKey(path))
	}
	p.headers[t] = true
	p.cur = t
	return nil
}

// keyValue reads key = value into the current table.
func (p *tomlParser) keyValue() error {
	path, err := p.key()
	if err != nil {
		return err
	}
	p.skipBlank()
	if p.peek() != '=' {
		return fmt.Errorf("expected = after the key %s", joinKey(path))
	}
	p.pos++
	p.skipBlank()
	v, err := p.value()
	if err != nil {
		return err
	}
	t, err := p.descend(p.cur, path[:len(path)-1])
	if err != nil {
		return err
	}
	last := path[len(path)-1]
	if _, ok := t.get(last); ok {
		return fmt.Errorf("key %s is defined twice", joinKey(path))
	}
	t.set(last, v)
	return nil
}

// descend walks path from t, making the tables that do not exist yet.
func (p *tomlParser) descend(t *tomlTable, path []string) (*tomlTable, error) {
	for i, k := range path {
		v, ok := t.get(k)
		if !ok {
			next := newTable()
			t.set(k, next)
			t = next
			continue
		}
		next, ok := v.(*tomlTable)
		if !ok {
			return nil, fmt.Errorf("%s is a value, not a table", joinKey(path[:i+1]))
		}
		t = next
	}
	return t, nil
}

// key reads a possibly dotted key.
func (p *tomlParser) key() ([]string, error) {
	var path []string
	for {
		p.skipBlank()
		k, err := p.simpleKey()
		if err != nil {
			return nil, err
		}
		path = append(path, k)
		p.skipBlank()
		if p.peek() != '.' {
			return path, nil
		}
		p.pos++
	}
}

func (p *tomlParser) simpleKey() (string, error) {
	switch p.peek() {
	case '"':
		return p.basicString()
	case '\'':
		return p.literalString()
	}
	start := p.pos
	for !p.eof() && isBareKeyChar(p.src[p.pos]) {
		p.pos++
	}
	if start == p.pos {
		return "", fmt.Errorf("expected a key")
	}
	return string(p.src[start:p.pos]), nil
}

func isBareKeyChar(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// value reads one value.
func (p *tomlParser) value() (any, error) {
	switch p.peek() {
	case '"':
		if p.hasPrefix(`"""`) {
			return nil, fmt.Errorf("multi-line strings are not supported")
		}
		return p.basicString()
	case '\'':
		if p.hasPrefix(`'''`) {
			return nil, fmt.Errorf("multi-line strings are not supported")
		}
		return p.literalString()
	case '[':
		return p.array()
	case '{':
		return nil, fmt.Errorf("inline tables are not supported")
	}
	start := p.pos
	for !p.eof() && isAtomChar(p.src[p.pos]) {
		p.pos++
	}
	tok := string(p.src[start:p.pos])
	switch {
	case tok == "":
		return nil, fmt.Errorf("expected a value")
	case tok == "true":
		return true, nil
	case tok == "false":
		return false, nil
	case isDatetime(tok):
		return tomlDatetime(tok), nil
	}
	if n, err := strconv.ParseInt(tok, 0, 64); err == nil {
		return n, nil
	}
	if f, err := strconv.ParseFloat(strings.ReplaceAll(tok, "_", ""), 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("%q is not a TOML value (quote strings)", tok)
}

func isAtomChar(c byte) bool { return isBareKeyChar(c) || c == '+' || c == '.' || c == ':' }

// isDatetime reports whether tok has the shape of a TOML date (1979-05-27...) or time (07:32:00...).
func isDatetime(tok string) bool {
	digits := func(s string) bool {
		for i := 0; i < len(s); i++ {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		}
		return true
	}
	return len(tok) >= 10 && digits(tok[:4]) && tok[4] == '-' || len(tok) >= 8 && digits(tok[:2]) && tok[2] == ':'
}

// array reads [v, v, ...], across lines, with comments and a trailing comma.
func (p *tomlParser) array() ([]any, error) {
	p.pos++
	out := []any{}
	for {
		if err := p.skipArraySpace(); err != nil {
			return nil, err
		}
		if p.peek() == ']' {
			p.pos++
			return out, nil
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		if err := p.skipArraySpace(); err != nil {
			return nil, err
		}
		switch p.peek() {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return out, nil
		default:
			return nil, fmt.Errorf("expected , or ] in the array")
		}
	}
}

// skipArraySpace skips blanks, newlines and comments inside an array.
func (p *tomlParser) skipArraySpace() error {
	for {
		p.skipBlank()
		switch {
		case p.eof():
			return fmt.Errorf("the array is not closed")
		case p.peek() == '#':
			p.comment()
		case p.newline():
		default:
			return nil
		}
	}
}

// basicString reads "..." with TOML's escapes.
func (p *tomlParser) basicString() (string, error) {
	p.pos++
	var b strings.Builder
	for {
		if p.eof() || p.peek() == '\n' || p.peek() == '\r' {
			return "", fmt.Errorf("the string is not closed")
		}
		c := p.src[p.pos]
		p.pos++
		switch {
		case c == '"':
			return b.String(), nil
		case c == '\\':
			if err := p.escape(&b); err != nil {
				return "", err
			}
		case c < 0x20 && c != '\t' || c == 0x7f:
			return "", fmt.Errorf("control character %#x in a string: use an escape", c)
		default:
			b.WriteByte(c)
		}
	}
}

func (p *tomlParser) escape(b *strings.Builder) error {
	if p.eof() {
		return fmt.Errorf("the string is not closed")
	}
	c := p.src[p.pos]
	p.pos++
	switch c {
	case 'b':
		b.WriteByte('\b')
	case 't':
		b.WriteByte('\t')
	case 'n':
		b.WriteByte('\n')
	case 'f':
		b.WriteByte('\f')
	case 'r':
		b.WriteByte('\r')
	case '"':
		b.WriteByte('"')
	case '\\':
		b.WriteByte('\\')
	case 'u', 'U':
		n := 4
		if c == 'U' {
			n = 8
		}
		if p.pos+n > len(p.src) {
			return fmt.Errorf("short \\%c escape", c)
		}
		r, err := strconv.ParseUint(string(p.src[p.pos:p.pos+n]), 16, 32)
		if err != nil || !utf8.ValidRune(rune(r)) {
			return fmt.Errorf("invalid \\%c escape", c)
		}
		p.pos += n
		b.WriteRune(rune(r))
	default:
		return fmt.Errorf("invalid escape \\%c", c)
	}
	return nil
}

// literalString reads '...' as written.
func (p *tomlParser) literalString() (string, error) {
	p.pos++
	start := p.pos
	for {
		if p.eof() || p.peek() == '\n' || p.peek() == '\r' {
			return "", fmt.Errorf("the string is not closed")
		}
		if p.src[p.pos] == '\'' {
			s := string(p.src[start:p.pos])
			p.pos++
			return s, nil
		}
		p.pos++
	}
}

// encodeTOML writes root after header (comment lines): each table's values first, then its subtables under their
// headers.
func encodeTOML(root *tomlTable, header string) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	writeTable(&b, root, nil)
	return b.Bytes()
}

func writeTable(b *bytes.Buffer, t *tomlTable, path []string) {
	var values, tables []string
	for _, k := range t.keys {
		if _, ok := t.vals[k].(*tomlTable); ok {
			tables = append(tables, k)
		} else {
			values = append(values, k)
		}
	}
	if len(path) > 0 && (len(values) > 0 || len(tables) == 0) {
		b.WriteString("\n[" + joinKey(path) + "]\n")
	}
	for _, k := range values {
		b.WriteString(quoteKey(k) + " = " + encodeValue(t.vals[k]) + "\n")
	}
	for _, k := range tables {
		writeTable(b, t.vals[k].(*tomlTable), append(append([]string(nil), path...), k))
	}
}

func encodeValue(v any) string {
	switch v := v.(type) {
	case string:
		return quoteString(v)
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return formatFloat(v)
	case tomlDatetime:
		return string(v)
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = encodeValue(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	panic(fmt.Sprintf("store: no TOML form for %T", v))
}

// formatFloat writes f so it reads back as a float, never as an integer.
func formatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

func joinKey(path []string) string {
	parts := make([]string, len(path))
	for i, k := range path {
		parts[i] = quoteKey(k)
	}
	return strings.Join(parts, ".")
}

// quoteKey leaves a bare key as it is and quotes any other.
func quoteKey(k string) string {
	if k == "" {
		return `""`
	}
	for i := 0; i < len(k); i++ {
		if !isBareKeyChar(k[i]) {
			return quoteString(k)
		}
	}
	return k
}

// quoteString writes s as a basic string.
func quoteString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
