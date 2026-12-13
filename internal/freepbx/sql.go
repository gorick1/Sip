package freepbx

import (
	"bufio"
	"io"
	"strconv"
	"strings"
)

// A small reader for mysqldump text. It never runs anything: it finds
// `CREATE TABLE` column lists and `INSERT INTO ... VALUES (...),(...)` rows,
// one byte at a time, without keeping a statement in memory. Rows are kept
// only for tables the caller asks for, up to a cap, and each row is keyed by
// column name as of the statement it came from.

type sqlWant struct {
	cap  int                              // most rows kept
	keep func(row map[string]string) bool // nil keeps every row
}

type sqlResult struct {
	Rows   map[string][]map[string]string
	Counts map[string]int  // rows seen, kept or not (only for asked-for and counted tables)
	Over   map[string]bool // some rows were not kept because of the cap
	Wide   map[string]int  // rows with more columns than maxSQLCols, dropped
}

const maxSQLValue = 1 << 10 // a longer value is cut (nothing SipDeck reads is longer)

// maxSQLCols bounds the columns of a table and the values of a row. A row with
// more values is dropped (and counted) without keeping any of them, so one
// enormous row can't use memory in proportion to its length.
const maxSQLCols = 64

type sqlScan struct {
	br   *bufio.Reader
	want map[string]sqlWant
	// count lists tables whose rows are only counted.
	count map[string]bool
	cols  map[string][]string // from CREATE TABLE
	res   *sqlResult
	err   error
}

// parseSQL reads dump text from r. A read error ends the parse early; what
// was found before it is still returned, with the error.
func parseSQL(r io.Reader, want map[string]sqlWant, count map[string]bool) (*sqlResult, error) {
	s := &sqlScan{br: bufio.NewReaderSize(r, 64<<10), want: want, count: count, cols: map[string][]string{},
		res: &sqlResult{Rows: map[string][]map[string]string{}, Counts: map[string]int{}, Over: map[string]bool{}, Wide: map[string]int{}}}
	s.run()
	if s.err == io.EOF {
		s.err = nil
	}
	return s.res, s.err
}

func (s *sqlScan) get() (byte, bool) {
	c, err := s.br.ReadByte()
	if err != nil {
		if s.err == nil {
			s.err = err
		}
		return 0, false
	}
	return c, true
}

func (s *sqlScan) peek() (byte, bool) {
	b, err := s.br.Peek(1)
	if err != nil {
		if s.err == nil {
			s.err = err
		}
		return 0, false
	}
	return b[0], true
}

func (s *sqlScan) peek2() string {
	b, _ := s.br.Peek(2)
	return string(b)
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// skipSpace skips white space and comments.
func (s *sqlScan) skipSpace() {
	for {
		c, ok := s.peek()
		if !ok {
			return
		}
		switch {
		case isSpace(c):
			s.br.ReadByte()
		case c == '#':
			s.skipLine()
		case s.peek2() == "--":
			s.skipLine()
		case s.peek2() == "/*":
			s.br.Discard(2)
			var prev byte
			for {
				c, ok := s.get()
				if !ok {
					return
				}
				if prev == '*' && c == '/' {
					break
				}
				prev = c
			}
		default:
			return
		}
	}
}

func (s *sqlScan) skipLine() {
	for {
		c, ok := s.get()
		if !ok || c == '\n' {
			return
		}
	}
}

func (s *sqlScan) word() string {
	s.skipSpace()
	var b []byte
	for {
		c, ok := s.peek()
		if !ok || !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			break
		}
		s.br.ReadByte()
		if len(b) < 64 {
			b = append(b, c)
		}
	}
	return strings.ToUpper(string(b))
}

