package contract

import (
	"strings"
	"testing"
)

func TestDecodeStrictRejects(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"duplicate key":     {`{"a":1,"a":1}`, `duplicate key "a"`},
		"nested duplicate":  {`{"x":[{"b":1,"b":2}]}`, `$.x[0]: duplicate key "b"`},
		"escaped duplicate": {`{"a":1,"\u0061":2}`, "duplicate key"},
		"trailing document": {`{} {}`, "after the JSON document"},
		"trailing garbage":  {`{} x`, "after the JSON document"},
		"trailing bracket":  {`{}}`, "after the JSON document"},
		"truncated":         {`{"a":`, "end of JSON"},
		"empty":             {``, "end of JSON"},
		"malformed":         {`{"a" 1}`, ""},
		"comment":           {`{/*x*/}`, ""},
		"NaN":               {`{"a":NaN}`, ""},
		"infinite":          {`{"a":1e309}`, "not finite"},
		"huge exponent":     {`{"a":1e1000000000}`, "exponent"},
		"huge neg exponent": {`{"a":1e-1000000000}`, "exponent"},
		"byte order mark":   {"\xEF\xBB\xBF{}", "byte order mark"},
		"invalid UTF-8":     {"{\"a\":\"\xff\"}", "UTF-8"},
		"excessive nesting": {strings.Repeat("[", 100) + strings.Repeat("]", 100), "nesting"},
		"oversized":         {`"` + strings.Repeat("a", MaxDocumentBytes) + `"`, "exceeds"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := DecodeStrict([]byte(tc.in))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestNumbersAreNormalized(t *testing.T) {
	for in, want := range map[string]string{
		"5": "5", "5.0": "5", "5e0": "5", "-0": "0", "0.5": "0.5", "4294967295": "4294967295",
	} {
		if got, err := normalizeNumber(in); err != nil || got.String() != want {
			t.Errorf("normalizeNumber(%s) = %v, %v; want %s", in, got, err, want)
		}
	}
}
