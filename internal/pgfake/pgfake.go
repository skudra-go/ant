// Package pgfake is a PostgreSQL server that answers from memory, over the real
// protocol, so that a test or a benchmark can run pgx with no database.
package pgfake

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
)

// Result is the answer to one statement. Err, if set, comes after the rows. A
// value is given to pgx to encode as its column's type, a string standing for the
// text of any type.
type Result struct {
	Columns []Column
	Params  []uint32
	Rows    [][]any
	Err     *pgproto3.ErrorResponse

	mu    sync.Mutex
	wires map[string][]byte // the rows as sent, by their formats
}

// Column is a result column.
type Column struct {
	Name string
	OID  uint32
}

// Server answers statements with Answer. Any it returns nil for has no rows.
type Server struct {
	Answer func(query string) *Result

	mu  sync.Mutex
	log []string
	all []net.Conn
}

// Open returns a pool on s, closed when the test ends.
func (s *Server) Open(t testing.TB, configure ...func(*pgx.ConnConfig)) *sql.DB {
	t.Helper()

	config, err := pgx.ParseConfig("postgres://fake:fake@127.0.0.1:1/fake?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}

			s.mu.Lock()
			s.all = append(s.all, conn)
			s.mu.Unlock()

			go s.serve(conn)
		}
	}()

	config.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dialer net.Dialer

		return dialer.DialContext(ctx, "tcp", listener.Addr().String())
	}

	for _, f := range configure {
		f(config)
	}

	pool := stdlib.OpenDB(*config)

	t.Cleanup(func() {
		pool.Close()
		listener.Close()
		s.Drop()
	})

	return pool
}

// Drop closes every connection from the server's side.
func (s *Server) Drop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, conn := range s.all {
		conn.Close()
	}

	s.all = nil
}

// Log returns the statements run so far, and forgets them.
func (s *Server) Log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	log := s.log
	s.log = nil

	return log
}

type session struct {
	server     *Server
	out        *pgproto3.Backend
	conn       net.Conn
	types      *pgtype.Map
	status     byte
	statements map[string]string
	query      string
	formats    []int16
	failed     bool
}

func (s *Server) serve(conn net.Conn) {
	defer conn.Close()

	c := &session{
		server:     s,
		out:        pgproto3.NewBackend(conn, conn),
		conn:       conn,
		types:      pgtype.NewMap(),
		status:     'I',
		statements: map[string]string{},
	}

	if _, err := c.out.ReceiveStartupMessage(); err != nil {
		return
	}

	c.out.Send(&pgproto3.AuthenticationOk{})

	for name, value := range map[string]string{
		"client_encoding":             "UTF8",
		"standard_conforming_strings": "on",
	} {
		c.out.Send(&pgproto3.ParameterStatus{Name: name, Value: value})
	}

	c.out.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
	c.ready()

	for {
		message, err := c.out.Receive()
		if err != nil || !c.handle(message) {
			return
		}
	}
}

func (c *session) ready() {
	c.failed = false
	c.out.Send(&pgproto3.ReadyForQuery{TxStatus: c.status})
	_ = c.out.Flush()
}

func (c *session) answer(query string) *Result {
	if r := c.server.Answer(query); r != nil {
		return r
	}

	return &Result{}
}