// quoted reads a quoted thing whose opening quote q was just read. The text is
// returned cut at max bytes; the rest is read and thrown away.
func (s *sqlScan) quoted(q byte, max int) string {
	var b []byte
	for {
		c, ok := s.get()
		if !ok {
			return string(b)
		}
		if c == '\\' && q != '`' {
			e, ok := s.get()
			if !ok {
				return string(b)
			}
			switch e {
			case 'n':
				e = '\n'
			case 't':
				e = '\t'
			case 'r':
				e = '\r'
			case '0':
				e = 0
			}
			if len(b) < max {
				b = append(b, e)
			}
			continue
		}
		if c == q {
			if n, ok := s.peek(); ok && n == q { // doubled quote
				s.br.ReadByte()
				if len(b) < max {
					b = append(b, q)
				}
				continue
			}
			return string(b)
		}
		if len(b) < max {
			b = append(b, c)
		}
	}
}

// ident reads a table or column name, possibly `db`.`name` (the last part wins).
func (s *sqlScan) ident() string {
	var name string
	for {
		s.skipSpace()
		c, ok := s.peek()
		if !ok {
			return name
		}
		if c == '`' {
			s.br.ReadByte()
			name = s.quoted('`', 128)
		} else {
			name = strings.ToLower(s.word())
			if name == "" {
				return ""
			}
		}
		if n, ok := s.peek(); ok && n == '.' {
			s.br.ReadByte()
			continue
		}
		return name
	}
}

// skipStatement reads to the ';' that ends the statement.
func (s *sqlScan) skipStatement() {
	for {
		s.skipSpace()
		c, ok := s.get()
		if !ok || c == ';' {
			return
		}
		if c == '\'' || c == '"' || c == '`' {
			s.quoted(c, 0)
		}
	}
}

func (s *sqlScan) run() {
	for s.err == nil {
		s.skipSpace()
		c, ok := s.peek()
		if !ok {
			return
		}
		if c == ';' {
			s.br.ReadByte()
			continue
		}
		switch s.word() {
		case "CREATE":
			s.create()
		case "INSERT", "REPLACE":
			s.insert()
		case "":
			s.get() // not a word: step over one byte so we always move on
		default:
			s.skipStatement()
		}
	}
}

func (s *sqlScan) create() {
	w := s.word()
	for w == "TEMPORARY" {
		w = s.word()
	}
	if w != "TABLE" {
		s.skipStatement()
		return
	}
	save := s.word()
	if save == "IF" { // IF NOT EXISTS
		s.word()
		s.word()
	} else if save != "" { // the table name was a bare word
		s.createBody(strings.ToLower(save))
		return
	}
	s.createBody(s.ident())
}

func (s *sqlScan) createBody(table string) {
	s.skipSpace()
	if c, ok := s.peek(); !ok || c != '(' {
		s.skipStatement()
		return
	}
	s.br.ReadByte()
	var cols []string
	full := func() bool { return len(cols) > maxSQLCols } // one extra marks the list as too wide
	for s.err == nil {
		s.skipSpace()
		c, ok := s.peek()
		if !ok {
			return
		}
		if c == '`' {
			s.br.ReadByte()
			name := s.quoted('`', 128)
			if !full() {
				cols = append(cols, name)
			}
		} else if c != ')' {
			w := s.word()
			switch w {
			case "PRIMARY", "KEY", "UNIQUE", "CONSTRAINT", "FULLTEXT", "INDEX", "FOREIGN", "CHECK", "SPATIAL", "":
			default:
				if !full() {
					cols = append(cols, strings.ToLower(w))
				}
			}
		}
		if end := s.skipSegment(); end != ',' {
			break
		}
	}
	s.cols[table] = cols
	s.skipStatement()
}

// skipSegment reads to the comma, or the closing parenthesis, at this level.
func (s *sqlScan) skipSegment() byte {
	depth := 0
	for {
		c, ok := s.get()
		if !ok {
			return 0
		}
		switch c {
		case '\'', '"', '`':
			s.quoted(c, 0)
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return ')'
			}
			depth--
		case ',':
			if depth == 0 {
				return ','
			}
		}
	}
}

