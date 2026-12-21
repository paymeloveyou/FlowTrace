// Package clashjson reads /connections of the Clash API, as mihomo and
// sing-box serve it, into a kernel.Snapshot.
//
// A kernel is asked for its connections twice a second, and answers with a
// few hundred bytes for each, most of which FlowTrace has no use for and
// nearly all of which it has read before. So the answer is read here as it
// is written, byte by byte, with nothing made of what is not kept, and the
// names it holds are given as the strings they were the last time.
//
// What a Parser makes of an answer is what encoding/json makes of it when
// it reads the same fields: the same snapshot of one that is JSON, and an
// error of one that is not, or that has another kind of value where a
// field is. A name written twice in one object is the exception: the last
// one is kept, where encoding/json may keep some of both.
package clashjson

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"flowtrace/internal/kernel"
)

// Dialect is which kernel wrote the connections: they differ in how they
// name a connection's process and its rule.
type Dialect uint8

const (
	// Mihomo writes the name of the process, and a rule and its payload
	// apart: RuleSet and proxy, kept as RuleSet(proxy).
	Mihomo Dialect = iota
	// SingBox writes the path of the process, and the rule with what it did
	// after it: "domain=example.com => route(PROXY)", kept as
	// domain=example.com.
	SingBox
)

const (
	// maxNames is how many names are kept to be given again. Past that many
	// they are all forgotten, and kept again as they come.
	maxNames = 2048
	// The connections' ids are kept apart, as many as four snapshots have,
	// and no fewer than minIDs nor more than maxIDs: a connection's id comes
	// with every snapshot while it is open, and never after.
	minIDs = 2048
	maxIDs = 1 << 16
	// maxKept is how long a name may be to be kept.
	maxKept = 256

	// The buffer an answer is read into is kept for the next. One that grew
	// past maxBuffer for an answer and is then mostly empty is given up for
	// one of minBuffer: an answer that large is a kernel's busiest moment.
	minBuffer = 64 << 10
	maxBuffer = 512 << 10
	// maxBody is how long an answer may be at all.
	maxBody = 256 << 20
	// maxScratch is how large the scratch the strings written with escapes
	// are read into is kept between answers.
	maxScratch = 16 << 10

	// maxDepth is how deep arrays and objects may be in one another, as
	// encoding/json has it.
	maxDepth = 10000
)

// Parser reads the connections of one kernel, again and again. It keeps
// what the next reading needs of the last: the buffer, and the names. The
// zero Parser is ready, and reads mihomo's. It is one goroutine's at a time.
type Parser struct {
	Dialect Dialect

	buf     []byte // an answer, read whole
	scratch []byte // the strings of the connection being read that are written with escapes
	names   interner
	ids     interner
	last    int // how many connections the last snapshot had
	// wide is whether the string last read is other than ASCII letters as
	// they are written: it has an escape, or a letter of more than a byte.
	wide bool
}

// SyntaxError is what is wrong with an answer, and at which byte of it.
type SyntaxError struct {
	Offset int
	What   string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("connections: %s at byte %d", e.What, e.Offset)
}

// interner gives one string for the same bytes every time, for as long as
// it keeps it: up to max of them, after which it forgets them all.
type interner struct {
	m   map[string]string
	max int
}

func (in *interner) get(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	// No string is made of b to look it up.
	if s, ok := in.m[string(b)]; ok {
		return s
	}
	s := string(b)
	if len(s) > maxKept {
		return s
	}
	if len(in.m) >= in.max {
		clear(in.m)
	}
	if in.m == nil {
		in.m = make(map[string]string, 64)
	}
	in.m[s] = s
	return s
}

