package anttest

import (
	"encoding/json"
	"testing"
)

// A fixture number that is not an int64 keeps every digit the file
// wrote, so a decimal column stores it exactly (#567).
func TestPlainKeepsDecimalDigits(t *testing.T) {
	got, err := plain(json.Number("12345678901234567890.1234567891"))
	if err != nil {
		t.Fatal(err)
	}

	if got != "12345678901234567890.1234567891" {
		t.Fatalf("plain() = %#v, want the exact digits as text", got)
	}
}

// A short one stays a number, so that an integer column takes 1.0 and 1e3.
func TestPlainKeepsShortNumbers(t *testing.T) {
	for text, want := range map[string]any{
		"42":                   int64(42),
		"1.0":                  1.0,
		"1e3":                  1000.0,
		"-0.1":                 -0.1,
		"0.000000000000000001": 1e-18,
		"9223372036854775808":  "9223372036854775808",
	} {
		got, err := plain(json.Number(text))
		if err != nil {
			t.Fatal(err)
		}

		if got != want {
			t.Fatalf("plain(%s) = %#v, want %#v", text, got, want)
		}
	}
}
