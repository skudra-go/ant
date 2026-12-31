package migrate

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/skudra-go/ant"
	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/schema"
)

const usage = `Keep the database in step with your models.

Writing migrations (no database needed):
  diff <name>            write a migration for what changed in the models
    --empty                write an empty migration to fill by hand
    --rename a.b=c         treat a change as a rename, repeatable: users.name=title,
                           or an enum value: status.banned=blocked
    --dry-run              print the SQL and write nothing
  check                  fail if the models have changes with no migration, for CI
  snapshot               accept the models as they are, with no migration
  adopt <dump.sql>       start from an existing schema: the dump becomes the first migration
  squash <name>          replace all migrations with one baseline
    --keep                 join the old files, instead of writing from the models
  schema-dump            print the whole schema as SQL
    --snapshot             use the snapshot, instead of the models
  inspect [table]        list the tables and columns the models describe
  script                 print all migrations as one idempotent SQL file, stopping
                           before a Go migration, which only up can run
    --plain                no guards or history, for use with other tools
    --from <version>       leave out the migrations before this version, as applied

Running them (needs a database):
  up                     apply pending migrations, then changed repeatable ones
    --to <version>         stop after this version, which must exist
    --dry-run              print what would run, and change nothing
    --lock-timeout <time>  how long a statement waits for a lock, such as 30s, and
                           0 for no limit (then $ANT_LOCK_TIMEOUT, then
                           Config.LockTimeout, then 5s in a transaction)
  status                 list every migration and whether it has run
    --check                fail if any is waiting, or up would refuse to run
  drift                  compare the live database with the migrations, and the
                           views that view models read
    --sql                  also print SQL that would close the gap
  db-show                summarize the live database
  baseline [version]     record migrations as applied without running them, through
                           version; with none, only if one is left to record
  repair                 accept changed files, clear failed runs, forget missing files
  seed [name...]         run data seeders
  reset                  delete everything in the database and apply all migrations
    --confirm <database>   skip the prompt, by naming the database
    --seed                 run seeders afterwards
    --lock-timeout <time>  as for up

Flags for commands that need a database:
  --dsn <dsn>            connection string (then $DATABASE_URL, then Config.DSN)

The program does not read .env, so load it in your code or export DATABASE_URL.
`

// Main is the CLI. Call it from a main function in your module, and run that with
// go run ./cmd/migrate, or build it for deployment. It exits with status 1 on
// failure. The application imports the database driver as usual. In a terminal
// it colors the states status lists, errors and warnings, unless NO_COLOR is set.
func Main[DB any](d dialect.Dialect, config ...Config) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := Run[DB](ctx, d, os.Args[1:], config...)

	stop()

	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Print(usage)
	case err != nil:
		fmt.Fprintln(os.Stderr, colors(os.Stderr).paint(red, "Error:"), err)
		os.Exit(1)
	}
}