// Read reads an answer to its end and parses it. What follows the JSON is
// read and left out, so that the connection it came by can be used again.
func (p *Parser) Read(r io.Reader) (*kernel.Snapshot, error) {
	buf := p.buf[:0]
	if cap(buf) == 0 {
		buf = make([]byte, 0, minBuffer)
	}
	var failed error
	for {
		if len(buf) == cap(buf) {
			if len(buf) >= maxBody {
				p.buf = nil
				return nil, fmt.Errorf("connections: an answer of more than %d bytes", maxBody)
			}
			buf = append(buf, 0)[:len(buf)]
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err != io.EOF {
				failed = err
			}
			break
		}
	}
	// The buffer is kept for the next answer, unless it grew for one far
	// larger than this: the next starts over at minBuffer then. Nothing of
	// it is kept in the snapshot, so the next answer may be read into it.
	p.buf = buf[:0]
	if cap(buf) > maxBuffer && len(buf) <= cap(buf)/2 {
		p.buf = nil
	}
	s, err := p.Parse(buf)
	// An answer that broke off is an error unless all of it was there.
	if err != nil && failed != nil {
		return nil, failed
	}
	return s, err
}

// Parse makes a snapshot of an answer. Nothing of data is kept.
func (p *Parser) Parse(data []byte) (*kernel.Snapshot, error) {
	if p.names.max == 0 {
		p.names.max, p.ids.max = maxNames, minIDs
	}
	s := &kernel.Snapshot{}
	i := space(data, 0)
	switch {
	case i == len(data):
		return nil, io.EOF
	case data[i] == '{':
		if _, err := p.top(data, i, s); err != nil {
			return nil, err
		}
	case data[i] == 'n':
		// Nothing, which is no error, and no connection.
		if _, err := literal(data, i, "null"); err != nil {
			return nil, err
		}
	default:
		return nil, bad(data, i, "is no object of connections")
	}
	if s.Conns == nil {
		s.Conns = []kernel.Conn{}
	}
	p.last = len(s.Conns)
	p.ids.max = min(max(4*p.last, minIDs), maxIDs)
	if cap(p.scratch) > maxScratch {
		// Grown for a name of a size seldom seen again.
		p.scratch = nil
	}
	return s, nil
}

// The fields kept, of the answer, of a connection and of its metadata.
const (
	fNone = iota
	fDownloadTotal
	fUploadTotal
	fConnections

	fID
	fUpload
	fDownload
	fMetadata
	fChains
	fRule
	fRulePayload

	fHost
	fSniffHost
	fDestinationIP
	fProcess
	fProcessPath
)

type field struct {
	name string
	f    int
}

var (
	topFields  = []field{{"downloadTotal", fDownloadTotal}, {"uploadTotal", fUploadTotal}, {"connections", fConnections}}
	connFields = []field{{"id", fID}, {"upload", fUpload}, {"download", fDownload}, {"metadata", fMetadata},
		{"chains", fChains}, {"rule", fRule}, {"rulePayload", fRulePayload}}
	metaFields = []field{{"host", fHost}, {"sniffHost", fSniffHost}, {"destinationIP", fDestinationIP},
		{"process", fProcess}, {"processPath", fProcessPath}}
)

// folded is the field a name is in other letters than the field's own:
// encoding/json takes ID for id, and so is it taken here. wide is whether
// the name has more than ASCII, as only then may it be as long as no field
// and still be one.
func folded(name []byte, wide bool, fields []field) int {
	if len(name) == 0 {
		return fNone
	}
	for _, f := range fields {
		if !wide && (len(name) != len(f.name) || name[0]|0x20 != f.name[0]) {
			continue
		}
		if bytes.EqualFold(name, []byte(f.name)) {
			return f.f
		}
	}
	return fNone
}

func topField(name []byte, wide bool) int {
	switch string(name) {
	case "downloadTotal":
		return fDownloadTotal
	case "uploadTotal":
		return fUploadTotal
	case "connections":
		return fConnections
	}
	return folded(name, wide, topFields)
}

func connField(name []byte, wide bool) int {
	switch string(name) {
	case "id":
		return fID
	case "upload":
		return fUpload
	case "download":
		return fDownload
	case "metadata":
		return fMetadata
	case "chains":
		return fChains
	case "rule":
		return fRule
	case "rulePayload":
		return fRulePayload
	}
	return folded(name, wide, connFields)
}

func metaField(name []byte, wide bool) int {
	switch string(name) {
	case "host":
		return fHost
	case "sniffHost":
		return fSniffHost
	case "destinationIP":
		return fDestinationIP
	case "process":
		return fProcess
	case "processPath":
		return fProcessPath
	}
	return folded(name, wide, metaFields)
}

