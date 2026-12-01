package runatal

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// readBounded reads at most limit bytes from r. It reads limit+1 bytes so an oversized input is detected without
// reading it all, and reports errTooLong when there is more.
func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errTooLong
	}
	return data, nil
}

// checkJSON validates the syntax of one JSON document token by token before it is decoded: valid UTF-8 (including
// escapes), no duplicate object member names at any depth, nesting of at most maxJSONDepth and no trailing data.
// The standard library's v1 decoder silently keeps the last duplicate member, so this runs first.
func checkJSON(data []byte) error {
	if !utf8.Valid(data) {
		return errInvalidUTF8
	}
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		if _, err := d.ReadToken(); err != nil {
			if errors.Is(err, io.EOF) {
				return errTruncatedJSON
			}
			return err
		}
		if d.StackDepth() > maxJSONDepth {
			return fmt.Errorf("%w (limit %d)", errTooDeep, maxJSONDepth)
		}
		if d.StackDepth() == 0 {
			break
		}
	}
	switch _, err := d.ReadToken(); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fmt.Errorf("trailing data: %w", err)
	default:
		return errTrailingData
	}
}

// Document-level JSON errors. None quotes the document.
var (
	errTruncatedJSON = errors.New("truncated JSON")
	errTooDeep       = errors.New("JSON nested too deeply")
	errTrailingData  = errors.New("trailing data after the JSON document")
)

// redactJSON returns a decoding error that quotes nothing from the document. The JSON packages quote member names,
// numbers and characters, and their pointers can run through unknown members. A syntax error is reported by its
// byte offset only (and named when it is a duplicate member name); a type error by its offset, the JSON kind found
// and its pointer, which runs through recognised members and array indexes only.
func redactJSON(err error) error {
	var syn *jsontext.SyntacticError
	var sem *json.SemanticError
	switch {
	case errors.Is(err, jsontext.ErrDuplicateName) && errors.As(err, &syn):
		return fmt.Errorf("duplicate object member name at or after byte %d", syn.ByteOffset)
	case errors.As(err, &syn):
		return fmt.Errorf("JSON syntax error at or after byte %d", syn.ByteOffset)
	case errors.As(err, &sem):
		return fmt.Errorf("JSON %s not accepted at or after byte %d within %q", kindName(sem.JSONKind), sem.ByteOffset,
			string(sem.JSONPointer))
	case errors.Is(err, errInvalidUTF8), errors.Is(err, errTruncatedJSON), errors.Is(err, errTooDeep),
		errors.Is(err, errTrailingData):
		return err
	default:
		return errors.New("malformed JSON")
	}
}

// kindName names a JSON kind in words.
func kindName(k jsontext.Kind) string {
	switch k {
	case 'n':
		return "null"
	case 'f', 't':
		return "boolean"
	case '"':
		return "string"
	case '0':
		return "number"
	case '{':
		return "object"
	case '[':
		return "array"
	default:
		return "value"
	}
}

// decodeStrict checks data with checkJSON and decodes it into v. Member names match case-sensitively; unknown
// members are ignored so optional fields added by later minor versions are tolerated.
func decodeStrict(data []byte, v any) error {
	if err := checkJSON(data); err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// idList is an optional list of IDs that remembers whether it was present, so an explicitly empty (or null) list
// can be told apart from an omitted one.
type idList struct {
	present bool
	ids     []string
}

// UnmarshalJSONFrom implements json.UnmarshalerFrom.
func (l *idList) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	l.present = true
	if d.PeekKind() == 'n' {
		_, err := d.ReadToken()
		l.ids = nil
		return err
	}
	return json.UnmarshalDecode(d, &l.ids)
}