// Run is Main without the exit, for embedding the commands in a larger program.
func Run[DB any](ctx context.Context, d dialect.Dialect, args []string, config ...Config) error {
	c := single(config)
	if c.Out == nil {
		c.Out = os.Stdout
	}

	ddl, err := ant.MigrationsOf(d, c.Options...)
	if err != nil {
		return err
	}

	c = c.resolve(ddl.Name)

	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		return flag.ErrHelp
	}

	source, err := c.source()
	if err != nil {
		return err
	}

	t := &tool{
		d:          ddl,
		config:     c,
		source:     source,
		registered: registeredMigrations[DB](),
		models:     func() (*schema.Schema, error) { return ant.SchemaOf[DB](d, c.Options...) },
		ask:        terminalQuestions(os.Stdin, c.Out),
		colors:     colors(c.Out),
	}

	command, rest := args[0], args[1:]
	flags := newFlags(command)

	var (
		renames            repeated
		dsn, to, from      string
		confirmName        string
		empty, dry, keep   bool
		plain, showSQL     bool
		fromSnapshot, seed bool
		checkStatus        bool
		lockTimeout        string
	)
	flags.StringVar(&dsn, "dsn", "", "")

	switch command {
	case "diff":
		flags.BoolVar(&empty, "empty", false, "")
		flags.BoolVar(&dry, "dry-run", false, "")
		flags.Var(&renames, "rename", "")
	case "up":
		flags.StringVar(&to, "to", "", "")
		flags.BoolVar(&dry, "dry-run", false, "")
		flags.StringVar(&lockTimeout, "lock-timeout", "", "")
	case "status":
		flags.BoolVar(&checkStatus, "check", false, "")
	case "drift":
		flags.BoolVar(&showSQL, "sql", false, "")
	case "squash":
		flags.BoolVar(&keep, "keep", false, "")
	case "script":
		flags.BoolVar(&plain, "plain", false, "")
		flags.StringVar(&from, "from", "", "")
	case "schema-dump":
		flags.BoolVar(&fromSnapshot, "snapshot", false, "")
	case "reset":
		flags.StringVar(&confirmName, "confirm", "", "")
		flags.BoolVar(&seed, "seed", false, "")
		flags.StringVar(&lockTimeout, "lock-timeout", "", "")
	}

	positional, err := parseFlags(flags, rest)
	if err != nil {
		return err
	}

	switch command {
	case "up":
		if len(positional) > 0 {
			return fmt.Errorf(
				"up takes no arguments; use --to %s to stop at a version",
				positional[0],
			)
		}
	case "check", "snapshot", "schema-dump", "script",
		"status", "drift", "repair", "reset", "db-show":
		if len(positional) > 0 {
			return fmt.Errorf(
				"%s takes no arguments, and got: %s",
				command,
				strings.Join(positional, " "),
			)
		}
	}

	name := ""

	if len(positional) > 0 {
		name = positional[0]
	}

	if len(positional) > 1 && command != "seed" {
		return fmt.Errorf("%s takes one name, and got: %s", command, strings.Join(positional, " "))
	}

	// A folder is found from the working directory, so the commands that
	// compare or write migrations say which they read. SQL meant for a pipe
	// stays alone.
	if command == "check" || command == "status" || command == "diff" && !dry {
		fmt.Fprintln(c.Out, "Migrations:", c.describe(source))
	}

	switch command {
	case "diff":
		if name == "" {
			return errors.New("diff needs a name, such as: diff add_bio")
		}

		return t.diff(ctx, name, renames, empty, dry)
	case "check":
		return t.check(ctx)
	case "snapshot":
		return t.acceptModels(ctx)
	case "adopt":
		if name == "" {
			return errors.New("adopt needs a schema dump, such as: adopt schema.sql")
		}

		return t.adopt(ctx, name, "baseline")
	case "squash":
		if name == "" {
			name = "baseline"
		}

		return t.squash(ctx, name, keep)
	case "schema-dump":
		text, err := t.dump(ctx, fromSnapshot)
		if err != nil {
			return err
		}

		fmt.Fprint(c.Out, text)

		return nil
	case "inspect":
		return t.inspect(name)
	case "script":
		cat, err := t.catalog(ctx)
		if err != nil {
			return err
		}

		text, err := script(
			ddl,
			history{ddl, c.HistorySchema, c.HistoryTable},
			cat,
			plain,
			from,
			func(warning string) {
				fmt.Fprintln(os.Stderr, colors(os.Stderr).paint(yellow, "Warning:"), warning)
			},
		)
		if err != nil {
			return err
		}

		fmt.Fprint(c.Out, text)

		return nil
	case "up", "status", "drift", "baseline", "repair", "seed", "reset", "db-show":
	default:
		return fmt.Errorf("unknown command %q. Run help for the list", command)
	}

	if command == "up" || command == "reset" {
		if c.LockTimeout, err = readLockTimeout(lockTimeout, c.LockTimeout); err != nil {
			return err
		}
	}

	dsnSource := "--dsn"

	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
		dsnSource = "DATABASE_URL"
	}

	if dsn == "" {
		dsn = c.DSN
		dsnSource = "Config.DSN"
	}

	if dsn == "" {
		if c.Connect == nil {
			return fmt.Errorf("%s needs a database: pass --dsn, or set DATABASE_URL", command)
		}

		dsnSource = "Config.Connect"
	}

	db, err := connect[DB](ctx, d, dsn, c)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer any(db).(interface{ Close() error }).Close()

	e, err := newEngine(db, c)
	if err != nil {
		return err
	}

	e.colors = colors(c.Out)

	targetCommands := []string{"status", "baseline", "repair", "seed"}

	if (command == "up" && !dry) || slices.Contains(targetCommands, command) {
		e.sayDatabaseTarget(ctx, d, dsnSource)
	}

	switch command {
	case "up":
		if err := e.knows(ctx, to); err != nil {
			return err
		}

		if dry {
			return e.preview(ctx, to)
		}

		return e.up(ctx, to)
	case "status":
		return e.printStatus(ctx, checkStatus)
	case "drift":
		target, label, err := t.expected(ctx)
		if err != nil {
			return err
		}

		return e.drift(ctx, target, label, showSQL)
	case "baseline":
		return e.baseline(ctx, name, false)
	case "repair":
		return e.repair(ctx)
	case "seed":
		return e.seed(ctx, positional)
	case "db-show":
		return e.show(ctx)
	}

	target, err := t.models()
	if err != nil {
		return err
	}

	err = e.reset(ctx, target.Schemas, confirmReset(confirmName, os.Stdin, c.Out))
	if err == nil && seed {
		return e.seed(ctx, nil)
	}

	return err
}

