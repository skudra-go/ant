package ant

import "testing"

// A statement counts as a read by its first word, after the comments and
// hints that may come before it.
func TestReadsRows(t *testing.T) {
	for sql, want := range map[string]bool{
		"SELECT 1":                             true,
		"  select 1":                           true,
		"(SELECT 1) UNION (SELECT 2)":          true,
		"WITH x AS (SELECT 1) SELECT * FROM x": true,
		"/* hint */ SELECT 1":                  true,
		"-- list users\nSELECT 1":              true,
		"-- a\n-- b\n/* c */ SELECT 1":         true,
		"-- only a comment":                    false,
		"/* unterminated SELECT":               false,
		"INSERT INTO t VALUES (1)":             false,
		"UPDATE t SET a = 1":                   false,
		"-- SELECT\nDELETE FROM t":             false,
		"SELECTED":                             false,
		"":                                     false,
	} {
		if got := readsRows(sql); got != want {
			t.Errorf("readsRows(%q) = %v, want %v", sql, got, want)
		}
	}
}
