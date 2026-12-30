package ant

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/internal/exec"
)

// txSetting is a database setting that every transaction gets.
type txSetting struct {
	name  string
	value func(context.Context) (string, error)
}

// WithTxSetting gives every transaction a PostgreSQL setting whose value comes from
// the context, which is what row-level security needs to tell whose rows a request may
// see:
//
//	db, err := ant.Open[AppDB](ctx, postgres.Dialect, dsn,
//		ant.WithTxSetting("app.tenant_id", func(ctx context.Context) (string, error) {
//			tenant, ok := tenantFrom(ctx)
//			if !ok {
//				return "", errors.New("no tenant in the context")
//			}
//
//			return strconv.FormatInt(tenant, 10), nil
//		}),
//	)
//
// with, in a migration:
//
//	ALTER TABLE docs ENABLE ROW LEVEL SECURITY;
//	ALTER TABLE docs FORCE ROW LEVEL SECURITY;
//	CREATE POLICY tenant ON docs
//		USING (tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::bigint);
//
// PostgreSQL then hides other tenants' rows from every statement, raw SQL and
// Unfiltered queries too, where a Filter works only on the queries ant writes. It does
// not hold back a superuser or a role with BYPASSRLS, so the application must connect
// as another role. FORCE holds back the owner of the table as well.
//
// The setting ends with the transaction, so a connection never takes it back to the
// pool. A statement outside a transaction gets one of its own, which takes four round
// trips in place of one: BEGIN, the setting, the statement and COMMIT. Run what belongs
// together in a Tx, which sets it once. Interceptors do not see these. A statement that
// PostgreSQL refuses in a transaction, such as VACUUM, needs the pool, from DB.
//
// Value is called with the context a transaction begins with, and other contexts of
// its statements do not change the setting. An error stops the statement before it is
// sent. The setting is also made in a transaction from UseTx or UseExecutor, before the
// first statement ant runs there. A migration and pgxext's own connections run without it.
//
// Given again for the same name, as to a Session, the last value holds. Other databases
// have no such setting: Open returns ErrUnsupported.
func WithTxSetting(name string, value func(ctx context.Context) (string, error)) Option {
	return func(s *settings) {
		// A new list, as a session's options must not reach the context it is of.
		list := slices.DeleteFunc(
			slices.Clone(s.txSettings),
			func(o txSetting) bool { return o.name == name },
		)

		s.txSettings = append(list, txSetting{name, value})
	}
}

// checkTxSettings returns why the settings can't be made, or nil. Open and Wrap return
// it, and a session, which has no error to return, gives it for each statement.
func (s *settings) checkTxSettings() error {
	if len(s.txSettings) == 0 {
		return nil
	}

	if dialect.SyntaxOf(s.dialect).TxSetting == "" {
		return fmt.Errorf("%w: WithTxSetting on %s", ErrUnsupported, s.dialect.Name())
	}

	for _, o := range s.txSettings {
		// PostgreSQL takes a name with no dot for one of its own.
		if o.value == nil || o.name == "" {
			return fmt.Errorf("ant: WithTxSetting(%q) needs a name and a function", o.name)
		}
	}

	return nil
}

// keepsTx reports whether s, a copy of parent that options changed, has its transaction
// settings. WithTxSetting always makes a new list.
func (s *settings) keepsTx(parent *settings) bool {
	n := len(s.txSettings)

	return n == len(parent.txSettings) && (n == 0 || &s.txSettings[0] == &parent.txSettings[0])
}

// setTx returns what makes the settings, or nil if there are none.
func (s *settings) setTx() exec.Setting {
	if len(s.txSettings) == 0 {
		return nil
	}

	if err := s.checkTxSettings(); err != nil {
		return func(context.Context, exec.Executor) error { return err }
	}

	d, list := s.dialect, s.txSettings
	calls := make([]string, len(list))

	for i := range list {
		call := dialect.SyntaxOf(d).TxSetting

		for n := range 2 {
			call = strings.Replace(call, "?", d.Placeholder(2*i+n+1), 1)
		}

		calls[i] = call
	}

	query := "SELECT " + strings.Join(calls, ", ")

	return func(ctx context.Context, to exec.Executor) error {
		args := make([]any, 0, 2*len(list))

		for _, o := range list {
			value, err := o.value(ctx)
			if err != nil {
				return fmt.Errorf("ant: the value of %s: %w", o.name, err)
			}

			args = append(args, o.name, value)
		}

		if _, err := to.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("ant: set %s: %w", strings.Join(s.settingNames(), ", "), err)
		}

		return nil
	}
}

func (s *settings) settingNames() []string {
	out := make([]string, len(s.txSettings))

	for i, o := range s.txSettings {
		out[i] = o.name
	}

	return out
}

// onPool returns the executor of statements on a pool, outside transactions.
func (s *settings) onPool(pool *sql.DB) exec.Executor {
	if set := s.setTx(); set != nil {
		return exec.SettingDB(pool, set)
	}

	return exec.DB(pool)
}

// onConn is onPool for one connection.
func (s *settings) onConn(conn *sql.Conn) exec.Executor {
	if set := s.setTx(); set != nil {
		return exec.SettingConn(conn, set)
	}

	return exec.Conn(conn)
}