// connect opens the context a command runs on, on the pool Config.Connect makes if it
// is set.
func connect[DB any](
	ctx context.Context,
	d dialect.Dialect,
	dsn string,
	c Config,
) (*DB, error) {
	options := append(slices.Clip(c.Options), ant.WithTracking(false))

	if c.Connect == nil {
		return ant.Open[DB](ctx, d, dsn, options...)
	}

	pool, err := c.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}

	if pool == nil {
		return nil, errors.New("ant: Config.Connect returned no pool")
	}

	if err := pool.PingContext(ctx); err != nil {
		return nil, errors.Join(err, pool.Close())
	}

	db, err := ant.Wrap[DB](d, pool, options...)
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}

	return db, nil
}

// sayDatabaseTarget reads the name and address from the same connection. The
// driver already resolves URL and keyword connection strings, including fallbacks.
func (e *engine) sayDatabaseTarget(ctx context.Context, d dialect.Dialect, source string) {
	conn, err := e.pool.Conn(ctx)
	if err != nil {
		e.say("Database: unknown (from %s)", source)

		return
	}
	defer conn.Close()

	name, err := e.d.Runner.Database(ctx, e.d, conn)
	if err != nil {
		e.say("Database: unknown (from %s)", source)

		return
	}

	var address net.Addr

	if target, ok := d.(interface {
		ServerAddress(*sql.Conn) (net.Addr, error)
	}); ok {
		address, _ = target.ServerAddress(conn)
	}

	switch address.(type) {
	case *net.TCPAddr, *net.UnixAddr:
		e.say("Database: %q at %q (from %s)", name, address.String(), source)
	default:
		e.say("Database: %q (from %s)", name, source)
	}
}

// expected is what the database should hold: the snapshot, since that is what
// migrations produce, or the models if nothing was generated yet. Migrations do
// not create views, so the views always come from the models (#232).
func (t *tool) expected(ctx context.Context) (*schema.Schema, string, error) {
	snapshot, err := t.snapshot(ctx)
	if err != nil {
		return nil, "", err
	}

	target, err := t.models()
	if err != nil {
		return nil, "", err
	}

	if snapshot == nil {
		return target, "the models", nil
	}

	snapshot.Views = target.Views

	return snapshot, "the snapshot", nil
}

// terminalQuestions returns a way to ask a person a question, or nil in CI and
// other places with nobody at the keyboard.
func terminalQuestions(in *os.File, out io.Writer) func(string) bool {
	if !interactive(in) {
		return nil
	}

	reader := bufio.NewReader(in)

	return func(question string) bool {
		fmt.Fprintf(out, "%s [y/N] ", question)

		line, err := reader.ReadString('\n')
		answer := strings.ToLower(strings.TrimSpace(line))

		return err == nil && (answer == "y" || answer == "yes")
	}
}

