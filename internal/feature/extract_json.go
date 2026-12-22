package feature

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// Only retain the fields selected by the protocol projection. Large strings
// (prompts, arguments, base64, etc.) never enter a JSON decoder. Each top-level
// list is consumed one element at a time. The budgets also bound pathological
// single messages with huge lists of parts or nested namespace declarations.
const (
	maxDepth         = 256
	maxFieldsPerItem = 16384
	maxWordsPerItem  = 512 << 10
	maxWireWord      = 6 * maxResourceBytes // even a fully \u-escaped identifier
)

var errInvalidRequest = errors.New("invalid or ambiguous feature routing input")

type value struct {
	kind     byte
	nonempty bool
	word     string
	fields   map[string]value
	list     []value
}

func (v value) has(key string) bool {
	f := v.fields[key]
	return f.kind != 0 && (f.kind != '[' || f.nonempty)
}
func (v value) get(key string) string { return v.fields[key].word }

type scanner struct {
	*bufio.Reader
	emit              func(key string, v value) error
	fields, wordBytes int
	scratch           [maxWireWord + 2]byte
}

func scanRequest(r io.Reader, root string, emit func(string, value) error) error {
	s := scanner{Reader: bufio.NewReaderSize(r, 8<<10), emit: emit}
	if ch, err := s.next(); err != nil || ch != '{' {
		return errInvalidRequest
	}
	if _, err := s.readValue('{', root, 0, ""); err != nil {
		return err
	}
	if _, err := s.next(); err != io.EOF {
		return errInvalidRequest
	}
	return nil
}

func (s *scanner) next() (byte, error) {
	for {
		b, err := s.ReadByte()
		if err != nil || b != ' ' && b != '\r' && b != '\n' && b != '\t' {
			return b, err
		}
	}
}

// shape is empty in opaque subtrees. stream is nonempty only for a root
// member, where the consumer can immediately discard each completed element.
func (s *scanner) readValue(first byte, shape string, depth int, stream string) (value, error) {
	if depth > maxDepth {
		return value{}, errInvalidRequest
	}
	if shape != "" {
		s.fields++
		if s.fields > maxFieldsPerItem {
			return value{}, errInvalidRequest
		}
	}

	shape, allowList := strings.CutPrefix(shape, "[]")
	if first == '[' && !allowList && shape != "" && shape != "flag" || first == '{' && shape == "word" {
		return value{}, errInvalidRequest
	}
	switch first {
	case '{', '[':
		return s.compound(first, shape, depth, stream)
	case '"':
		// For input images and prompts only inspect presence. A data URL
		// may be almost as large as the entire request budget.
		nonempty := false
		if shape == "imageText" {
			b, err := s.ReadByte()
			for b == ' ' && err == nil {
				b, err = s.ReadByte()
			}
			if err != nil || s.UnreadByte() != nil {
				return value{}, errInvalidRequest
			}
			nonempty = b != '"'
		}
		word, err := s.readString(shape == "word" || shape == "ref")
		s.wordBytes += len(word)
		if err != nil || s.wordBytes > maxWordsPerItem {
			return value{}, errInvalidRequest
		}
		return value{kind: first, word: word, nonempty: nonempty}, nil
	default:
		return s.primitive(first)
	}
}

func (s *scanner) compound(first byte, shape string, depth int, stream string) (value, error) {
	v := value{kind: first}
	spec := projection[shape]
	end := byte(']')
	if first == '{' {
		end = '}'
		if spec != nil {
			v.fields = make(map[string]value)
		}
	} else if shape == "flag" {
		// Only the presence of the list matters, e.g. search commands.
		shape = ""
	}
	ch, err := s.next()
	if err != nil {
		return value{}, errInvalidRequest
	}
	if ch == end {
		return v, nil
	}
	v.nonempty = true
	for {
		key, child, emit := "", shape, ""
		if first == '{' {
			if ch != '"' {
				return value{}, errInvalidRequest
			}
			key, err = s.readKey(spec != nil, shape == "images" || shape == "imageRef")
			if err != nil {
				return value{}, err
			}
			if _, dup := v.fields[key]; dup {
				return value{}, errInvalidRequest
			}
			child = spec[key]
			if depth == 0 && child != "" {
				s.fields, s.wordBytes = 0, 0
				emit = key
			}
			ch, err = s.next()
			if err != nil {
				return value{}, errInvalidRequest
			}
			if child == "[]imageRef" && ch != '[' {
				return value{}, errInvalidRequest
			}
		}
		part, err := s.readValue(ch, child, depth+1, emit)
		if err != nil {
			return value{}, err
		}
		switch {
		case child == "":
			// Skip all opaque data.
		case first == '{':
			if emit != "" {
				if part.kind != '[' || child == "flag" {
					if err := s.emit(key, part); err != nil {
						return value{}, err
					}
				}
				part = value{} // keep only the key for duplicate detection
			}
			v.fields[key] = part
		case stream != "":
			if err := s.emit(stream, part); err != nil {
				return value{}, err
			}
			s.fields, s.wordBytes = 0, 0
		default:
			v.list = append(v.list, part)
		}
		ch, err = s.next()
		if err != nil {
			return value{}, errInvalidRequest
		}
		if ch == end {
			return v, nil
		}
		if ch != ',' {
			return value{}, errInvalidRequest
		}
		ch, err = s.next()
		if err != nil {
			return value{}, errInvalidRequest
		}
	}
}

