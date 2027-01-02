#!/usr/bin/env python3
"""Measures what ant adds to the build of an application, one factor at a time.

    python3 .github/scripts/bench_build.py                     every factor, and Bun
    python3 .github/scripts/bench_build.py models query        those factors only
    python3 .github/scripts/bench_build.py --ant old=../ant-old query
    python3 .github/scripts/bench_build.py --combine models=50,query=joins
    python3 .github/scripts/bench_build.py --scenarios all models

It writes small applications that differ from a base application in one thing, edits
them as a developer does, and builds them. Each has a build cache of its own with the
standard library and the driver already in it. The applications take turns, so that a
machine that slows down slows all of them, and the first turn is thrown away. "same" is
the base application again under another name: what differs between those two is noise.

CPU time and the number of functions compiled say more than wall time, which depends on
how many processors are free. A difference that a Mann-Whitney test doesn't find
significant is printed as "no difference". The samples are also written in the format
benchstat reads. Close other programs first: they show up in the times.
"""

import argparse
import concurrent.futures
import ctypes
import dataclasses
import itertools
import json
import math
import os
import re
import shutil
import statistics
import subprocess
import sys
import tempfile
import time

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))


@dataclasses.dataclass(frozen=True)
class App:
    """What one application is made of. The defaults are the base application."""

    orm: str = "ant"  # ant, bun, or sql for database/sql and no ORM
    models: int = 10
    fields: int = 8  # of each model, apart from its key and its relations
    relations: str = "belongs-to"  # none, belongs-to, has-many, many-to-many, all
    embed: str = "none"  # none, one, three, nested
    configure: str = "none"  # none, small, large
    feature: str = "none"  # none, hooks, filter, soft-delete, timestamps, version
    types: str = "plain"  # plain, custom, json, nullable
    holders: int = 2  # packages that hold the context and run no query
    queriers: int = 2  # packages that run queries
    queries: int = 4  # in each of those packages, each on another model
    query: str = "conditions"  # conditions, include, joins, projections, aggregates
    dialect: str = "postgres"  # postgres, mysql, sqlite, sqlserver


# The other values each factor takes, next to the base application's.
FACTORS = {
    "models": [1, 25, 50],
    "fields": [4, 20, 40],
    "relations": ["none", "has-many", "many-to-many", "all"],
    "embed": ["one", "three", "nested"],
    "configure": ["small", "large"],
    "feature": ["hooks", "filter", "soft-delete", "timestamps", "version"],
    "types": ["custom", "json", "nullable"],
    "holders": [1, 8],
    "queriers": [1, 8],
    "queries": [1, 16],
    "query": ["include", "joins", "projections", "aggregates"],
    "dialect": ["mysql", "sqlite", "sqlserver"],
}

DRIVERS = {
    "postgres": ("github.com/jackc/pgx/v5/stdlib", "pgx"),
    "mysql": ("github.com/go-sql-driver/mysql", "mysql"),
    "sqlite": ("modernc.org/sqlite", "sqlite"),
    "sqlserver": ("github.com/microsoft/go-mssqldb", "sqlserver"),
}

SCENARIOS = {
    "model": "build after a change to a model",
    "query": "build after a change to a query",
    "test": "go test of one package after a change to its test",
    "vet": "go vet after a change to a model",
    "link": "link only",
    "cold": "build with an empty cache",
}

PLAIN = ["string", "int64", "bool", "float64", "time.Time"]


def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)

    with open(path, "w", encoding="utf-8", newline="\n") as f:
        f.write(text)


def field_type(app, i):
    if app.types == "custom" and i >= 2:
        return ["Status", "Money"][i % 2]

    if app.types == "json" and i >= 2 and i % 2 == 0:
        return "ant.JSON[Meta]" if app.orm == "ant" else "Meta"

    if app.types == "nullable" and i >= 2:
        return ["*string", "*int64", "sql.Null[int64]", "sql.Null[time.Time]"][i % 4]

    return PLAIN[i % len(PLAIN)]