func (c *session) handle(message pgproto3.FrontendMessage) bool {
	switch m := message.(type) {
	case *pgproto3.Terminate:
		return false
	case *pgproto3.Sync:
		c.ready()

		return true
	case *pgproto3.Query:
		c.query, c.formats = m.String, nil

		if strings.TrimSpace(strings.TrimPrefix(m.String, "--")) != "ping" {
			r := c.answer(m.String)
			if r.Columns != nil {
				c.out.Send(r.description(nil))
			}

			c.execute()
		} else {
			c.out.Send(&pgproto3.EmptyQueryResponse{})
		}

		c.ready()

		return true
	}

	if c.failed {
		return true
	}

	switch m := message.(type) {
	case *pgproto3.Parse:
		c.statements[m.Name] = strings.Clone(m.Query)
		c.out.Send(&pgproto3.ParseComplete{})
	case *pgproto3.Describe:
		query := c.query

		if m.ObjectType == 'S' {
			query = c.statements[m.Name]
			r := c.answer(query)

			params := r.Params
			if params == nil {
				params = slices.Repeat([]uint32{pgtype.Int8OID}, parameters(query))
			}

			c.out.Send(&pgproto3.ParameterDescription{ParameterOIDs: params})
		}

		if r := c.answer(query); r.Columns != nil {
			c.out.Send(r.description(c.formats))
		} else {
			c.out.Send(&pgproto3.NoData{})
		}
	case *pgproto3.Bind:
		c.query = c.statements[m.PreparedStatement]
		c.formats = append(c.formats[:0], m.ResultFormatCodes...)
		c.out.Send(&pgproto3.BindComplete{})
	case *pgproto3.Execute:
		c.execute()
	case *pgproto3.Close:
		c.out.Send(&pgproto3.CloseComplete{})
	}

	return true
}

// parameters returns the highest $n in query.
func parameters(query string) int {
	n := 0

	for strings.Contains(query, "$"+strconv.Itoa(n+1)) {
		n++
	}

	return n
}

func (c *session) execute() {
	c.server.mu.Lock()
	c.server.log = append(c.server.log, c.query)
	c.server.mu.Unlock()

	verb, _, _ := strings.Cut(strings.ToLower(c.query), " ")

	switch strings.TrimSuffix(verb, ";") {
	case "begin":
		c.status = 'T'
	case "commit":
		c.status = 'I'
	case "rollback":
		if !strings.Contains(strings.ToLower(c.query), " to ") {
			c.status = 'I'
		}
	}

	r := c.answer(c.query)

	wire, err := r.wire(c.types, c.formats)
	if err != nil {
		c.fail(&pgproto3.ErrorResponse{
			Severity: "ERROR",
			Code:     "XX000",
			Message:  err.Error(),
		})

		return
	}

	// The rows were encoded once, so sending them costs a benchmark nothing.
	_ = c.out.Flush()

	if _, err := c.conn.Write(wire); err != nil && !errors.Is(err, io.EOF) {
		return
	}

	if r.Err != nil {
		c.fail(r.Err)

		return
	}

	c.out.Send(&pgproto3.CommandComplete{
		CommandTag: []byte("SELECT " + strconv.Itoa(len(r.Rows))),
	})
}

func (c *session) fail(err *pgproto3.ErrorResponse) {
	c.failed = true

	if c.status == 'T' {
		c.status = 'E'
	}

	c.out.Send(err)
}

func format(formats []int16, i int) int16 {
	switch {
	case len(formats) == 1:
		return formats[0]
	case i < len(formats):
		return formats[i]
	}

	return pgtype.TextFormatCode
}

func (r *Result) description(formats []int16) *pgproto3.RowDescription {
	d := &pgproto3.RowDescription{}

	for i, c := range r.Columns {
		d.Fields = append(d.Fields, pgproto3.FieldDescription{
			Name:         []byte(c.Name),
			DataTypeOID:  c.OID,
			DataTypeSize: -1,
			TypeModifier: -1,
			Format:       format(formats, i),
		})
	}

	return d
}

func (r *Result) wire(types *pgtype.Map, formats []int16) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := make([]byte, 0, 32)

	for _, f := range formats {
		key = append(key, byte(f))
	}

	if wire, ok := r.wires[string(key)]; ok {
		return wire, nil
	}

	wire := []byte{}

	for _, row := range r.Rows {
		message := pgproto3.DataRow{}

		for i, value := range row {
			if value == nil {
				message.Values = append(message.Values, nil)

				continue
			}

			encoded, err := types.Encode(
				r.Columns[i].OID,
				format(formats, i),
				value,
				[]byte{},
			)
			if err != nil {
				return nil, err
			}

			message.Values = append(message.Values, encoded)
		}

		var err error

		if wire, err = message.Encode(wire); err != nil {
			return nil, err
		}
	}

	if r.wires == nil {
		r.wires = map[string][]byte{}
	}

	r.wires[string(key)] = wire

	return wire, nil
}
