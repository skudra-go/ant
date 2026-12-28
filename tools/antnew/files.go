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
	"sync"
	"text/template"
)

//go:embed templates
var templates embed.FS

// parsed reads the templates once.
var parsed = sync.OnceValues(func() (*template.Template, error) {
	return template.ParseFS(templates, "templates/*.tmpl")
})

// core is what ant needs in any project: the models, and the migrations.
func core(p Project) map[string]string {
	return map[string]string{
		p.Models + "/db.go":            "db.go.tmpl",
		p.Models + "/base.go":          "base.go.tmpl",
		p.Models + "/user.go":          "user.go.tmpl",
		p.Models + "/post.go":          "post.go.tmpl",
		"cmd/migrate/main.go":          "migrate.go.tmpl",
		"migrations/migrations.go":     "migrations.go.tmpl",
		"migrations/versions/.gitkeep": "",
	}
}

// whole is a project of its own, by the path of each file and its template.
func whole(p Project) map[string]string {
	files := core(p)

	// The router of net/http and chi take the same handlers.
	style := p.Router
	if style == "http" || style == "chi" {
		style = "std"
	}

	maps.Copy(files, map[string]string{
		"app.go":                "app.go.tmpl",
		"config.go":             "config.go.tmpl",
		"services.go":           "services.go.tmpl",
		"cmd/server/main.go":    "server.go.tmpl",
		"services/users.go":     "services_users.go.tmpl",
		"services/posts.go":     "services_posts.go.tmpl",
		"router/router.go":      "router_" + style + ".go.tmpl",
		"router/users.go":       "router_" + style + "_users.go.tmpl",
		"router/posts.go":       "router_" + style + "_posts.go.tmpl",
		"router/errors.go":      "errors.go.tmpl",
		"router/router_test.go": "router_test.go.tmpl",
		"README.md":             "README.md.tmpl",
		".env.example":          "env.example.tmpl",
		".gitignore":            "gitignore.tmpl",
	})

	if p.Validator() {
		files["services/rules.go"] = "services_rules.go.tmpl"
	}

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
		files["telemetry/telemetry.go"] = "telemetry.go.tmpl"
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
	set, err := parsed()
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