def relations(app, i):
    """The relation fields of model i, as (kind, field, other model)."""
    wanted = ["belongs-to", "has-many", "many-to-many"] if app.relations == "all" else [app.relations]
    after = (i + 1) % app.models

    return [
        (kind, name, other)
        for kind, name, other in [
            ("belongs-to", "Parent", max(i - 1, 0)),
            ("has-many", "Children", after),
            ("many-to-many", "Tags", after),
        ]
        if kind in wanted
    ]


def model_source(app, i):
    """The Go file of model i."""
    ant, bun = app.orm == "ant", app.orm == "bun"
    name = f"M{i}"
    fields = []

    if bun:
        fields += [f'bun.BaseModel `bun:"table:m{i}s"`', 'ID int64 `bun:",pk,autoincrement"`']
    else:
        fields += ["ID int64"]

    fields += {"none": [], "one": ["Audit"], "three": ["Audit", "Owned", "Noted"], "nested": ["Outer"]}[app.embed]
    fields += [f"F{j} {field_type(app, j)}" for j in range(app.fields)]

    related = relations(app, i)

    for kind, field, other in related:
        if app.orm == "sql":
            fields += ["ParentID int64"] if kind == "belongs-to" else []
        elif kind == "belongs-to":
            fields += ["ParentID int64", f"{field} *M{other}" + (' `bun:"rel:belongs-to,join:parent_id=id"`' if bun else "")]
        elif kind == "has-many":
            fields += ["OwnerID int64", f"{field} []M{other}" + (' `bun:"rel:has-many,join:id=owner_id"`' if bun else "")]
        else:
            fields += [f"{field} []M{other}" + (f' `bun:"m2m:m{i}_tags,join:M{i}=M{other}"`' if bun else "")]

    fields += {
        "soft-delete": {"ant": ["DeletedAt ant.DeletedAt"], "bun": ['DeletedAt time.Time `bun:",soft_delete,nullzero"`']},
        "timestamps": {"ant": ["CreatedAt time.Time", "UpdatedAt time.Time"]},
        "version": {"ant": ['Version int64 `ant:"version"`']},
    }.get(app.feature, {}).get(app.orm, [])

    lines = []

    if ant:
        probe = f"{name}s"

        if app.configure != "none":
            lines += [f'b.Table("t{i}")', f"b.Index(&{probe}.F0)"]

        if app.configure == "large":
            lines += [f'b.Column(&{probe}.F{j}).Comment("column {j}")' for j in range(min(app.fields, 8))]
            lines += [f"b.Index(&{probe}.F{j})" for j in range(1, min(app.fields, 4))]
            lines += [f'b.Check("positive{j}", "f1 > {j}")' for j in range(3)]
            lines += [f'b.Comment("model {i}")']

        for kind, field, other in related:
            if kind == "belongs-to" and app.configure == "large":
                lines += [f"b.BelongsTo(&{probe}.{field}).ForeignKey(&{probe}.ParentID).OnDelete(ant.Cascade)"]
            elif kind == "has-many":
                lines += [f"b.HasMany(&{probe}.{field}).ForeignKey(&M{other}s.OwnerID)"]
            elif kind == "many-to-many":
                lines += [f"b.ManyToMany(&{probe}.{field})"]

        if app.feature == "filter":
            lines += [f'b.Filter("big", func(context.Context) ant.Cond {{ return ant.Gt(&{probe}.F1, 0) }})']

    out = "\n\n".join(
        [f"type {name} struct {{\n" + "".join(f"\t{f}\n" for f in fields) + "}"]
        + ([f"var {name}s = ant.Fields[{name}]()"] if ant else [])
        + ([f"func ({name}) Configure(b *ant.ModelBuilder[{name}]) {{\n" + "".join(f"\t{x}\n" for x in lines) + "}"] if lines else [])
        + (
            [
                f"func (m *{name}) BeforeInsert(context.Context) error {{ m.F1++; return nil }}",
                f"func (m *{name}) BeforeUpdate(context.Context) error {{ m.F1--; return nil }}",
            ]
            if app.feature == "hooks" and ant
            else []
        )
        + (
            [
                f"func (m *{name}) BeforeAppendModel(context.Context, bun.Query) error {{ m.F1++; return nil }}",
            ]
            if app.feature == "hooks" and bun
            else []
        )
    )

    return with_imports("model", out)


