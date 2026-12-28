package main

import (
	"bufio"
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// typed is a terminal where someone types answers.
func typed(answers string) (terminal, *bytes.Buffer) {
	var out bytes.Buffer

	return terminal{
		in:    bufio.NewReader(strings.NewReader(answers)),
		out:   &out,
		asks:  true,
		marks: asciiMarks,
	}, &out
}

// quiet is a terminal with nobody at it.
func quiet() (terminal, *bytes.Buffer) {
	t, out := typed("")
	t.asks = false

	return t, out
}

// projects yields every combination of the choices.
func projects(yield func(Project) bool) {
	for _, router := range routers {
		for _, db := range databases {
			for _, rule := range rules {
				for extra := range 1 << len(extras) {
					p := Project{
						Module: "example.com/shop/v2",
						Router: router.name,
						DB:     db,
						Rules:  rule.name,
						Models: "internal/data",
						Docker: extra&1 != 0,
						OTel:   extra&2 != 0,
						CI:     extra&4 != 0,
						Agents: extra&8 != 0,
					}

					if !yield(p) {
						return
					}
				}
			}
		}
	}
}

// Every combination renders, and its Go files parse: render formats them.
func TestEveryCombinationRenders(t *testing.T) {
	for p := range projects {
		what := fmt.Sprintf(
			"%s %s %s %v",
			p.Router,
			p.DB.Name,
			p.Rules,
			[]bool{p.Docker, p.OTel, p.CI, p.Agents},
		)

		files, err := render(p, whole(p))
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}

		for name, text := range files {
			if strings.Contains(string(text), "<no value>") ||
				bytes.Contains(text, []byte("\n\n\n")) {
				t.Fatalf("%s: %s has a gap in it:\n%s", what, name, text)
			}

			if len(text) > 0 && !bytes.HasSuffix(text, []byte("\n")) {
				t.Fatalf("%s: %s doesn't end its last line", what, name)
			}
		}
	}
}

func TestAnswers(t *testing.T) {
	for _, tt := range []struct {
		name, answers string
		want          Project
	}{
		{
			"numbers and names",
			"example.com/a\n3\nmysql\n2\n1, agents\n",
			Project{
				Router: "gin",
				Rules:  "validator",
				DB:     Database{Name: "mysql"},
				Docker: true,
				Agents: true,
			},
		},
		{
			"defaults",
			"example.com/a\n\n\n\n\n",
			Project{
				Router: "http",
				Rules:  "ant",
				DB:     Database{Name: "postgres"},
				Docker: true,
			},
		},
		{
			"a wrong answer is asked again",
			"example.com/a\nrails\n9\nFIBER\n4\n\nall the things\nnone\n",
			Project{Router: "fiber", Rules: "ant", DB: Database{Name: "sqlite"}},
		},
		{
			"every extra",
			"example.com/a\n\n\n\nall\n",
			Project{
				Router: "http",
				Rules:  "ant",
				DB:     Database{Name: "postgres"},
				Docker: true,
				OTel:   true,
				CI:     true,
				Agents: true,
			},
		},
		{
			"input that ends",
			"example.com/a\n2",
			Project{
				Router: "chi",
				Rules:  "ant",
				DB:     Database{Name: "postgres"},
				Docker: true,
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			term, out := typed(tt.answers)

			p, err := choose(options{models: "models"}, "", term)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}

			got := Project{
				Router: p.Router,
				Rules:  p.Rules,
				DB:     Database{Name: p.DB.Name},
				Docker: p.Docker,
				OTel:   p.OTel,
				CI:     p.CI,
				Agents: p.Agents,
			}

			if fmt.Sprint(got) != fmt.Sprint(tt.want) || p.Module != "example.com/a" {
				t.Fatalf("got %+v, want %+v\n%s", got, tt.want, out)
			}
		})
	}
}

// A choice that can't be is an error that says what can.
func TestRefusals(t *testing.T) {
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct{ args, want string }{
		{"-yes", "name the module"},
		{"-yes -module https://x.y/z", "is no module path"},
		{"-yes -module a.b/c -router rails", "pick http, chi, gin, echo or fiber"},
		{"-yes -module a.b/c -db oracle", "pick postgres, mysql, mariadb, sqlite or sqlserver"},
		{"-yes -module a.b/c -rules none", "pick ant or validator"},
		{"-yes -module a.b/c -with docker,redis", `no extra "redis"`},
		{"-yes -module a.b/c -with ci", "ci needs docker"},
		{"-yes -module a.b/c -models internal/services", "can't be the models' package"},
		{"-yes -module a.b/c -models ../models", "can't be the models' package"},
		{"-yes -module a.b/c " + full, "isn't empty"},
		{"-yes -module a.b/c one two", "one folder, not 2"},
		{"-add " + full, "has no go.mod"},
		{"-add -module a.b/c", "takes the module from go.mod"},
	} {
		term, _ := quiet()

		err := run(t.Context(), strings.Fields(tt.args), term)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("antnew %s: got %v, want an error with %q", tt.args, err, tt.want)
		}
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	term, out := quiet()

	err := run(t.Context(), []string{"-yes", "-dry-run", "-module", "example.com/shop", dir}, term)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(dir); err == nil {
		t.Fatal("it made the folder")
	}

	if !strings.Contains(out.String(), "+ cmd/server/main.go") {
		t.Fatalf("it doesn't list the files:\n%s", out)
	}
}