// top reads the answer: the object that starts at data[i].
func (p *Parser) top(b []byte, i int, s *kernel.Snapshot) (int, error) {
	i = space(b, i+1)
	if i < len(b) && b[i] == '}' {
		return i + 1, nil
	}
	for {
		p.scratch = p.scratch[:0]
		name, i2, err := p.name(b, i)
		if err != nil {
			return i2, err
		}
		i = i2
		switch topField(name, p.wide) {
		case fDownloadTotal:
			i, err = integer(b, i, &s.DownloadTotal)
		case fUploadTotal:
			i, err = integer(b, i, &s.UploadTotal)
		case fConnections:
			i, err = p.conns(b, i, s)
		default:
			i, err = skip(b, i, 1)
		}
		if err != nil {
			return i, err
		}
		var more bool
		if i, more, err = end(b, i, '}'); err != nil || !more {
			return i, err
		}
	}
}

// conns reads the connections: an array of them, or null.
func (p *Parser) conns(b []byte, i int, s *kernel.Snapshot) (int, error) {
	if i >= len(b) {
		return i, io.ErrUnexpectedEOF
	}
	s.Conns = s.Conns[:0]
	switch b[i] {
	case 'n':
		return literal(b, i, "null")
	case '[':
	default:
		return i, bad(b, i, "where the connections are to be")
	}
	i = space(b, i+1)
	if i < len(b) && b[i] == ']' {
		return i + 1, nil
	}
	if s.Conns == nil {
		// As many as the last time, and a few more: connections come and go.
		s.Conns = make([]kernel.Conn, 0, p.last+p.last/16+8)
	}
	for {
		if i >= len(b) {
			return i, io.ErrUnexpectedEOF
		}
		s.Conns = append(s.Conns, kernel.Conn{})
		var err error
		switch b[i] {
		case '{':
			i, err = p.conn(b, i, &s.Conns[len(s.Conns)-1])
		case 'n':
			i, err = literal(b, i, "null")
		default:
			err = bad(b, i, "where a connection is to be")
		}
		if err != nil {
			return i, err
		}
		var more bool
		if i, more, err = end(b, i, ']'); err != nil || !more {
			return i, err
		}
	}
}

// held is what a connection's process and rule are made of, which are not
// known until all of it is read: its fields come in any order.
type held struct {
	rule, payload, process, path []byte
}

// conn reads a connection: the object that starts at b[i].
func (p *Parser) conn(b []byte, i int, k *kernel.Conn) (int, error) {
	p.scratch = p.scratch[:0]
	var w held
	i = space(b, i+1)
	if i < len(b) && b[i] == '}' {
		return i + 1, nil
	}
	for {
		name, i2, err := p.name(b, i)
		if err != nil {
			return i2, err
		}
		i = i2
		var v []byte
		var ok bool
		switch connField(name, p.wide) {
		case fID:
			if v, ok, i, err = p.text(b, i); ok {
				k.ID = p.ids.get(v)
			}
		case fUpload:
			i, err = integer(b, i, &k.Upload)
		case fDownload:
			i, err = integer(b, i, &k.Download)
		case fMetadata:
			i, err = p.metadata(b, i, k, &w)
		case fChains:
			i, err = p.chains(b, i, k)
		case fRule:
			if v, ok, i, err = p.text(b, i); ok {
				w.rule = v
			}
		case fRulePayload:
			if v, ok, i, err = p.text(b, i); ok {
				w.payload = v
			}
		default:
			i, err = skip(b, i, 3)
		}
		if err != nil {
			return i, err
		}
		var more bool
		if i, more, err = end(b, i, '}'); err != nil {
			return i, err
		} else if !more {
			break
		}
	}
	if p.Dialect == SingBox {
		k.Process = p.names.get(SingBoxProcess(w.process, w.path))
		mark := len(p.scratch)
		p.scratch = AppendSingBoxRule(p.scratch, w.rule, w.payload)
		k.Rule = p.names.get(p.scratch[mark:])
		return i, nil
	}
	k.Process = p.names.get(w.process)
	rule := w.rule
	if len(w.payload) > 0 {
		mark := len(p.scratch)
		p.scratch = append(append(append(append(p.scratch, w.rule...), '('), w.payload...), ')')
		rule = p.scratch[mark:]
	}
	k.Rule = p.names.get(rule)
	return i, nil
}

