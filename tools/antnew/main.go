// Command antnew starts a Go project on ant, or adds ant to one:
//
//	go run github.com/skudra-go/ant/tools/antnew@latest shop
//
// It asks for what the flags don't say: the module path, the router, the database,
// what checks the input, and which extras to add. The project it writes is a small
// JSON API of users and their posts, with a first migration and tests that pass. It is
// ordinary code, and nothing in it refers to antnew.
//
//	antnew [flags] [folder]
//	antnew -add [flags] [folder]
//
// With -add it writes only the models and the migrations into the module that is
// already in the folder, replaces no file, and prints how to wire them into the
// router the module uses.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	switch err := run(ctx, os.Args[1:], newTerminal(os.Stdin, os.Stdout)); {
	case errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errCanceled):
		// The question says so already.
		os.Exit(130)
	case err != nil:
		fmt.Fprintln(os.Stderr, "antnew:", err)
		os.Exit(1)
	}
}

// options are the flags.
type options struct {
	module, router, db, rules, with, models string

	add, yes, dry, files bool
}

func run(ctx context.Context, args []string, t terminal) error {
	var o options

	flags := flag.NewFlagSet("antnew", flag.ContinueOnError)
	flags.SetOutput(t.out)
	flags.StringVar(&o.module, "module", "", "module path, such as example.com/shop")
	flags.StringVar(&o.router, "router", "", "http, chi, gin, echo or fiber")
	flags.StringVar(&o.db, "db", "", "postgres, mysql, mariadb, sqlite or sqlserver")
	flags.StringVar(&o.rules, "rules", "", "what checks the input: ant or validator")
	flags.StringVar(&o.with, "with", "", "extras, by commas: docker, otel, ci, agents, or none")
	flags.StringVar(&o.models, "models", defaultModels, "folder of the models")
	flags.StringVar(&o.models, "store", defaultModels, "the name -models had up to v0.12.0")
	flags.BoolVar(&o.add, "add", false, "add ant to the module that is in the folder")
	flags.BoolVar(&o.yes, "yes", false, "ask nothing, and take the default of what no flag says")
	flags.BoolVar(&o.dry, "dry-run", false, "list the files, and write nothing")
	flags.BoolVar(&o.files, "files-only", false, "write the files, and don't run go")

	flags.Usage = func() {
		fmt.Fprint(t.out, "usage: antnew [flags] [folder]\n\n")
		flags.PrintDefaults()
	}

	if err := flags.Parse(args); err != nil {
		return err
	}

	if flags.NArg() > 1 {
		return fmt.Errorf("one folder, not %d: flags go before it", flags.NArg())
	}

	t.asks = t.asks && !o.yes

	if o.add {
		return add(ctx, o, folder(flags.Arg(0)), t)
	}

	return start(ctx, o, flags.Arg(0), t)
}

func folder(name string) string {
	if name == "" {
		return "."
	}

	return name
}

// start writes a new project.
func start(ctx context.Context, o options, dir string, t terminal) error {
	// Before the questions, so nobody answers them all to learn that it can't be.
	if dir != "" {
		if err := empty(dir); err != nil {
			return err
		}
	}

	if t.asks {
		fmt.Fprintf(t.out, "\n%s starts a Go project on ant\n\n", t.bold("antnew"))
	}

	if dir == "" && o.module == "" && t.asks {
		var err error
		if dir, err = t.ask("Project folder", "my-app", empty); err != nil {
			return err
		}
	}

	p, err := choose(o, dir, t)
	if err != nil {
		return err
	}

	if dir == "" {
		dir = p.Name()

		if err := empty(dir); err != nil {
			return err
		}
	}

	files, err := render(p, whole(p))
	if err != nil {
		return err
	}

	t.tree(dir, files)

	if o.dry {
		return nil
	}

	if err := write(dir, files); err != nil {
		return err
	}

	if !o.files {
		if err := settle(ctx, dir, p, t); err != nil {
			return err
		}
	}

	t.next(dir, p, o.files)

	return nil
}

// choose takes each choice from its flag, or asks for it.
func choose(o options, dir string, t terminal) (Project, error) {
	p := Project{
		Module: o.module,
		Router: o.router,
		Rules:  o.rules,
		Models: o.models,
	}

	if err := p.checkModels(); err != nil {
		return p, err
	}

	var err error

	if p.Module == "" {
		suggested := ""

		if dir != "" {
			if full, err := filepath.Abs(dir); err == nil {
				suggested = "example.com/" + strings.ToLower(filepath.Base(full))
			}
		}

		if p.Module, err = t.ask("Module path", suggested, checkModule); err != nil {
			return p, err
		}
	}

	if err := checkModule(p.Module); err != nil {
		return p, err
	}

	if p.Router == "" {
		if p.Router, err = t.choose("Router", routers); err != nil {
			return p, err
		}
	}

	if o.db == "" {
		if o.db, err = t.choose("Database", databaseChoices()); err != nil {
			return p, err
		}
	}

	if p.Rules == "" {
		if p.Rules, err = t.choose("What checks the input", rules); err != nil {
			return p, err
		}
	}

	if p.DB, err = find(o.db); err != nil {
		return p, err
	}

	extra, err := chooseExtras(o.with, p.DB, t)
	if err != nil {
		return p, err
	}

	p.Docker = slices.Contains(extra, "docker")
	p.OTel = slices.Contains(extra, "otel")
	p.CI = slices.Contains(extra, "ci")
	p.Agents = slices.Contains(extra, "agents")

	err = errors.Join(pick("router", p.Router, routers), pick("rules", p.Rules, rules))

	// The workflow starts the database from docker-compose.yml.
	if err == nil && p.CI && !p.DB.File && !p.Docker {
		err = fmt.Errorf("ci needs docker too, to start %s for the tests", p.DB.Title)
	}

	return p, err
}

// chooseExtras returns the extras in with, or asks. The default for a database with
// a server is docker, which starts it.
func chooseExtras(with string, db Database, t terminal) ([]string, error) {
	var fallback []string

	if !db.File {
		fallback = []string{"docker"}
	}

	switch with {
	case "none":
		return nil, nil
	case "":
		return t.chooseMany("Extras", extras, fallback)
	}

	names := strings.Split(with, ",")

	for i, name := range names {
		names[i] = strings.TrimSpace(name)

		if err := pick("extra", names[i], extras); err != nil {
			return nil, err
		}
	}

	return names, nil
}

// empty checks that a new project can go in dir. A .git folder may be there.
func empty(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	for _, entry := range entries {
		if entry.Name() != ".git" {
			return fmt.Errorf(
				"%s isn't empty: name a new folder, or use -add for a module that is there",
				dir,
			)
		}
	}

	return err
}

// settle makes go.mod, fetches the modules, and writes the first migration.
func settle(ctx context.Context, dir string, p Project, t terminal) error {
	for _, args := range [][]string{
		{"mod", "init", p.Module},
		{"mod", "tidy"},
		{"run", "./cmd/migrate", "diff", "init"},
	} {
		if err := goRun(ctx, dir, t, args...); err != nil {
			return err
		}
	}

	return os.Remove(filepath.Join(dir, "migrations", "versions", ".gitkeep"))
}

// goRun runs the go command in dir, and shows what it says only if it fails.
func goRun(ctx context.Context, dir string, t terminal, args ...string) error {
	command := "go " + strings.Join(args, " ")

	return t.step(command, func() error {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir

		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("the files are in %s, but %s failed: %w\n%s", dir, command, err, out)
		}

		return nil
	})
}
