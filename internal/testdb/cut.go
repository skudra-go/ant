package testdb

import (
	"bytes"
	"database/sql"
	"io"
	"net"
	"net/url"
	"testing"
	"unicode/utf16"

	mysqldriver "github.com/go-sql-driver/mysql"
)

// CutMarker is what a statement holds, in a comment, to lose its connection on a
// pool of Cut.
const CutMarker = "cut_here"

// Cut opens a pool, with the driver registered under the given name, whose
// connections go through a proxy that hangs up when it sees a statement with
// CutMarker in it: the server never answers, as when it goes away. With reset the
// connection ends in an error rather than a plain end of the stream, the two ways
// one is lost. SQLite has no connection to lose.
func (target Target) Cut(t *testing.T, driver string, reset bool) *sql.DB {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { listener.Close() })

	dsn, server := target.DSN, ""

	switch target.Name {
	case "mysql", "mariadb":
		cfg, err := mysqldriver.ParseDSN(dsn)
		if err != nil {
			t.Fatal(err)
		}

		server, cfg.Addr = cfg.Addr, listener.Addr().String()
		dsn = cfg.FormatDSN()
	default:
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}

		server, u.Host = u.Host, listener.Addr().String()
		dsn = u.String()
	}

	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}

			go relay(client.(*net.TCPConn), server, reset)
		}
	}()

	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { db.Close() })

	return db
}

// relay passes what a client and the server say to each other, until the client
// says CutMarker.
func relay(client *net.TCPConn, address string, reset bool) {
	defer client.Close()

	server, err := net.Dial("tcp", address)
	if err != nil {
		return
	}
	defer server.Close()

	go func() {
		io.Copy(client, server)
		client.CloseWrite()
	}()

	// SQL Server's driver sends its SQL as UTF-16.
	var wide []byte

	for _, unit := range utf16.Encode([]rune(CutMarker)) {
		wide = append(wide, byte(unit), byte(unit>>8))
	}

	buf := make([]byte, 64<<10)

	for {
		n, err := client.Read(buf)
		if err != nil {
			return
		}

		if bytes.Contains(buf[:n], []byte(CutMarker)) || bytes.Contains(buf[:n], wide) {
			if reset {
				client.SetLinger(0)
			}

			return
		}

		if _, err := server.Write(buf[:n]); err != nil {
			return
		}
	}
}