IMPORTS = {
    "ant.": "github.com/skudra-go/ant",
    "bun.": "github.com/uptrace/bun",
    "context.": "context",
    "driver.": "database/sql/driver",
    "errors.": "errors",
    "json.": "encoding/json",
    "sql.": "database/sql",
    "time.": "time",
    "model.": "buildbench/model",
    "store.": "buildbench/store",
    "testing.": "testing",
}


def with_imports(package, body, extra=()):
    used = [path for name, path in IMPORTS.items() if re.search(r"(?<![\w.\"])" + re.escape(name), body)]
    lines = "".join(f'\t"{p}"\n' for p in sorted(used)) + "".join(f"\t{e}\n" for e in extra)

    return f"package {package}\n\n" + (f"import (\n{lines})\n\n" if lines else "") + body + "\n"


SHARED = """
type Audit struct { CreatedBy, UpdatedBy int64 }

type Owned struct { Team int64; Region string }

type Noted struct { Note string }

type Inner struct { Audit; Level int64 }

type Outer struct { Inner; Owned }

type Status string

type Meta struct { Label string; Level int; Tags []string }

type Money struct { cents int64 }

func (m Money) Value() (driver.Value, error) { return m.cents, nil }

func (m *Money) Scan(src any) error {
	cents, ok := src.(int64)
	if !ok {
		return errors.New("not an amount")
	}

	m.cents = cents

	return nil
}
"""


def query_source(app, package, j):
    """A method that runs query j of a package. It returns an error and nothing else."""
    i = (package * app.queries + j) % app.models
    probe, row, head = f"model.M{i}s", f"model.M{i}", f"func (s Service) Query{j}(ctx context.Context) error {{\n"
    value = f'"edit{package}x{j}"'

    if app.orm == "sql":
        return head + f"""
	rows, err := s.DB.QueryContext(ctx, "SELECT id, f0, f1 FROM m{i}s WHERE f0 = $1 AND f1 > $2 ORDER BY id LIMIT 10", {value}, 1)
	if err != nil {{
		return err
	}}
	defer rows.Close()

	var found []*{row}

	for rows.Next() {{
		m := new({row})
		if err := rows.Scan(&m.ID, &m.F0, &m.F1); err != nil {{
			return err
		}}

		found = append(found, m)
	}}

	return rows.Err()
}}"""

    if app.orm == "bun":
        start = f"s.DB.NewSelect().Model(&rows).Where(\"f0 = ?\", {value}).Where(\"f1 > ?\", 1)"
        scan = f"\tvar rows []*{row}\n\n\treturn {start}"

        return head + {
            "conditions": scan + '.Order("id").Limit(10).Scan(ctx)',
            "include": scan + '.Relation("Parent").Scan(ctx)',
            "joins": f"""	var rows []struct {{ Name, Other string }}

	return s.DB.NewSelect().Model((*{row})(nil)).ColumnExpr("f0 AS name, p.f0 AS other").
		Join("JOIN m{max(i - 1, 0)}s AS p ON p.id = parent_id").Where("f0 = ?", {value}).Scan(ctx, &rows)""",
            "projections": f"""	var rows []struct {{ Name string; Level int64 }}

	return s.DB.NewSelect().Model((*{row})(nil)).ColumnExpr("f0 AS name, f1 AS level").Where("f0 = ?", {value}).Scan(ctx, &rows)""",
            "aggregates": f"""	var total int64

	return s.DB.NewSelect().Model((*{row})(nil)).ColumnExpr("SUM(f1)").Where("f0 = ?", {value}).Scan(ctx, &total)""",
        }[app.query] + "\n}"

    table = f"s.DB.M{i}s"
    where = f"ant.Eq(&{probe}.F0, {value}), ant.Gt(&{probe}.F1, 1)"
    other = f"model.M{max(i - 1, 0)}s"

    return head + {
        "conditions": f"\t_, err := {table}.Where({where}).OrderBy(&{probe}.ID).Limit(10).All(ctx)\n\n\treturn err",
        "include": f"\t_, err := {table}.Where({where}).IncludeOne(&{probe}.Parent).All(ctx)\n\n\treturn err",
        "joins": f"""	type pair struct {{ Name, Other string }}

	pairs := ant.Fields[pair]()

	_, err := ant.Project[pair](
		{table}.Join(&{probe}.Parent).Where({where}),
		ant.Into(&pairs.Name, &{probe}.F0),
		ant.Into(&pairs.Other, &{other}.F0),
	).All(ctx)

	return err""",
        "projections": f"""	type short struct {{ Name string; Level int64 }}

	shorts := ant.Fields[short]()

	_, err := ant.Project[short](
		{table}.Where({where}),
		ant.Into(&shorts.Name, &{probe}.F0),
		ant.Into(&shorts.Level, &{probe}.F1),
	).All(ctx)

	return err""",
        "aggregates": f"\t_, err := ant.SumOf(ctx, {table}.Where({where}), &{probe}.F1)\n\n\treturn err",
    }[app.query] + "\n}"