func (s *sqlScan) insert() {
	w := s.word()
	for w == "IGNORE" || w == "LOW_PRIORITY" || w == "DELAYED" || w == "HIGH_PRIORITY" {
		w = s.word()
	}
	if w != "INTO" {
		s.skipStatement()
		return
	}
	table := s.ident()
	wt, wanted := s.want[table]
	counted := s.count[table]
	if table == "" || (!wanted && !counted) {
		s.skipStatement()
		return
	}
	cols := s.cols[table]
	s.skipSpace()
	if c, ok := s.peek(); ok && c == '(' { // this statement's own column list
		s.br.ReadByte()
		cols = nil
		for s.err == nil {
			s.skipSpace()
			c, ok := s.peek()
			if !ok {
				return
			}
			if c == '`' {
				s.br.ReadByte()
				cols = append(cols, s.quoted('`', 128))
			} else {
				cols = append(cols, strings.ToLower(s.word()))
			}
			if len(cols) > maxSQLCols {
				cols = cols[:maxSQLCols+1] // one extra marks the list as too wide
			}
			if end := s.skipSegment(); end != ',' {
				break
			}
		}
	}
	if w := s.word(); w != "VALUES" && w != "VALUE" {
		s.skipStatement()
		return
	}
	for s.err == nil {
		s.skipSpace()
		c, ok := s.get()
		if !ok || c != '(' {
			if ok && c != ';' {
				s.skipStatement()
			}
			return
		}
		vals, wide := s.values(wanted)
		s.res.Counts[table]++
		if wanted {
			if wide || len(cols) > maxSQLCols {
				s.res.Wide[table]++
			} else if len(s.res.Rows[table]) >= wt.cap {
				s.res.Over[table] = true
			} else {
				row := make(map[string]string, len(vals))
				for i, v := range vals {
					name := "c" + strconv.Itoa(i)
					if i < len(cols) {
						name = cols[i]
					}
					row[name] = v
				}
				if wt.keep == nil || wt.keep(row) {
					s.res.Rows[table] = append(s.res.Rows[table], row)
				}
			}
		}
		s.skipSpace()
		n, ok := s.peek()
		if !ok {
			return
		}
		if n == ',' {
			s.br.ReadByte()
			continue
		}
		if n == ';' {
			s.br.ReadByte()
		}
		return
	}
}

// values reads one row's values after its '(' up to and including the ')'.
// Past maxSQLCols values (or when the row isn't wanted) the rest are read
// and thrown away, and wide says the row was too long to keep.
func (s *sqlScan) values(keep bool) (out []string, wide bool) {
	for s.err == nil {
		if !keep || len(out) >= maxSQLCols {
			wide = wide || keep
			end := s.skipSegment()
			if end != ',' {
				return out, wide
			}
			continue
		}
		out = append(out, s.value())
		s.skipSpace()
		c, ok := s.get()
		if !ok || c == ')' {
			return out, wide
		}
		// c is ','
	}
	return out, wide
}

func (s *sqlScan) value() string {
	s.skipSpace()
	c, ok := s.peek()
	if !ok {
		return ""
	}
	if c == '\'' || c == '"' {
		s.br.ReadByte()
		return s.quoted(c, maxSQLValue)
	}
	var b []byte
	for {
		c, ok := s.peek()
		if !ok || c == ',' || c == ')' || isSpace(c) {
			break
		}
		if c == '(' { // a function call: skip it, keep nothing
			s.br.ReadByte()
			depth := 1
			for depth > 0 {
				c, ok := s.get()
				if !ok {
					return ""
				}
				switch c {
				case '\'', '"', '`':
					s.quoted(c, 0)
				case '(':
					depth++
				case ')':
					depth--
				}
			}
			return ""
		}
		s.br.ReadByte()
		if len(b) < 256 {
			b = append(b, c)
		}
	}
	tok := string(b)
	if strings.EqualFold(tok, "NULL") {
		return ""
	}
	if strings.HasPrefix(tok, "_") { // a character-set marker such as _binary 'x'
		return s.value()
	}
	return tok
}
