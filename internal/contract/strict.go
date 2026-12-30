// Package contract implements strict JSON decoding and validation against the
// embedded shared schemas.
package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxDocumentBytes bounds any contract document read from disk.
	MaxDocumentBytes = 1 << 20
	maxDepth         = 64
	maxExponent      = 400
	maxExactInteger  = 1 << 53
)

// ReadFile reads a document, stopping just past the size limit so that
// DecodeStrict rejects a larger file without loading it.
func ReadFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, errors.New("this is a directory, not a JSON file")
	}
	return io.ReadAll(io.LimitReader(f, MaxDocumentBytes+1))
}

// DecodeStrict parses exactly one JSON document. Beyond encoding/json it rejects
// duplicate object keys, trailing content, invalid UTF-8 and numbers that are
// not finite float64 values. Integral numbers are normalized (5.0 becomes 5) so
// Go and JavaScript readers agree on the typed value.
func DecodeStrict(data []byte) (any, error) {
	if len(data) > MaxDocumentBytes {
		return nil, fmt.Errorf("document exceeds %d bytes", MaxDocumentBytes)
	}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		return nil, errors.New("document starts with a byte order mark; save it as UTF-8 without BOM")
	}
	if !utf8.Valid(data) {
		return nil, errors.New("document is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec, "$", 0)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("unexpected end of JSON document")
		}
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected content after the JSON document")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder, path string, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("%s: nesting deeper than %d levels", path, maxDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Number:
		n, err := normalizeNumber(t.String())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return n, nil
	case json.Delim:
		if t == '{' {
			obj := map[string]any{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("%s: object key is not a string", path)
				}
				if _, dup := obj[key]; dup {
					return nil, fmt.Errorf("%s: duplicate key %q", path, key)
				}
				if obj[key], err = decodeValue(dec, path+"."+key, depth+1); err != nil {
					return nil, err
				}
			}
			_, err := dec.Token()
			return obj, err
		}
		arr := []any{}
		for dec.More() {
			v, err := decodeValue(dec, fmt.Sprintf("%s[%d]", path, len(arr)), depth+1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := dec.Token()
		return arr, err
	default:
		return tok, nil // string, bool or nil
	}
}

func normalizeNumber(s string) (json.Number, error) {
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		// Bound exponents before any arbitrary-precision code sees them.
		exp, err := strconv.Atoi(s[i+1:])
		if err != nil || exp > maxExponent || exp < -maxExponent {
			return "", fmt.Errorf("number %.40q has an out-of-range exponent", s)
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return "", fmt.Errorf("number %.40q is not finite", s)
	}
	if f == math.Trunc(f) && math.Abs(f) <= maxExactInteger {
		return json.Number(strconv.FormatInt(int64(f), 10)), nil
	}
	return json.Number(strconv.FormatFloat(f, 'g', -1, 64)), nil
}