def generate(app, at, ant_at, versions):
    """Writes app at the directory at."""
    requires = {DRIVERS[app.dialect][0].replace("/stdlib", "")}

    if app.orm == "bun":
        requires |= {"github.com/uptrace/bun", "github.com/uptrace/bun/dialect/pgdialect"}

    mod = "module buildbench\n\ngo 1.27\n\n"

    if app.orm == "ant":
        mod += f"replace github.com/skudra-go/ant => {ant_at.replace(os.sep, '/')}\n\nrequire github.com/skudra-go/ant v0.0.0-00010101000000-000000000000\n"

    mod += "".join(f"require {m} {versions[m]}\n" for m in sorted(requires))
    write(f"{at}/go.mod", mod)

    write(f"{at}/model/shared.go", with_imports("model", SHARED))

    for i in range(app.models):
        write(f"{at}/model/m{i}.go", model_source(app, i))

    tables = "".join(f"\tM{i}s ant.Table[model.M{i}]\n" for i in range(app.models))
    write(
        f"{at}/store/store.go",
        with_imports(
            "store",
            {
                "ant": f"type DB struct {{\n\tant.Context\n{tables}}}",
                "bun": "type DB struct { *bun.DB }",
                "sql": "type DB struct { *sql.DB }",
            }[app.orm],
        ),
    )

    for h in range(app.holders):
        write(
            f"{at}/hold{h}/hold.go",
            with_imports(
                f"hold{h}",
                "type Service struct{ DB *store.DB }\n\nfunc New(db *store.DB) *Service { return &Service{DB: db} }",
            ),
        )

    for q in range(app.queriers):
        bodies = "\n\n".join(query_source(app, q, j) for j in range(app.queries))
        write(
            f"{at}/query{q}/query.go",
            with_imports(f"query{q}", "type Service struct{ DB *store.DB }\n\n" + bodies),
        )

    write(
        f"{at}/query0/query_test.go",
        with_imports(
            "query0",
            'const edit = "edit0"\n\nfunc TestQuery(t *testing.T) {\n\tif (Service{}).DB != nil || edit == "" {\n\t\tt.Fatal(edit)\n\t}\n}',
        ),
    )

    driver_path, driver = DRIVERS[app.dialect]
    opened = {
        "ant": f'ant.Open[store.DB](context.Background(), {app.dialect}.Dialect, os.Getenv("DSN"))',
        "bun": f'open()',
        "sql": f'open()',
    }[app.orm]
    helper = {
        "ant": "",
        "bun": f"""
func open() (*store.DB, error) {{
	db, err := sql.Open("{driver}", os.Getenv("DSN"))

	return &store.DB{{DB: bun.NewDB(db, pgdialect.New())}}, err
}}""",
        "sql": f"""
func open() (*store.DB, error) {{
	db, err := sql.Open("{driver}", os.Getenv("DSN"))

	return &store.DB{{DB: db}}, err
}}""",
    }[app.orm]
    calls = "".join(f"\tfmt.Println(hold{h}.New(db))\n" for h in range(app.holders)) + "".join(
        f"\tfmt.Println((query{q}.Service{{DB: db}}).Query{j}(context.Background()))\n"
        for q in range(app.queriers)
        for j in range(app.queries)
    )
    extra = ['"fmt"', '"os"', f'_ "{driver_path}"']
    extra += [f'"buildbench/hold{h}"' for h in range(app.holders)]
    extra += [f'"buildbench/query{q}"' for q in range(app.queriers)]
    extra += {
        "ant": [f'"github.com/skudra-go/ant/dialect/{app.dialect}"'],
        "bun": ['"github.com/uptrace/bun/dialect/pgdialect"'],
        "sql": [],
    }[app.orm]
    write(
        f"{at}/main.go",
        with_imports(
            "main",
            f"""var stamp string

func main() {{
	db, err := {opened}
	if err != nil {{
		fmt.Println(stamp, err)
		os.Exit(1)
	}}

{calls}}}
{helper}""",
            extra,
        ),
    )


