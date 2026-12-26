package jsontext

import (
	"encoding/json"
	"testing"
	"time"
)

type address struct {
	Street string `json:"street"`
	City   string `json:"city"`
	Zip    int    `json:"zip"`
}

type profile struct {
	Name    string    `json:"name"`
	Tags    []string  `json:"tags"`
	Address address   `json:"address"`
	Joined  time.Time `json:"joined"`
	Score   float64   `json:"score"`
}

func BenchmarkUnmarshal(b *testing.B) {
	data := []byte(
		`{"name":"Ann","tags":["a","b"],"address":{"street":"Main 1","city":"Riga","zip":1010},` +
			`"joined":"2026-12-25T10:00:00Z","score":1.5}`,
	)

	b.Run("typed", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			var v profile
			if err := Unmarshal(data, &v); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("dynamic", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			var v map[string]any
			if err := Unmarshal(data, &v); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkValid(b *testing.B) {
	v := profile{
		Name:    "Ann",
		Tags:    []string{"a", "b", "c", "d"},
		Address: address{Street: "Main 1", City: "Riga", Zip: 1010},
		Joined:  time.Now(),
	}

	b.Run("check", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if err := Valid(v); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("marshal", func(b *testing.B) {
		b.ReportAllocs()

		for b.Loop() {
			if _, err := json.Marshal(v); err != nil {
				b.Fatal(err)
			}
		}
	})
}
