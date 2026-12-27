package main

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// defaultModels is where the models go unless a flag says.
const defaultModels = "models"

// Project is what the user chose, and what the templates read.
type Project struct {
	Module string
	Router string
	DB     Database
	Rules  string
	// Models is the package of the models, as a path in the module.
	Models string
	// Existing says that the module was there before, and only its models, its
	// migrations and cmd/migrate are written.
	Existing bool

	Docker, OTel, CI, Agents bool
}

// choice is one answer to a question: the name a flag takes, and what a list shows.
type choice struct{ name, title, note string }

var (
	routers = []choice{
		{"http", "net/http", "the standard library"},
		{"chi", "chi", ""},
		{"gin", "Gin", ""},
		{"echo", "Echo", ""},
		{"fiber", "Fiber", "on fasthttp"},
	}

	rules = []choice{
		{"ant", "ant's rules", "on the model, checked before every write"},
		{"validator", "go-playground/validator", "in tags on the request"},
	}

	extras = []choice{
		{"docker", "Docker", "a Dockerfile, and the database in docker-compose.yml"},
		{"otel", "OpenTelemetry", "a trace of every request and its SQL"},
		{"ci", "GitHub Actions", "a workflow that runs the tests"},
		{"agents", "AGENTS.md", "and CLAUDE.md, for coding agents"},
	}
)

// Database is what differs between the databases.
type Database struct {
	Name, Title string
	// Package and Dialect are ant's package in dialect/, and the dialect in it.
	Package, Dialect string
	// Driver is the package to import, and DriverModule the module it is in.
	Driver, DriverModule string
	// File says that the database is a file, with no server.
	File bool
	// LongText is the type of a string longer than ShortText, the type a string gets
	// by itself. Both are empty where that has no limit.
	LongText, ShortText string

	dsn          string
	Image        string
	Env          []string
	Port, Inside int
	InitSQL      bool
	Health       string
}

// DSN connects to the database called name on this machine.
func (d Database) DSN(name string) string { return fmt.Sprintf(d.dsn, name) }

// TestDSN connects to the tests' database.
func (d Database) TestDSN() string {
	if d.File {
		return d.DSN("test")
	}

	return d.DSN("app_test")
}

const sqlServerHealth = `["CMD-SHELL", "/opt/mssql-tools18/bin/sqlcmd -C -b -S localhost -U sa -P 'App_dev_1!'` +
	` -Q \"IF DB_ID('app') IS NULL CREATE DATABASE app; IF DB_ID('app_test') IS NULL CREATE DATABASE app_test\""]`

var databases = []Database{
	{
		Name:         "postgres",
		Title:        "PostgreSQL",
		Package:      "postgres",
		Dialect:      "postgres.Dialect",
		Driver:       "github.com/jackc/pgx/v5/stdlib",
		DriverModule: "github.com/jackc/pgx/v5",
		dsn:          "postgres://app:app@127.0.0.1:15432/%s?sslmode=disable",
		Image:        "postgres:18",
		Env: []string{
			"POSTGRES_USER: app",
			"POSTGRES_PASSWORD: app",
			"POSTGRES_DB: app",
		},
		Port:    15432,
		Inside:  5432,
		InitSQL: true,
		// Over TCP: while the image sets itself up it answers on the socket only.
		Health: `["CMD-SHELL", "pg_isready -h 127.0.0.1 -U app -d app_test"]`,
	},
	{
		Name:         "mysql",
		Title:        "MySQL",
		Package:      "mysql",
		Dialect:      "mysql.Dialect",
		LongText:     "longtext",
		ShortText:    "varchar(255)",
		Driver:       "github.com/go-sql-driver/mysql",
		DriverModule: "github.com/go-sql-driver/mysql",
		dsn:          "root:app@tcp(127.0.0.1:13306)/%s?parseTime=true",
		Image:        "mysql:8.4",
		Env: []string{
			"MYSQL_ROOT_PASSWORD: app",
			"MYSQL_DATABASE: app",
		},
		Port:    13306,
		Inside:  3306,
		InitSQL: true,
		Health:  `["CMD-SHELL", "mysql -uroot -papp -h127.0.0.1 -e 'SELECT 1' app_test"]`,
	},
	{
		Name:         "mariadb",
		Title:        "MariaDB",
		Package:      "mysql",
		Dialect:      "mysql.MariaDB",
		LongText:     "longtext",
		ShortText:    "varchar(255)",
		Driver:       "github.com/go-sql-driver/mysql",
		DriverModule: "github.com/go-sql-driver/mysql",
		dsn:          "root:app@tcp(127.0.0.1:13307)/%s?parseTime=true",
		Image:        "mariadb:11.8",
		Env: []string{
			"MARIADB_ROOT_PASSWORD: app",
			"MARIADB_DATABASE: app",
		},
		Port:    13307,
		Inside:  3306,
		InitSQL: true,
		Health:  `["CMD-SHELL", "mariadb -uroot -papp -h127.0.0.1 -e 'SELECT 1' app_test"]`,
	},
	{
		Name:         "sqlite",
		Title:        "SQLite",
		Package:      "sqlite",
		Dialect:      "sqlite.Dialect",
		Driver:       "modernc.org/sqlite",
		DriverModule: "modernc.org/sqlite",
		File:         true,
		dsn: "file:%s.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)" +
			"&_pragma=journal_mode(WAL)&_txlock=immediate",
	},
	{
		Name:         "sqlserver",
		Title:        "SQL Server",
		Package:      "sqlserver",
		Dialect:      "sqlserver.Dialect",
		LongText:     "nvarchar(max)",
		ShortText:    "nvarchar(255)",
		Driver:       "github.com/microsoft/go-mssqldb",
		DriverModule: "github.com/microsoft/go-mssqldb",
		dsn:          "sqlserver://sa:App_dev_1%%21@127.0.0.1:11433?database=%s&encrypt=disable",
		Image:        "mcr.microsoft.com/mssql/server:2022-latest",
		Env: []string{
			`ACCEPT_EULA: "Y"`,
			`MSSQL_SA_PASSWORD: "App_dev_1!"`,
		},
		Port:   11433,
		Inside: 1433,
		// The image runs no SQL when it starts, so the check creates the databases.
		Health: sqlServerHealth,
	},
}