// interactive reports whether in is a terminal. The null device is a character
// device too, and it is what stdin usually is in CI and containers.
func interactive(in *os.File) bool {
	return terminalFile(in)
}

// The colors the CLI paints with. Each code has two digits, so text/tabwriter,
// which counts the codes as width, sees text painted with one as wide as with
// another.
const (
	red    = "31"
	green  = "32"
	yellow = "33"
	gray   = "90"
	// unpainted is the terminal's own color, for a header that has to be as wide
	// as the painted cells under it.
	unpainted = "39"
)

// palette paints text when it is on. Off, it leaves the text as it is, so output
// that goes to a file or a CI log stays byte for byte the same.
type palette bool

// colors is on for out only when out is an *os.File that is a terminal, NO_COLOR
// is not set and TERM is not dumb. An old Windows console prints the codes as
// text, so there it also has to be a terminal that says what it is.
func colors(out io.Writer) palette {
	f, ok := out.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" || !interactive(f) {
		return false
	}

	return runtime.GOOS != "windows" || os.Getenv("WT_SESSION") != "" ||
		os.Getenv("TERM") != "" || os.Getenv("TERM_PROGRAM") != ""
}

func (p palette) paint(code, text string) string {
	if !p {
		return text
	}

	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// stateColor is green for a migration that ran, yellow for one that waits to run,
// red for one a person has to look at, and gray for the rest.
func stateColor(s State) string {
	switch s {
	case Done:
		return green
	case Pending, Late, Outdated, Absorbed:
		return yellow
	case Failed, Changed, Missing:
		return red
	}

	return gray
}

// confirmReset asks for the database's name, which is hard to type by accident,
// and proves the operator knows which database this is.
func confirmReset(given string, in *os.File, out io.Writer) func(string) error {
	return func(database string) error {
		if given == database {
			return nil
		}

		if given != "" {
			return fmt.Errorf("%w: the database is %s, not %s", ErrUnconfirmed, database, given)
		}

		if !interactive(in) {
			return fmt.Errorf("%w: pass --confirm %s", ErrUnconfirmed, database)
		}

		question := "This deletes everything in database " + database + ". Type its name to continue:"
		fmt.Fprint(out, colors(out).paint(red, question), " ")

		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}

		if strings.TrimSpace(line) != database {
			return fmt.Errorf("%w: names do not match", ErrUnconfirmed)
		}

		return nil
	}
}

// preview prints what up would do.
// knows refuses an up --to version that no migration has. Compared with each
// version instead, a typo such as v2 sorted after every numbered one, so every
// migration ran (#185). A version matches without its leading zeros, as it does
// when compared.
func (e *engine) knows(ctx context.Context, to string) error {
	if to == "" {
		return nil
	}

	c, err := e.catalog(ctx)
	if err != nil {
		return err
	}

	if c.index(to) < 0 {
		return fmt.Errorf("%w: no migration has version %s", ErrBadMigration, to)
	}

	return nil
}

func (e *engine) preview(ctx context.Context, to string) error {
	c, err := e.catalog(ctx)
	if err != nil {
		return err
	}

	rows, err := e.history.read(ctx, e.pool)
	if err != nil {
		return err
	}

	entries := e.entries(c, rows)
	count := 0
	versioned := false

	for _, entry := range entries {
		m := entry.migration
		if m == nil || !c.within(*m, to) || (!runs(entry) && !rerunsAfter(entry, versioned)) {
			continue
		}

		count++
		versioned = versioned || m.Kind == Versioned

		e.say("-- %s", m.ID())

		if m.run != nil {
			e.say("-- A Go migration.\n")

			continue
		}

		e.say("%s\n", strings.TrimSpace(m.body()))
	}

	if count == 0 {
		e.say("Nothing to apply: the database is up to date.")
	}

	return nil
}

