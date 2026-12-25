package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
)

//go:embed templates
var templates embed.FS

// core is what ant needs in any project: the models, and the migrations.
func core(p Project) map[string]string {
	return map[string]string{
		p.Store + "/store.go":          "store.go.tmpl",
		"cmd/migrate/main.go":          "migrate.go.tmpl",
		"migrations/migrations.go":     "migrations.go.tmpl",
		"migrations/versions/.gitkeep": "",
	}
}

// whole is a project of its own, by the path of each file and its template.
func whole(p Project) map[string]string {
	files := core(p)

	routes := "routes_" + p.Router + ".go.tmpl"

	if p.Router == "http" || p.Router == "chi" {
		routes = "routes_std.go.tmpl"
	}

	maps.Copy(files, map[string]string{
		"cmd/server/main.go":           "server.go.tmpl",
		"internal/tasks/tasks.go":      "tasks.go.tmpl",
		"internal/httpapi/routes.go":   routes,
		"internal/httpapi/errors.go":   "errors.go.tmpl",
		"internal/httpapi/api_test.go": "api_test.go.tmpl",
		"README.md":                    "README.md.tmpl",
		".gitignore":                   "gitignore.tmpl",
	})

	if p.Docker {
		files["Dockerfile"] = "Dockerfile.tmpl"
		files[".dockerignore"] = "dockerignore.tmpl"

		if p.OTel || !p.DB.File {
			files["docker-compose.yml"] = "compose.yml.tmpl"
		}

		if p.DB.InitSQL {
			files["docker/tests.sql"] = "tests.sql.tmpl"
		}
	}

	if p.OTel {
		files["internal/telemetry/telemetry.go"] = "telemetry.go.tmpl"
	}

	if p.CI {
		files[".github/workflows/ci.yml"] = "ci.yml.tmpl"
	}

	if p.Agents {
		files["AGENTS.md"] = "AGENTS.md.tmpl"
		files["CLAUDE.md"] = "CLAUDE.md.tmpl"
	}

	return files
}

// render fills in the templates.
func render(p Project, files map[string]string) (map[string][]byte, error) {
	set, err := template.ParseFS(templates, "templates/*.tmpl")
	if err != nil {
		return nil, err
	}

	rendered := make(map[string][]byte, len(files))

	for name, from := range files {
		var out bytes.Buffer

		if from != "" {
			if err := set.ExecuteTemplate(&out, from, p); err != nil {
				return nil, err
			}
		}

		text := out.Bytes()

		if strings.HasSuffix(name, ".go") {
			if text, err = format.Source(text); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
		}

		rendered[name] = text
	}

	return rendered, nil
}

// write writes the files under dir. It writes none of them if one is there already.
func write(dir string, files map[string][]byte) error {
	var taken []string

	for _, name := range slices.Sorted(maps.Keys(files)) {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			taken = append(taken, name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	if len(taken) > 0 {
		return fmt.Errorf(
			"nothing was written, as these files exist: %s",
			strings.Join(taken, ", "),
		)
	}

	for name, text := range files {
		path := filepath.Join(dir, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}

		if err := os.WriteFile(path, text, 0o644); err != nil {
			return err
		}
	}

	return nil
}