// Name is the last part of the module path that names something.
func (p Project) Name() string {
	name := path.Base(p.Module)
	if regexp.MustCompile(`^v\d+$`).MatchString(name) && strings.Contains(p.Module, "/") {
		name = path.Base(path.Dir(p.Module))
	}

	return name
}

// ModelsName is the name of the models' package.
func (p Project) ModelsName() string { return path.Base(p.Models) }

// command is what makes the same project without asking.
func (p Project) command(dir string) string {
	var with []string

	for i, on := range []bool{p.Docker, p.OTel, p.CI, p.Agents} {
		if on {
			with = append(with, extras[i].name)
		}
	}

	if len(with) == 0 {
		with = []string{"none"}
	}

	args := []string{
		"go run " + antModule + "/tools/antnew@latest",
		"-module",
		p.Module,
		"-router",
		p.Router,
		"-db",
		p.DB.Name,
		"-rules",
		p.Rules,
		"-with",
		strings.Join(with, ","),
	}

	if p.Models != defaultModels {
		args = append(args, "-models", p.Models)
	}

	return strings.Join(append(args, dir), " ")
}

// AntRules says that the models hold the rules.
func (p Project) AntRules() bool { return p.Rules == "ant" }

// Validator says that go-playground/validator checks the requests.
func (p Project) Validator() bool { return p.Rules == "validator" }

// Is reports whether router is the one chosen.
func (p Project) Is(router string) bool { return p.Router == router }

// RouterTitle is the router's own spelling of its name.
func (p Project) RouterTitle() string {
	for _, c := range routers {
		if c.name == p.Router {
			return c.title
		}
	}

	return p.Router
}

var (
	modulePath = regexp.MustCompile(
		`^[a-zA-Z0-9][a-zA-Z0-9._~-]*(/[a-zA-Z0-9_~][a-zA-Z0-9._~-]*)*$`,
	)
	modelsPath  = regexp.MustCompile(`^[a-z][a-z0-9]*(/[a-z][a-z0-9]*)*$`)
	reservedPkg = []string{
		// Names a generated file uses for something else.
		"ant",
		"anttest",
		"app",
		"cmp",
		"context",
		"embed",
		"errors",
		"fmt",
		"migrate",
		"migrations",
		"mysql",
		"os",
		"postgres",
		"router",
		"services",
		"sqlite",
		"sqlserver",
		"strings",
		"telemetry",
		"testing",
		"time",
		"validate",
	}
)

func checkModule(path string) error {
	if path == "" {
		return errors.New("name the module, such as example.com/shop")
	}

	if !modulePath.MatchString(path) {
		return fmt.Errorf("%q is no module path: write one such as example.com/shop", path)
	}

	return nil
}

func (p Project) checkModels() error {
	if !modelsPath.MatchString(p.Models) || slices.Contains(reservedPkg, p.ModelsName()) {
		return fmt.Errorf(
			"%q can't be the models' package: write one such as models or internal/models",
			p.Models,
		)
	}

	return nil
}

// find returns the database called name.
func find(name string) (Database, error) {
	for _, d := range databases {
		if d.Name == name {
			return d, nil
		}
	}

	return Database{}, fmt.Errorf("there is no database %q: %s", name, names(databaseChoices()))
}

func databaseChoices() []choice {
	list := make([]choice, len(databases))

	for i, d := range databases {
		list[i] = choice{name: d.Name, title: d.Title}
	}

	return list
}

// pick checks that name is one of list.
func pick(what, name string, list []choice) error {
	if slices.ContainsFunc(list, func(c choice) bool { return c.name == name }) {
		return nil
	}

	return fmt.Errorf("there is no %s %q: %s", what, name, names(list))
}

// names lists the choices for a message: "pick a, b or c".
func names(list []choice) string {
	text := make([]string, len(list))

	for i, c := range list {
		text[i] = c.name
	}

	last := len(text) - 1

	return "pick " + strings.Join(text[:last], ", ") + " or " + text[last]
}