# What a command used, on Windows from a job object and elsewhere from wait4. Peak is
# the memory of its largest process, which for a build is the compiler or the linker.
if os.name == "nt":
    from ctypes import wintypes

    class Accounting(ctypes.Structure):
        _fields_ = [
            ("user", ctypes.c_int64),
            ("kernel", ctypes.c_int64),
            ("period_user", ctypes.c_int64),
            ("period_kernel", ctypes.c_int64),
            ("faults", wintypes.DWORD),
            ("processes", wintypes.DWORD),
            ("active", wintypes.DWORD),
            ("terminated", wintypes.DWORD),
        ]

    class Limits(ctypes.Structure):
        _fields_ = [
            ("basic", ctypes.c_byte * 64),
            ("io", ctypes.c_uint64 * 6),
            ("process_limit", ctypes.c_size_t),
            ("job_limit", ctypes.c_size_t),
            ("peak_process", ctypes.c_size_t),
            ("peak_job", ctypes.c_size_t),
        ]

    KERNEL = ctypes.WinDLL("kernel32", use_last_error=True)
    KERNEL.CreateJobObjectW.restype = wintypes.HANDLE
    KERNEL.AssignProcessToJobObject.argtypes = [wintypes.HANDLE, wintypes.HANDLE]
    KERNEL.QueryInformationJobObject.argtypes = [wintypes.HANDLE, ctypes.c_int, ctypes.c_void_p, wintypes.DWORD, ctypes.c_void_p]
    KERNEL.CloseHandle.argtypes = [wintypes.HANDLE]