// show prints a summary of the live database.
func (e *engine) show(ctx context.Context) error {
	if err := e.d.Need("db show", schema.PartInspector); err != nil {
		return err
	}

	summary, err := e.d.Inspector.Summary(ctx, e.d, e.pool)
	if err != nil {
		return err
	}

	e.say("%s on %s %s, %s", summary.Name, e.d.Name, summary.Version, summary.Size)
	w := tabwriter.NewWriter(e.config.Out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TABLE\tROWS (ESTIMATE)\tSIZE")

	for _, t := range summary.Tables {
		fmt.Fprintf(w, "%s\t%d\t%s\n", t.Name, t.Rows, t.Size)
	}

	if len(summary.MaterializedViews) > 0 {
		fmt.Fprintln(w, "\nMATERIALIZED VIEW\tROWS (ESTIMATE)\tSIZE")

		for _, v := range summary.MaterializedViews {
			fmt.Fprintf(w, "%s\t%d\t%s\n", v.Name, v.Rows, v.Size)
		}
	}

	return w.Flush()
}

// printStatus lists the migrations. With check, it fails if any is waiting or
// up would refuse to run, which a deploy gate needs: status said "changed" and
// still exited 0, and nothing returned ErrPending (#188).
func (e *engine) printStatus(ctx context.Context, check bool) error {
	entries, err := e.status(ctx)
	if err != nil {
		return err
	}

	if len(entries) == 0 {
		e.say("No migrations yet.")

		return nil
	}

	waiting, err := writeStatus(e.config.Out, entries, e.colors)
	if err != nil {
		return err
	}

	rows, err := e.history.read(ctx, e.pool)
	if err != nil {
		return err
	}

	var problems []error

	// "Apply with: up" on a database that has the baseline's tables already was
	// how its rows were lost (#469).
	unrecorded := e.unrecorded(ctx, e.pool, entries, rows)

	foreign, err := e.foreign(ctx, e.pool, entries)
	if err != nil {
		return err
	}

	switch {
	case foreign:
		e.say("\n%s", foreignAdvice)
	case errors.Is(unrecorded, ErrNotBaselined):
		e.say("\n%s", strings.TrimPrefix(unrecorded.Error(), "ant: "))

		problems = append(problems, unrecorded)
	case unrecorded != nil:
		return unrecorded
	case waiting > 0:
		e.say("\n%d waiting. Apply with: up", waiting)
	}

	if !check {
		return nil
	}

	if waiting > 0 {
		problems = append(problems, fmt.Errorf("%w: %d waiting", ErrPending, waiting))
	}

	return errors.Join(append(problems, e.validate(ctx, e.pool, entries, rows))...)
}

// writeStatus lays out the table of entries and returns how many wait to run.
// text/tabwriter counts color codes as width, so every state, and the header
// above them, is painted with a code of the same length (#750).
func writeStatus(out io.Writer, entries []Entry, p palette) (int, error) {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "MIGRATION\t%s\tAPPLIED\n", p.paint(unpainted, "STATE"))

	waiting := 0

	for _, entry := range entries {
		when := ""

		if !entry.AppliedAt.IsZero() {
			when = entry.AppliedAt.UTC().Format("2006-01-02 15:04:05 UTC")
		}

		state := p.paint(stateColor(entry.State), string(entry.State))
		fmt.Fprintf(w, "%s\t%s\t%s\n", entry.ID, state, when)

		if slices.Contains([]State{Pending, Late, Outdated, Absorbed}, entry.State) {
			waiting++
		}
	}

	return waiting, w.Flush()
}

type repeated []string

func (r *repeated) String() string { return strings.Join(*r, ",") }

func (r *repeated) Set(value string) error {
	*r = append(*r, value)

	return nil
}

func newFlags(command string) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)

	return flags
}

// parseFlags lets flags and names come in any order, as in diff add_bio --empty.
func parseFlags(flags *flag.FlagSet, args []string) ([]string, error) {
	var positional []string

	for {
		if err := flags.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}

			return nil, fmt.Errorf("%s: %w", flags.Name(), err)
		}

		if flags.NArg() == 0 {
			return positional, nil
		}

		positional = append(positional, flags.Arg(0))
		args = flags.Args()[1:]
	}
}