// metadata reads a connection's metadata: an object, or null.
func (p *Parser) metadata(b []byte, i int, k *kernel.Conn, w *held) (int, error) {
	if i >= len(b) {
		return i, io.ErrUnexpectedEOF
	}
	switch b[i] {
	case 'n':
		return literal(b, i, "null")
	case '{':
	default:
		return i, bad(b, i, "where a connection's metadata is to be")
	}
	i = space(b, i+1)
	if i < len(b) && b[i] == '}' {
		return i + 1, nil
	}
	for {
		name, i2, err := p.name(b, i)
		if err != nil {
			return i2, err
		}
		i = i2
		f := metaField(name, p.wide)
		// mihomo's process is a name already, and its path is not read.
		if f == fProcessPath && p.Dialect != SingBox {
			f = fNone
		}
		var v []byte
		var ok bool
		switch f {
		case fHost:
			if v, ok, i, err = p.text(b, i); ok {
				k.Host = p.names.get(v)
			}
		case fSniffHost:
			if v, ok, i, err = p.text(b, i); ok {
				k.Sniffed = p.names.get(v)
			}
		case fDestinationIP:
			if v, ok, i, err = p.text(b, i); ok {
				k.DestIP = p.names.get(v)
			}
		case fProcess:
			if v, ok, i, err = p.text(b, i); ok {
				w.process = v
			}
		case fProcessPath:
			if v, ok, i, err = p.text(b, i); ok {
				w.path = v
			}
		default:
			i, err = skip(b, i, 4)
		}
		if err != nil {
			return i, err
		}
		var more bool
		if i, more, err = end(b, i, '}'); err != nil || !more {
			return i, err
		}
	}
}

// chains reads the outbounds a connection goes by, from the one that
// carries it up to the group its rule named: an array of names, or null.
// The first and the last are all that is kept of them.
func (p *Parser) chains(b []byte, i int, k *kernel.Conn) (int, error) {
	if i >= len(b) {
		return i, io.ErrUnexpectedEOF
	}
	k.Node, k.Group = "", ""
	switch b[i] {
	case 'n':
		return literal(b, i, "null")
	case '[':
	default:
		return i, bad(b, i, "where a connection's chain is to be")
	}
	i = space(b, i+1)
	if i < len(b) && b[i] == ']' {
		return i + 1, nil
	}
	var first, last []byte
	for n := 0; ; n++ {
		v, _, i2, err := p.text(b, i)
		if err != nil {
			return i2, err
		}
		if n == 0 {
			first = v
		}
		last = v
		var more bool
		if i, more, err = end(b, i2, ']'); err != nil {
			return i, err
		} else if !more {
			k.Node = p.names.get(first)
			k.Group = k.Node
			if n > 0 {
				k.Group = p.names.get(last)
			}
			return i, nil
		}
	}
}

// SingBoxProcess is the name of the process that opened a connection, of
// what sing-box says of it. It writes the path alone
// (metadata.processPath), in the way of the system it runs on, which may
// not be this one: a router's /usr/bin/curl, this computer's
// C:\...\curl.exe. What is returned is part of what was given.
func SingBoxProcess(process, path []byte) []byte {
	if name := bytes.TrimSpace(process); len(name) > 0 {
		return name
	}
	path = bytes.TrimSpace(path)
	for len(path) > 0 && isSlash(path[len(path)-1]) {
		path = path[:len(path)-1]
	}
	for i := len(path) - 1; i >= 0; i-- {
		if isSlash(path[i]) {
			return path[i+1:]
		}
	}
	return path
}

func isSlash(c byte) bool { return c == '\\' || c == '/' }

var arrow = []byte(" => ")