func (s *scanner) readKey(capture, exact bool) (string, error) {
	key, err := s.readString(capture)
	if err != nil {
		return "", err
	}
	if ch, err := s.next(); err != nil || ch != ':' {
		return "", errInvalidRequest
	}
	// Match Go's case folding of ASCII field names, including Unicode long s.
	// Escapes are decoded before checking for duplicate routing fields.
	folded := strings.ReplaceAll(strings.ToLower(key), "ſ", "s")
	if exact && key != folded {
		return "", errInvalidRequest
	}
	return folded, nil
}

// Validate booleans, null and numbers without allocating a slice proportional
// to an attacker-controlled number literal.
func (s *scanner) primitive(first byte) (value, error) {
	s.scratch[0] = first
	for n := 1; n < len(s.scratch); n++ {
		b, err := s.ReadByte()
		if err != nil {
			return value{}, errInvalidRequest
		}
		switch b {
		case ',', ']', '}', ' ', '\t', '\n', '\r':
			if !json.Valid(s.scratch[:n]) {
				return value{}, errInvalidRequest
			}
			if first == 'n' {
				first = 0
			}
			return value{kind: first}, s.UnreadByte()
		default:
			s.scratch[n] = b
		}
	}
	return value{}, errInvalidRequest
}

// readString consumes a string after its opening quote. The hot path examines
// runs directly in the reader's buffer without allocating or decoding them.
func (s *scanner) readString(capture bool) (string, error) {
	s.scratch[0] = '"'
	n := 1
	escaped := false
	for {
		if s.Buffered() == 0 {
			if _, err := s.Peek(1); err != nil {
				return "", errInvalidRequest
			}
		}
		chunk, _ := s.Peek(s.Buffered())
		i := 0
		for i < len(chunk) && chunk[i] >= ' ' && chunk[i] != '"' && chunk[i] != '\\' {
			i++
		}
		if capture {
			if i+n > maxWireWord+1 {
				return "", errInvalidRequest
			}
			n += copy(s.scratch[n:], chunk[:i])
		}
		if _, err := s.Discard(i); err != nil {
			return "", err
		}
		if i == len(chunk) {
			continue
		}
		b, err := s.ReadByte()
		if err != nil {
			return "", errInvalidRequest
		}
		if b == '"' {
			if !capture {
				return "", nil
			}
			if !utf8.Valid(s.scratch[1:n]) {
				return "", errInvalidRequest
			}
			if !escaped {
				return string(s.scratch[1:n]), nil
			}
			s.scratch[n] = '"'
			var word string
			if json.Unmarshal(s.scratch[:n+1], &word) != nil {
				return "", errInvalidRequest
			}
			return word, nil
		}
		if b != '\\' {
			return "", errInvalidRequest
		}
		escaped = true
		c, err := s.ReadByte()
		if err != nil || !strings.ContainsRune(`"\/bfnrtu`, rune(c)) {
			return "", errInvalidRequest
		}
		if capture {
			if n+2 > maxWireWord+1 {
				return "", errInvalidRequest
			}
			s.scratch[n], s.scratch[n+1] = b, c
			n += 2
		}
		if c == 'u' {
			for range 4 {
				h, err := s.ReadByte()
				if err != nil || !(h >= 'a' && h <= 'f' || h >= 'A' && h <= 'F' || h >= '0' && h <= '9') {
					return "", errInvalidRequest
				}
				if capture {
					if n >= maxWireWord+1 {
						return "", errInvalidRequest
					}
					s.scratch[n] = h
					n++
				}
			}
		}
	}
}
