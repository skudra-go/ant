// Command write writes the migrations a released ant makes of the models in
// tests/upgrade/models, one set for each database, into tests/upgrade/testdata.
// Run it from the root of the repository once a release is out:
//
//	go run ./tests/upgrade/write v0.9.0
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// program is the migrate command of a project on that release.
const program = `package main

import (
	"context"
	"log"
	"os"

	"github.com/skudra-go/ant/dialect"
	"github.com/skudra-go/ant/dialect/mysql"
	"github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlite"
	"github.com/skudra-go/ant/dialect/sqlserver"
	"github.com/skudra-go/ant/migrate"

	"upgrade/models"
)

func main() {
	for _, d := range []dialect.Dialect{
		postgres.Dialect, mysql.Dialect, mysql.MariaDB, sqlite.Dialect, sqlserver.Dialect,
	} {
		config := migrate.Config{Dir: os.Args[1], PerDialect: true}

		if err := migrate.Run[models.ShopDB](context.Background(), d, []string{"diff", "start"}, config); err != nil {
			log.Fatalf("%s: %v", d.Name(), err)
		}
	}
}
`

func main() {
	if len(os.Args) != 2 || !strings.HasPrefix(os.Args[1], "v") {
		fmt.Fprintln(os.Stderr, "usage: go run ./tests/upgrade/write vX.Y.Z")
		os.Exit(2)
	}

	if err := write(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func write(version string) error {
	models, err := os.ReadFile(filepath.Join("tests", "upgrade", "models", "models.go"))
	if err != nil {
		return fmt.Errorf("run this from the root of the repository: %w", err)
	}

	out, err := filepath.Abs(filepath.Join("tests", "upgrade", "testdata"))
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "ant-upgrade")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	if err := os.Mkdir(filepath.Join(dir, "models"), 0o755); err != nil {
		return err
	}

	for name, text := range map[string]string{
		"main.go":          program,
		"models/models.go": string(models),
		"go.mod":           "module upgrade\n\ngo 1.27\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			return err
		}
	}

	written := filepath.Join(dir, "written")

	for _, args := range [][]string{
		{"get", "github.com/skudra-go/ant@" + version},
		{"mod", "tidy"},
		{"run", ".", written},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir

		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr

		if err := cmd.Run(); err != nil {
			return fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
		}
	}

	// Only once all of it worked, so a failure leaves the old set in place.
	if err := os.RemoveAll(out); err != nil {
		return err
	}

	if err := os.CopyFS(out, os.DirFS(written)); err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(out, "VERSION"), []byte(version+"\n"), 0o644)
}