// AppendSingBoxRule appends to dst the rule that matched a connection,
// without what it did: sing-box writes "domain=example.com =>
// route(PROXY)", and the outbound is the connection's node and group
// already. A payload apart, as mihomo writes it, follows in brackets.
func AppendSingBoxRule(dst, rule, payload []byte) []byte {
	if at := bytes.Index(rule, arrow); at >= 0 {
		rule = rule[:at]
	}
	dst = append(dst, bytes.TrimSpace(rule)...)
	if len(payload) > 0 {
		dst = append(append(append(dst, '('), payload...), ')')
	}
	return dst
}

// name reads the name of an object's member, and the colon after it: b[i]
// is to be the quote it starts with. What follows is the member's value.
func (p *Parser) name(b []byte, i int) (name []byte, next int, err error) {
	if i >= len(b) {
		return nil, i, io.ErrUnexpectedEOF
	}
	if b[i] != '"' {
		return nil, i, bad(b, i, "where a name is to be")
	}
	if name, i, err = p.str(b, i); err != nil {
		return nil, i, err
	}
	if i < len(b) && b[i] == ':' { // as it is written, with no space
		i++
	} else {
		if i = space(b, i); i >= len(b) {
			return nil, i, io.ErrUnexpectedEOF
		}
		if b[i] != ':' {
			return nil, i, bad(b, i, "after a name")
		}
		i++
	}
	return name, space(b, i), nil
}

// end reads what follows a value in an object or an array: a comma, after
// which there is more, or what closes it.
func end(b []byte, i int, closer byte) (next int, more bool, err error) {
	if i = space(b, i); i >= len(b) {
		return i, false, io.ErrUnexpectedEOF
	}
	switch b[i] {
	case ',':
		return space(b, i+1), true, nil
	case closer:
		return i + 1, false, nil
	}
	return i, false, bad(b, i, "after a value")
}

// space is where what follows the white space at b[i] starts.
func space(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\n' || b[i] == '\t' || b[i] == '\r') {
		i++
	}
	return i
}

func bad(b []byte, i int, where string) error {
	if i >= len(b) {
		return io.ErrUnexpectedEOF
	}
	return &SyntaxError{i, fmt.Sprintf("%q %s", b[i], where)}
}

// literal reads one of the words true, false and null at b[i].
func literal(b []byte, i int, word string) (int, error) {
	if len(b)-i >= len(word) && string(b[i:i+len(word)]) == word {
		return i + len(word), nil
	}
	for j := 0; j < len(word); j++ {
		if i+j >= len(b) {
			return i + j, io.ErrUnexpectedEOF
		}
		if b[i+j] != word[j] {
			return i + j, bad(b, i+j, "in "+word)
		}
	}
	return i + len(word), nil
}

// integer reads a whole number at b[i] into v, or null, which leaves v.
// A number with a fraction or an exponent is none, nor is one too large.
func integer(b []byte, i int, v *int64) (int, error) {
	if i >= len(b) {
		return i, io.ErrUnexpectedEOF
	}
	if b[i] == 'n' {
		return literal(b, i, "null")
	}
	start := i
	neg := b[i] == '-'
	if neg {
		if i++; i >= len(b) {
			return i, io.ErrUnexpectedEOF
		}
	}
	var n uint64
	switch c := b[i]; {
	case c == '0':
		i++
	case '1' <= c && c <= '9':
		for ; i < len(b) && '0' <= b[i] && b[i] <= '9'; i++ {
			d := uint64(b[i] - '0')
			if n > (math.MaxUint64-d)/10 {
				return start, &SyntaxError{start, "a number too large"}
			}
			n = n*10 + d
		}
	default:
		return i, bad(b, i, "where a number is to be")
	}
	if i < len(b) && (b[i] == '.' || b[i] == 'e' || b[i] == 'E') {
		return start, &SyntaxError{start, "a number that is not whole"}
	}
	switch {
	case neg && n > 1<<63, !neg && n > math.MaxInt64:
		return start, &SyntaxError{start, "a number too large"}
	case neg:
		*v = -int64(n)
	default:
		*v = int64(n)
	}
	return i, nil
}