def measure(command, cwd, env):
    """Runs command and returns its wall seconds, CPU seconds and peak megabytes."""
    with tempfile.TemporaryFile() as output:
        start = time.perf_counter()
        process = subprocess.Popen(command, cwd=cwd, env=env, stdout=output, stderr=output)

        if os.name == "nt":
            job = KERNEL.CreateJobObjectW(None, None)
            KERNEL.AssignProcessToJobObject(job, int(process._handle))
            code = process.wait()
            wall = time.perf_counter() - start
            used, limits = Accounting(), Limits()
            KERNEL.QueryInformationJobObject(job, 1, ctypes.byref(used), ctypes.sizeof(used), None)
            KERNEL.QueryInformationJobObject(job, 9, ctypes.byref(limits), ctypes.sizeof(limits), None)
            KERNEL.CloseHandle(job)
            cpu, peak = (used.user + used.kernel) / 1e7, limits.peak_process / 1e6
        else:
            _, status, usage = os.wait4(process.pid, 0)
            wall = time.perf_counter() - start
            code = process.returncode = os.waitstatus_to_exitcode(status)
            cpu = usage.ru_utime + usage.ru_stime
            peak = usage.ru_maxrss / (1e6 if sys.platform == "darwin" else 1e3)

        if code != 0:
            output.seek(0)
            sys.exit(f"{' '.join(command)} in {cwd}\n{output.read().decode(errors='replace')[-4000:]}")

        return wall, cpu, peak


class Built:
    """An application on disk, with its cache."""

    def __init__(self, name, app, work, ant_at, versions, seed):
        self.name, self.app = name, app
        self.at = os.path.join(work, re.sub(r"[^\w-]+", "_", name))
        self.cache = self.at + "-cache"
        self.env = dict(
            os.environ,
            GOCACHE=self.cache,
            GOFLAGS="-mod=mod",
            GOTOOLCHAIN="local",
            GOMAXPROCS=os.environ.get("GOMAXPROCS", str(os.cpu_count())),
        )
        self.binary = os.path.join(self.at, "bin", "app.exe")
        self.samples = {}
        generate(app, self.at, ant_at, versions)

        # A copy of a cache that has the standard library saves compiling it again. Each
        # timed build follows an edit that no cache has seen.
        if seed:
            shutil.copytree(seed, self.cache, dirs_exist_ok=True)

        self.run("go", "mod", "tidy")
        self.run("go", "vet", "./...")
        self.run("go", "test", "./query0")
        self.run("go", "build", "-o", self.binary, ".")
        self.functions, self.bytes, self.archives = self.size()

    def run(self, *command):
        return measure(list(command), self.at, self.env)

    def size(self):
        """The functions, their bytes and the archives of the application's packages."""
        listed = subprocess.run(
            ["go", "list", "-export", "-f", "{{.Export}}", "./..."],
            cwd=self.at,
            env=self.env,
            capture_output=True,
            text=True,
            check=True,
        ).stdout.split()
        functions = size = archives = 0

        for archive in listed:
            archives += os.path.getsize(archive)
            symbols = subprocess.run(["go", "tool", "nm", "-size", archive], capture_output=True, text=True, check=True).stdout

            for line in symbols.splitlines():
                part = line.split(None, 3)
                if len(part) == 4 and part[2] in "Tt":
                    functions += 1
                    size += int(part[1])

        return functions, size, archives

    def edit(self, file, old, new):
        """Changes file as nobody did before, so that no cache has the result."""
        path = os.path.join(self.at, file)

        with open(path, encoding="utf-8") as f:
            text = f.read()

        changed = re.sub(old, lambda _: new, text, count=1)
        if changed == text:
            sys.exit(f"{path} has nothing that matches {old}")

        write(path, changed)

    def sample(self, scenario, turn):
        mark = f"{os.getpid()}x{turn}"

        if scenario in ("model", "vet"):
            self.edit("model/m0.go", r"type M0 struct \{\n(\tEdit\w+ int64\n)?", f"type M0 struct {{\n\tEdit{scenario}{mark} int64\n")
        elif scenario == "query":
            self.edit("query0/query.go", r'"edit0x0\w*"', f'"edit0x0{mark}"')
        elif scenario == "test":
            self.edit("query0/query_test.go", r'"edit0\w*"', f'"edit0{mark}"')
        elif scenario == "cold":
            shutil.rmtree(self.cache)

        command = {
            "vet": ["go", "vet", "./..."],
            "test": ["go", "test", "./query0"],
            "link": ["go", "build", "-ldflags", f"-X main.stamp={mark}", "-o", self.binary, "."],
        }.get(scenario, ["go", "build", "-o", self.binary, "."])

        return self.run(*command)