// -add finds the router and the database in go.mod, writes only its own files, and
// writes none of them when one is taken.
func TestAdd(t *testing.T) {
	dir := t.TempDir()
	put := func(name, text string) {
		t.Helper()

		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	put("go.mod", `module example.com/old

go 1.27

require (
	github.com/go-chi/chi/v5 v5.5.0 // indirect
	github.com/labstack/echo/v5 v5.5.0
	modernc.org/sqlite v1.64.0
)
`)

	term, out := quiet()
	if err := run(
		t.Context(),
		[]string{"-add", "-files-only", "-models", "db/models", dir},
		term,
	); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"here with Echo", "models.Open(ctx)", "go get github.com/skudra-go/ant@latest modernc.org/sqlite@latest"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the steps don't say %q:\n%s", want, out)
		}
	}

	text, err := os.ReadFile(filepath.Join(dir, "db/models/db.go"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(text), "package models") ||
		!strings.Contains(string(text), "sqlite.Dialect") {
		t.Fatalf("db.go:\n%s", text)
	}

	if err := os.Remove(filepath.Join(dir, "cmd/migrate/main.go")); err != nil {
		t.Fatal(err)
	}

	err = run(t.Context(), []string{"-add", "-files-only", "-models", "db/models", dir}, term)
	if err == nil || !strings.Contains(err.Error(), "db/models/db.go") {
		t.Fatalf("got %v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "cmd/migrate/main.go")); err == nil {
		t.Fatal("it wrote a file though another was taken")
	}
}

func TestName(t *testing.T) {
	for module, want := range map[string]string{
		"shop":                "shop",
		"example.com/shop":    "shop",
		"example.com/shop/v2": "shop",
		"v2":                  "v2",
	} {
		if got := (Project{Module: module}).Name(); got != want {
			t.Errorf("%s is named %s, not %s", module, got, want)
		}
	}
}

// ANTNEW_PROJECTS names databases, and the projects for them are made for real: they
// fetch their modules, start their database, apply the migration, and pass their
// tests. Any router release can break one, so CI runs this each week too.
func TestProjects(t *testing.T) {
	wanted := strings.FieldsFunc(os.Getenv("ANTNEW_PROJECTS"), func(r rune) bool {
		return r == ','
	})

	if len(wanted) == 0 {
		t.Skip("ANTNEW_PROJECTS names no database")
	}

	for _, name := range wanted {
		db, err := find(name)
		if err != nil {
			t.Fatal(err)
		}

		// SQLite needs no server, so it is where every router is tried.
		if !db.File {
			t.Run(name, func(t *testing.T) { build(t, name, "http", "ant", "docker") })

			continue
		}

		for _, router := range routers {
			for rule, with := range map[string]string{"ant": "docker,otel,ci,agents", "validator": "none"} {
				t.Run(strings.Join([]string{name, router.name, rule}, "_"), func(t *testing.T) {
					t.Parallel()
					build(t, name, router.name, rule, with)
				})
			}
		}
	}
}

// build makes a project and tests it.
func build(t *testing.T, db, router, rule, with string) {
	dir := filepath.Join(t.TempDir(), "shop")
	term, out := quiet()

	err := run(
		t.Context(),
		[]string{
			"-yes",
			"-module",
			"example.com/shop",
			"-db",
			db,
			"-router",
			router,
			"-rules",
			rule,
			"-with",
			with,
			dir,
		},
		term,
	)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	do := func(name string, args ...string) {
		t.Helper()

		cmd := exec.CommandContext(t.Context(), name, args...)
		cmd.Dir = dir

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
	}

	if db != "sqlite" {
		t.Cleanup(func() {
			cmd := exec.Command("docker", "compose", "down", "-v")
			cmd.Dir = dir
			_ = cmd.Run()
		})

		do("docker", "compose", "up", "-d", "--wait")
	}

	do("go", "vet", "./...")
	do("go", "run", "./cmd/migrate", "up")
	do("go", "run", "./cmd/migrate", "check")
	do("go", "test", "-count=1", "./...")
}

// The templates that no project uses are dead.
func TestEveryTemplateIsUsed(t *testing.T) {
	used := map[string]bool{}

	for p := range projects {
		for from := range maps.Values(whole(p)) {
			used[from] = true
		}
	}

	entries, err := templates.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}

	for _, entry := range entries {
		if !used[entry.Name()] {
			t.Errorf("no project uses %s", entry.Name())
		}
	}
}