// plain are the bytes that are a letter of a string by themselves: ASCII
// but the control characters, the quote and the backslash. inString are
// those a string may have as they are: the same, and the bytes of longer
// letters.
var plain, inString = func() (plain, inString [256]bool) {
	for c := 0x20; c < 0x100; c++ {
		if c != '"' && c != '\\' {
			plain[c], inString[c] = c < utf8.RuneSelf, true
		}
	}
	return
}()

// text reads a string at b[i], or null, for which ok is false: what a
// field was it stays.
func (p *Parser) text(b []byte, i int) (v []byte, ok bool, next int, err error) {
	if i >= len(b) {
		return nil, false, i, io.ErrUnexpectedEOF
	}
	switch b[i] {
	case '"':
		v, next, err = p.str(b, i)
		return v, err == nil, next, err
	case 'n':
		next, err = literal(b, i, "null")
		return nil, false, next, err
	}
	return nil, false, i, bad(b, i, "where a string is to be")
}

// str reads the string that starts with the quote at b[i]: its text as it
// is meant, and where what follows it starts. The text is part of b when it
// is written as it is meant, and of the scratch when it is not, where it
// stays until the next connection is read.
func (p *Parser) str(b []byte, i int) (text []byte, next int, err error) {
	p.wide = false
	i++
	start := i
	for i < len(b) {
		c := b[i]
		if plain[c] {
			i++
			continue
		}
		switch {
		case c == '"':
			return b[start:i], i + 1, nil
		case c >= utf8.RuneSelf:
			if r, size := utf8.DecodeRune(b[i:]); r != utf8.RuneError || size != 1 {
				p.wide = true
				i += size
				continue
			}
			// Not UTF-8: read as encoding/json reads it.
			return p.unquote(b, start, i)
		case c == '\\':
			return p.unquote(b, start, i)
		default:
			return nil, i, &SyntaxError{i, "a control character in a string"}
		}
	}
	return nil, i, io.ErrUnexpectedEOF
}

// unquote reads on a string that started at b[start] and is, from b[i] on,
// not written as it is meant: with escapes, or with bytes that are no
// UTF-8, each of which is read as the replacement character.
func (p *Parser) unquote(b []byte, start, i int) (text []byte, next int, err error) {
	p.wide = true
	mark := len(p.scratch)
	out := append(p.scratch, b[start:i]...)
	for i < len(b) {
		c := b[i]
		switch {
		case plain[c]:
			out = append(out, c)
			i++
		case c == '"':
			p.scratch = out
			return out[mark:], i + 1, nil
		case c == '\\':
			if i+1 >= len(b) {
				return nil, i + 1, io.ErrUnexpectedEOF
			}
			switch e := b[i+1]; e {
			case '"', '\\', '/':
				out = append(out, e)
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				r, at := hex4(b, i)
				if r < 0 {
					return nil, at, bad(b, at, "in a \\u escape")
				}
				i += 6
				if utf16.IsSurrogate(r) {
					// A pair of them is one letter, and one alone is none.
					if r2, _ := hex4(b, i); utf16.DecodeRune(r, r2) != unicode.ReplacementChar {
						out = utf8.AppendRune(out, utf16.DecodeRune(r, r2))
						i += 6
						continue
					}
					r = unicode.ReplacementChar
				}
				out = utf8.AppendRune(out, r)
				continue
			default:
				return nil, i + 1, bad(b, i+1, "in an escape")
			}
			i += 2
		case c >= utf8.RuneSelf:
			r, size := utf8.DecodeRune(b[i:])
			out = utf8.AppendRune(out, r)
			i += size
		default:
			return nil, i, &SyntaxError{i, "a control character in a string"}
		}
	}
	return nil, i, io.ErrUnexpectedEOF
}