def differ(a, b):
    """Whether samples a and b differ, by a two-sided Mann-Whitney test at 5%."""
    ranks = sorted([(v, 0) for v in a] + [(v, 1) for v in b])
    total, i = 0.0, 0

    while i < len(ranks):
        j = i
        while j < len(ranks) and ranks[j][0] == ranks[i][0]:
            j += 1

        total += sum((i + j + 1) / 2 for k in range(i, j) if ranks[k][1] == 0)
        i = j

    u = total - len(a) * (len(a) + 1) / 2
    mean, spread = len(a) * len(b) / 2, math.sqrt(len(a) * len(b) * (len(a) + len(b) + 1) / 12)

    return abs(u - mean) - 0.5 > 1.96 * spread


def median(samples, unit):
    return statistics.median(s[unit] for s in samples)


def spread(samples, unit):
    """Half of the range between the quartiles, in percent of the median."""
    values = [s[unit] for s in samples]
    if len(values) < 4:
        return 0.0

    low, _, high = statistics.quantiles(values, n=4)

    return 50 * (high - low) / statistics.median(values)


def report(scenario, apps, base):
    print(f"\n## {SCENARIOS[scenario]} ({len(base.samples[scenario])} runs)\n")
    print("| Application | Wall | CPU | CPU against the base | Peak memory | Functions | Compiled size |")
    print("| --- | --: | --: | --: | --: | --: | --: |")

    for a in apps:
        s = a.samples[scenario]
        cpu = [x[1] for x in s]
        was = [x[1] for x in base.samples[scenario]]

        if a is base:
            change = ""
        elif differ(cpu, was):
            by = median(s, 1) - median(base.samples[scenario], 1)
            change = f"{by * 1000:+.0f} ms"
        else:
            change = "no difference"

        print(
            f"| {a.name} | {median(s, 0):.2f} s ±{spread(s, 0):.0f}% | {median(s, 1):.2f} s ±{spread(s, 1):.0f}% "
            f"| {change} | {median(s, 2):.0f} MB | {a.functions:,} | {a.archives / 1e6:.1f} MB |"
        )


