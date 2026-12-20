package ids

import (
	"bytes"
	"encoding/hex"
	"regexp"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestUUID(t *testing.T) {
	shape := regexp.MustCompile(
		`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`,
	)

	previous := UUID()
	if !shape.MatchString(previous) {
		t.Fatalf("bad UUID %s", previous)
	}

	for i := 1; i <= 1000; i++ {
		next := UUID()
		if next <= previous {
			t.Fatalf("UUID %d, %s, does not sort after %s", i, next, previous)
		}

		previous = next
	}
}

// key stands for any named 16-byte type, such as uuid.UUID.
type key [16]byte

func TestUUIDv7(t *testing.T) {
	var previous key

	for i := range 1000 {
		id := UUIDv7[key]()

		if version := id[6] >> 4; version != 7 {
			t.Fatalf("%x has version %d, want 7", id, version)
		}

		if variant := id[8] >> 6; variant != 0b10 {
			t.Fatalf("%x has variant bits %02b, want 10", id, variant)
		}

		if i > 0 && bytes.Compare(id[:], previous[:]) <= 0 {
			t.Fatalf("UUID %d, %x, does not sort after %x", i, id, previous)
		}

		previous = id
	}
}

// waitForClock lets the package clock's embedded millisecond catch up with the
// wall clock after a burst of nextTime calls advanced the packed counter past
// the current millisecond. The layout tests assert the embedded timestamp lies
// between two wall-clock reads, so a clock left ahead makes them fail when
// shuffled after the concurrent burst.
func waitForClock(t *testing.T) {
	t.Helper()

	timeMu.Lock()
	ahead := lastTime >> 12
	timeMu.Unlock()

	for time.Now().UnixMilli() <= ahead {
		time.Sleep(time.Millisecond)
	}
}

// A plain array is a 16-byte type too, and the text form is the same value: its
// timestamp is the one UUIDv7 writes.
func TestUUIDv7AndUUIDShareALayout(t *testing.T) {
	waitForClock(t)

	before := time.Now().UnixMilli()
	binary := UUIDv7[[16]byte]()
	text := UUID()
	after := time.Now().UnixMilli()

	stamp := func(b []byte) int64 {
		var ms int64

		for _, c := range b {
			ms = ms<<8 | int64(c)
		}

		return ms
	}

	if ms := stamp(binary[:6]); ms < before || ms > after {
		t.Fatalf("UUIDv7 carries time %d, outside %d..%d", ms, before, after)
	}

	head, err := hex.DecodeString(text[0:8] + text[9:13])
	if err != nil {
		t.Fatal(err)
	}

	if ms := stamp(head); ms < before || ms > after {
		t.Fatalf("UUID carries time %d, outside %d..%d", ms, before, after)
	}
}

func TestULID(t *testing.T) {
	previous := ULID()
	if len(previous) != 26 {
		t.Fatalf("bad ULID %s", previous)
	}

	for i := 1; i <= 1000; i++ {
		next := ULID()
		if next <= previous {
			t.Fatalf("ULID %d, %s, does not sort after %s", i, next, previous)
		}

		previous = next
	}
}

func TestNextTimeConcurrent(t *testing.T) {
	const (
		workers   = 8
		perWorker = 1000
	)

	times := make(chan int64, workers*perWorker)

	var wg sync.WaitGroup

	for range workers {
		wg.Go(func() {
			for range perWorker {
				ms, sequence := nextTime()
				times <- ms<<12 | sequence
			}
		})
	}

	wg.Wait()
	close(times)

	seen := map[int64]bool{}

	for value := range times {
		if seen[value] {
			t.Fatalf("time and sequence %d came out twice", value)
		}

		seen[value] = true
	}

	// The burst can leave lastTime a few milliseconds ahead of the wall
	// clock; wait for it to catch up so a layout test shuffled after this
	// one does not read the advanced timestamp outside its wall window.
	waitForClock(t)
}

func TestSnowflake(t *testing.T) {
	if _, err := NewSnowflake(1024); err == nil {
		t.Fatal("node out of range was accepted")
	}

	s, err := NewSnowflake(7)
	if err != nil {
		t.Fatal(err)
	}

	keys := make([]int64, 10000)
	seen := map[int64]bool{}

	for i := range keys {
		keys[i] = s.Next()

		if seen[keys[i]] {
			t.Fatalf("duplicate key %d", keys[i])
		}

		seen[keys[i]] = true

		if keys[i]>>12&1023 != 7 {
			t.Fatalf("key %d lost its node", keys[i])
		}
	}

	if !sort.SliceIsSorted(keys, func(i, j int) bool { return keys[i] < keys[j] }) {
		t.Fatal("keys do not sort in order")
	}
}