// hex4 is the number a \u escape at b[i] writes, in four hexadecimal
// digits. It is -1 when there is no such escape there, at is then the byte
// that is not of one, or the end.
func hex4(b []byte, i int) (r rune, at int) {
	if i+1 >= len(b) || b[i] != '\\' || b[i+1] != 'u' {
		return -1, i
	}
	for j := i + 2; j < i+6; j++ {
		if j >= len(b) {
			return -1, j
		}
		c := b[j]
		switch {
		case '0' <= c && c <= '9':
			c -= '0'
		case 'a' <= c && c <= 'f':
			c -= 'a' - 10
		case 'A' <= c && c <= 'F':
			c -= 'A' - 10
		default:
			return -1, j
		}
		r = r<<4 | rune(c)
	}
	return r, i + 6
}

// skip reads over the value at b[i], whatever it is, and makes nothing of
// it but sure that it is JSON. depth is how many arrays and objects it is
// in.
func skip(b []byte, i, depth int) (int, error) {
	if i >= len(b) {
		return i, io.ErrUnexpectedEOF
	}
	switch c := b[i]; {
	case c == '"':
		return skipString(b, i)
	case c == '{':
		if depth >= maxDepth {
			return i, &SyntaxError{i, "an object too deep in others"}
		}
		if i = space(b, i+1); i < len(b) && b[i] == '}' {
			return i + 1, nil
		}
		for {
			if i >= len(b) {
				return i, io.ErrUnexpectedEOF
			}
			if b[i] != '"' {
				return i, bad(b, i, "where a name is to be")
			}
			var err error
			if i, err = skipString(b, i); err != nil {
				return i, err
			}
			if i = space(b, i); i >= len(b) {
				return i, io.ErrUnexpectedEOF
			}
			if b[i] != ':' {
				return i, bad(b, i, "after a name")
			}
			if i, err = skip(b, space(b, i+1), depth+1); err != nil {
				return i, err
			}
			var more bool
			if i, more, err = end(b, i, '}'); err != nil || !more {
				return i, err
			}
		}
	case c == '[':
		if depth >= maxDepth {
			return i, &SyntaxError{i, "an array too deep in others"}
		}
		if i = space(b, i+1); i < len(b) && b[i] == ']' {
			return i + 1, nil
		}
		for {
			var err error
			if i, err = skip(b, i, depth+1); err != nil {
				return i, err
			}
			var more bool
			if i, more, err = end(b, i, ']'); err != nil || !more {
				return i, err
			}
		}
	case c == '-' || ('0' <= c && c <= '9'):
		return skipNumber(b, i)
	case c == 't':
		return literal(b, i, "true")
	case c == 'f':
		return literal(b, i, "false")
	case c == 'n':
		return literal(b, i, "null")
	}
	return i, bad(b, i, "where a value is to be")
}

// skipString reads over the string that starts with the quote at b[i].
func skipString(b []byte, i int) (int, error) {
	i++
	for i < len(b) {
		c := b[i]
		if inString[c] {
			i++
			continue
		}
		switch c {
		case '"':
			return i + 1, nil
		case '\\':
			if i+1 >= len(b) {
				return i + 1, io.ErrUnexpectedEOF
			}
			switch b[i+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i += 2
			case 'u':
				r, at := hex4(b, i)
				if r < 0 {
					return at, bad(b, at, "in a \\u escape")
				}
				i += 6
			default:
				return i + 1, bad(b, i+1, "in an escape")
			}
		default:
			return i, &SyntaxError{i, "a control character in a string"}
		}
	}
	return i, io.ErrUnexpectedEOF
}

// skipNumber reads over the number at b[i].
func skipNumber(b []byte, i int) (int, error) {
	digits := func() bool {
		start := i
		for i < len(b) && '0' <= b[i] && b[i] <= '9' {
			i++
		}
		return i > start
	}
	if b[i] == '-' {
		i++
	}
	switch {
	case i < len(b) && b[i] == '0':
		i++
	case !digits():
		return i, bad(b, i, "where a number is to be")
	}
	if i < len(b) && b[i] == '.' {
		if i++; !digits() {
			return i, bad(b, i, "after a decimal point")
		}
	}
	if i < len(b) && (b[i] == 'e' || b[i] == 'E') {
		if i++; i < len(b) && (b[i] == '+' || b[i] == '-') {
			i++
		}
		if !digits() {
			return i, bad(b, i, "in an exponent")
		}
	}
	return i, nil
}
