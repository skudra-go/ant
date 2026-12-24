package containers

import (
	"context"
	"database/sql"
	"strings"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/mariadb"
	"github.com/testcontainers/testcontainers-go/modules/mssql"
	"github.com/testcontainers/testcontainers-go/modules/mysql"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/skudra-go/ant/dialect"
	antmysql "github.com/skudra-go/ant/dialect/mysql"
	antpostgres "github.com/skudra-go/ant/dialect/postgres"
	"github.com/skudra-go/ant/dialect/sqlserver"
)

// Database is a database Run can start: Postgres, MySQL, MariaDB or SQLServer.
type Database struct {
	name    string
	dialect dialect.Dialect
	image   string
	start   func(ctx context.Context, image string) (*started, error)
}

// started is a running database. stop removes it.
type started struct {
	dsn  string
	stop func(ctx context.Context) error
}

// image names the Docker image of a version: the tag of repository, such as
// "17" for postgres:17, or fallback when version is empty. A version with a
// slash or a colon is a whole image name, such as "postgis/postgis:17-3.5" or one
// from a mirror.
func image(repository, version, fallback string) string {
	switch {
	case version == "":
		version = fallback
	case strings.ContainsAny(version, "/:"):
		return version
	}

	return repository + ":" + version
}

// terminate removes c, which may be nil.
func terminate(c testcontainers.Container) func(context.Context) error {
	return func(context.Context) error { return testcontainers.TerminateContainer(c) }
}

// Postgres is PostgreSQL in the official image, such as Postgres("17") for
// postgres:17. An empty version is 17, the one ant is tested on. The database is
// named test, for the user test.
func Postgres(version string) Database {
	return Database{
		name:    "postgres",
		dialect: antpostgres.Dialect,
		image:   image("postgres", version, "17"),
		start: func(ctx context.Context, image string) (*started, error) {
			c, err := postgres.Run(
				ctx,
				image,
				postgres.WithDatabase("test"),
				postgres.WithUsername("test"),
				postgres.WithPassword("test"),
				postgres.BasicWaitStrategies(),
			)
			up := &started{stop: terminate(c)}

			if err != nil {
				return up, err
			}

			up.dsn, err = c.ConnectionString(ctx, "sslmode=disable")

			return up, err
		},
	}
}

// MySQL is MySQL in the official image, such as MySQL("8.4") for mysql:8.4. An
// empty version is 8.4, the one ant is tested on. The database is named test, for
// the user test.
func MySQL(version string) Database {
	return Database{
		name:    "mysql",
		dialect: antmysql.Dialect,
		image:   image("mysql", version, "8.4"),
		start: func(ctx context.Context, image string) (*started, error) {
			c, err := mysql.Run(
				ctx,
				image,
				mysql.WithDatabase("test"),
				mysql.WithUsername("test"),
				mysql.WithPassword("test"),
			)
			up := &started{stop: terminate(c)}

			if err != nil {
				return up, err
			}

			up.dsn, err = c.ConnectionString(ctx, "parseTime=true")

			return up, err
		},
	}
}

// MariaDB is MariaDB in the official image, such as MariaDB("11.8") for
// mariadb:11.8. An empty version is 11.8, the one ant is tested on. The database
// is named test, for the user test.
func MariaDB(version string) Database {
	return Database{
		name:    "mariadb",
		dialect: antmysql.MariaDB,
		image:   image("mariadb", version, "11.8"),
		start: func(ctx context.Context, image string) (*started, error) {
			c, err := mariadb.Run(
				ctx,
				image,
				mariadb.WithDatabase("test"),
				mariadb.WithUsername("test"),
				mariadb.WithPassword("test"),
			)
			up := &started{stop: terminate(c)}

			if err != nil {
				return up, err
			}

			up.dsn, err = c.ConnectionString(ctx, "parseTime=true")

			return up, err
		},
	}
}

// SQLServer is SQL Server in Microsoft's image, such as SQLServer("2022-latest")
// for mcr.microsoft.com/mssql/server:2022-latest. An empty version is
// 2022-latest, the one ant is tested on. Choosing it accepts the image's license
// (ACCEPT_EULA=Y). Run creates a database named test and connects as sa.
func SQLServer(version string) Database {
	return Database{
		name:    "sqlserver",
		dialect: sqlserver.Dialect,
		image:   image("mcr.microsoft.com/mssql/server", version, "2022-latest"),
		start: func(ctx context.Context, image string) (*started, error) {
			c, err := mssql.Run(ctx, image, mssql.WithAcceptEULA())
			up := &started{stop: terminate(c)}

			if err != nil {
				return up, err
			}

			master, err := c.ConnectionString(ctx, "database=master", "encrypt=disable")
			if err != nil {
				return up, err
			}

			if err := execute(ctx, sqlserver.Dialect, master, "CREATE DATABASE test"); err != nil {
				return up, err
			}

			up.dsn, err = c.ConnectionString(ctx, "database=test", "encrypt=disable")

			return up, err
		},
	}
}

// execute runs one statement on a connection of its own.
func execute(ctx context.Context, d dialect.Dialect, dsn, statement string) error {
	db, err := sql.Open(d.DriverName(), dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	_, err = db.ExecContext(ctx, statement)

	return err
}