def per_unit(scenario, apps, base):
    """What one more model, field or query costs, and whether it costs more when there are many."""
    lines = []

    for factor in FACTORS:
        if not isinstance(getattr(App(), factor), int):
            continue

        levels = {getattr(a.app, factor): a for a in apps if a.name.startswith(f"{factor}=")}
        if not levels:
            continue

        levels[getattr(base.app, factor)] = base
        points = sorted((n, median(a.samples[scenario], 1) * 1000, a.functions) for n, a in levels.items())
        (first, cpu0, f0), (last, cpu1, f1) = points[0], points[-1]
        each = (cpu1 - cpu0) / (last - first)
        steps = [(b[1] - a[1]) / (b[0] - a[0]) for a, b in itertools.pairwise(points)]
        grows = len(steps) > 1 and steps[-1] > 1.5 * max(steps[0], 0) and differ(
            [x[1] for x in levels[last].samples[scenario]], [x[1] for x in levels[points[-2][0]].samples[scenario]]
        )
        lines.append(
            f"- {factor}: {each:+.1f} ms of CPU and {(f1 - f0) / (last - first):+.0f} functions for each, from {first} to {last}"
            + (f". FASTER THAN LINEAR: {steps[0]:.1f} ms for each at first, {steps[-1]:.1f} at the end" if grows else "")
        )

    if lines:
        print(f"\nFor each unit, {SCENARIOS[scenario]}:\n\n" + "\n".join(lines))


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("factors", nargs="*", help="the factors to vary, or none for all: " + ", ".join(FACTORS))
    parser.add_argument("--runs", type=int, default=10)
    parser.add_argument("--cold-runs", type=int, default=5)
    parser.add_argument("--scenarios", default="model", help="all, or some of " + ",".join(SCENARIOS))
    parser.add_argument("--combine", action="append", default=[], help="an application with several changes, as models=50,query=joins")
    parser.add_argument("--ant", action="append", default=[], metavar="NAME=DIR", help="another ant to build the same applications with")
    parser.add_argument("--work", help="where to write the applications, which are kept")
    parser.add_argument("--out", help="a file for the samples, in the format of benchstat")
    args = parser.parse_args()
    sys.stdout.reconfigure(encoding="utf-8")

    unknown = [f for f in args.factors if f not in FACTORS and f != "none"]
    if unknown:
        parser.error(f"no factor {', '.join(unknown)}; there are {', '.join(FACTORS)}")

    scenarios = list(SCENARIOS) if args.scenarios == "all" else args.scenarios.split(",")
    wanted = args.factors or list(FACTORS)
    apps = [("base", App(), ROOT), ("same", App(), ROOT), ("no ORM", App(orm="sql"), ROOT), ("Bun", App(orm="bun"), ROOT)]

    for name, value in [(f, v) for f in FACTORS if f in wanted for v in FACTORS[f]]:
        apps.append((f"{name}={value}", dataclasses.replace(App(), **{name: value}), ROOT))

        if name in ("models", "queries", "query"):
            apps.append((f"Bun, {name}={value}", dataclasses.replace(App(orm="bun"), **{name: value}), ROOT))

    for combined in args.combine:
        changes = dict(c.split("=", 1) for c in combined.split(","))
        changes = {k: type(getattr(App(), k))(v) for k, v in changes.items()}
        apps.append((combined, dataclasses.replace(App(), **changes), ROOT))
        apps.append((f"Bun, {combined}", dataclasses.replace(App(orm="bun"), **changes), ROOT))

    for other in args.ant:
        name, at = other.split("=", 1)
        apps += [(f"{n} ({name})", a, os.path.abspath(at)) for n, a, _ in apps if a.orm == "ant" and n != "same" and "(" not in n]

    # The modules ant and its comparison already use, so that no other version is measured.
    versions = {}

    for mod in ("go.mod", "tools/compare/go.mod"):
        with open(os.path.join(ROOT, mod), encoding="utf-8") as f:
            versions.update(re.findall(r"^\s*(?:require )?([\w./-]+\.[\w./-]+) (v\S+)", f.read(), re.M))

    work = args.work or tempfile.mkdtemp(prefix="ant-build-")
    print(f"{len(apps)} applications in {work}", file=sys.stderr)

    # Only setting up runs in parallel. What is measured runs alone.
    first = Built(*apps[0][:2], work, apps[0][2], versions, None)

    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        built = [first, *pool.map(lambda a: Built(*a[:2], work, a[2], versions, first.cache), apps[1:])]

    for a in built:
        print(f"  {a.name}: {a.functions} functions", file=sys.stderr)

    lines = []

    for scenario in scenarios:
        runs = args.cold_runs if scenario == "cold" else args.runs

        for a in built:
            a.samples[scenario] = []

        # The first turn is a warm-up. A cold build has nothing to warm.
        for turn in range(0 if scenario != "cold" else 1, runs + 1):
            for a in built if turn % 2 else reversed(built):
                used = a.sample(scenario, turn)
                if turn == 0:
                    continue

                a.samples[scenario].append(used)
                name = a.name.replace(" ", "_")
                lines.append(f"Benchmark{scenario.capitalize()}/{name} 1 {used[0]:.4f} sec/op {used[1]:.4f} cpu-sec/op {used[2]:.1f} peak-MB")

            print(f"  {scenario}: turn {turn} of {runs}", file=sys.stderr)

        report(scenario, built, built[0])
        per_unit(scenario, built, built[0])

    if args.out:
        write(os.path.abspath(args.out), "\n".join(lines) + "\n")

    if not args.work:
        shutil.rmtree(work, ignore_errors=True)


if __name__ == "__main__":
    main()
