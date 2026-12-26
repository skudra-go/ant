package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const antModule = "github.com/skudra-go/ant"

// routerModules are the modules that tell which router a project uses.
var routerModules = map[string]string{
	"github.com/go-chi/chi/v5":    "chi",
	"github.com/gin-gonic/gin":    "gin",
	"github.com/labstack/echo/v5": "echo",
	"github.com/labstack/echo/v4": "echo",
	"github.com/gofiber/fiber/v3": "fiber",
	"github.com/gofiber/fiber/v2": "fiber",
}

// module is what antnew reads of a go.mod.
type module struct {
	Module struct{ Path string }
	Go     string

	Require []struct {
		Path     string
		Indirect bool
	}
}

func (m module) requires(path string) bool {
	return slices.ContainsFunc(m.Require, func(r struct {
		Path     string
		Indirect bool
	}) bool {
		return r.Path == path && !r.Indirect
	})
}

// add writes the models and the migrations into the module in dir.
func add(ctx context.Context, o options, dir string, t terminal) error {
	if o.module != "" || o.with != "" || o.rules == "validator" {
		return errors.New("-add takes the module from go.mod, and adds no extras")
	}

	mod, err := readModule(ctx, dir)
	if err != nil {
		return err
	}

	p := Project{
		Module: mod.Module.Path,
		Router: o.router,
		Rules:  "ant",
		Store:  o.store,
	}

	if p.Router == "" {
		p.Router = routerOf(mod)
	}

	if o.db == "" {
		o.db = t.choose("Database", databasesOf(mod))
	}

	p.DB, err = find(o.db)
	if err := errors.Join(err, pick("router", p.Router, routers), p.check()); err != nil {
		return err
	}

	files, err := render(p, core(p))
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
		if err := join(ctx, dir, p, mod, t); err != nil {
			return err
		}
	}

	t.wire(p, o.files)

	return nil
}

// readModule reads the go.mod in dir.
func readModule(ctx context.Context, dir string) (module, error) {
	var mod module

	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return mod, fmt.Errorf("%s has no go.mod: leave out -add to start a project", dir)
	}

	var stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "go", "mod", "edit", "-json")
	cmd.Dir = dir
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return mod, fmt.Errorf("read go.mod: %w\n%s", err, &stderr)
	}

	return mod, json.Unmarshal(out, &mod)
}

func routerOf(mod module) string {
	for _, r := range mod.Require {
		if name := routerModules[r.Path]; name != "" && !r.Indirect {
			return name
		}
	}

	return "http"
}

// databasesOf returns the databases whose driver mod requires, or all of them if it
// requires none. MySQL and MariaDB share a driver, so those two come together.
func databasesOf(mod module) []choice {
	var found []choice

	for _, d := range databases {
		if mod.requires(d.DriverModule) {
			found = append(found, choice{d.Name, d.Title})
		}
	}

	if len(found) == 0 {
		return databaseChoices()
	}

	return found
}

// join adds ant and the driver to go.mod, leaving a version that is there, and
// writes the first migration.
func join(ctx context.Context, dir string, p Project, mod module, t terminal) error {
	get := []string{"get"}

	for _, path := range []string{antModule, p.DB.DriverModule} {
		if !mod.requires(path) {
			get = append(get, path+"@latest")
		}
	}

	if len(get) > 1 {
		if err := goRun(ctx, dir, t, get...); err != nil {
			return err
		}
	}

	if err := goRun(ctx, dir, t, "run", "./cmd/migrate", "diff", "init"); err != nil {
		return err
	}

	return os.Remove(filepath.Join(dir, "migrations", "versions", ".gitkeep"))
}

// handlers show a handler that reads a row, for each router. echo and fiber name
// their context's type by the version, so the snippets leave it to the reader's own.
var handlers = map[string]string{
	"http": `mux.HandleFunc("GET /tasks", func(w http.ResponseWriter, r *http.Request) {
	tasks, err := db.Tasks.OrderBy(&STORE.Tasks.ID).All(r.Context())
	// ...
})`,
	"chi": `r.Get("/tasks", func(w http.ResponseWriter, r *http.Request) {
	tasks, err := db.Tasks.OrderBy(&STORE.Tasks.ID).All(r.Context())
	// ...
})`,
	"gin": `r.GET("/tasks", func(c *gin.Context) {
	// The request's context: c itself is never canceled.
	tasks, err := db.Tasks.OrderBy(&STORE.Tasks.ID).All(c.Request.Context())
	// ...
})`,
	"echo": `e.GET("/tasks", func(c *echo.Context) error { // Echo 4: c echo.Context
	tasks, err := db.Tasks.OrderBy(&STORE.Tasks.ID).All(c.Request().Context())
	// ...
})`,
	"fiber": `app.Get("/tasks", func(c fiber.Ctx) error { // Fiber 2: c *fiber.Ctx, c.UserContext()
	tasks, err := db.Tasks.OrderBy(&STORE.Tasks.ID).All(c.Context())
	// ...
})`,
}

// wire says what is left to do by hand.
func (t terminal) wire(p Project, filesOnly bool) {
	step := 0

	say := func(title, code string) {
		step++

		fmt.Fprintf(t.out, "\n%s %s\n\n", t.cyan(fmt.Sprint(step)+"."), t.bold(title))

		for line := range strings.Lines(code) {
			if strings.TrimSpace(line) != "" {
				line = "   " + strings.ReplaceAll(line, "\t", "    ")
			}

			fmt.Fprint(t.out, line)
		}

		fmt.Fprintln(t.out)
	}

	if filesOnly {
		say(
			"Fetch ant and the driver, and write the first migration",
			"go get "+antModule+"@latest "+
				p.DB.DriverModule+"@latest\ngo run ./cmd/migrate diff init",
		)
	}

	say(
		"In "+p.Store+"/store.go, set LocalDSN to your database, and put your models in place of Task",
		"go run ./cmd/migrate diff <what_changed>   # after changing a model\n"+
			"go run ./cmd/migrate up",
	)

	say("Open the database once, in main", "db, err := "+p.StoreName()+`.Open(ctx)
if err != nil {
	return err
}
defer db.Close()`)

	say(
		"Give db to the handlers, here with "+p.RouterTitle()+", and run go mod tidy",
		strings.ReplaceAll(handlers[p.Router], "STORE", p.StoreName()),
	)

	say(
		"Load a row, change it and save it in a session, one for each request",
		`session := ant.Session(db)

task, err := session.Tasks.Find(ctx, id)
// ...
task.Done = true
err = session.SaveChanges(ctx) // UPDATE tasks SET done = ...`,
	)

	say("Turn an error into a status with ant.KindOf", `switch ant.KindOf(err) {
case ant.KindNotFound: // 404
case ant.KindInvalid:  // 422
case ant.KindConflict: // 409
}`)

	fmt.Fprint(
		t.out,
		"\nIf the database has tables already, read this before you apply a migration:\n"+
			"https://skudra.net/migrations/adopting\n",
	)
}
