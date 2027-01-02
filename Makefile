# Empty starts every database. Use make db-up DATABASES=postgres for just one.
DATABASES ?=
ALL_DATABASES := postgres,mysql,mariadb,sqlite,sqlserver
# TESTS picks the packages the database targets run, as CI does to split them
# into shards, such as TESTS=./tests/matrix. Left empty, test-pg and
# test-integration run every package under tests, and the targets of the other
# databases run DIALECT_TESTS, the packages that reach a database: through
# internal/testdb, or the feature examples' fixture and probekit.
TESTS ?=
DIALECT_TESTS = $(shell go list -f '{{.ImportPath}} {{join .TestImports " "}} {{join .XTestImports " "}}' ./tests/... | awk '/internal\/testdb|tests\/features\/(fixture|value_handling\/probekit)/ {print $$1}')

# PARALLEL is how many tests of a package run at once. Each test has a database
# of its own and mostly waits on it, so more than the CPUs pays.
PARALLEL ?= 8

# integration runs the database tests on the packages given, unless TESTS says
# otherwise.
integration = go test -count=1 -parallel $(PARALLEL) $(TESTFLAGS) $(cover_flags) $(or $(TESTS),$(1))
MODULES := . tools/antvet tools/antfmt tools/antnew tools/compare contrib/otel anttest/containers tests/drivers
NESTED_MODULES := $(filter-out .,$(MODULES))

.PHONY: build tidy deps bench budgets bench-compare bench-build test test-modules cover cover-modules lint vet govet layout golangci golangci-modules staticcheck fmt db-up db-down dialect-tests test-integration test-pg test-mysql test-mariadb test-sqlite test-mssql

build:
	@for module in $(MODULES); do (cd $$module && go build -o /dev/null ./...) || exit 1; done

tidy:
	@for module in $(MODULES); do (cd $$module && go mod tidy) || exit 1; done

# deps checks every module for vulnerabilities that its code reaches, which
# fails, then lists direct dependencies with a newer version, which does not.
GOVULNCHECK ?= go run golang.org/x/vuln/cmd/govulncheck@latest

deps:
	@for module in $(MODULES); do (cd $$module && $(GOVULNCHECK) ./...) || exit 1; done
	@for module in $(MODULES); do \
		out=$$(cd $$module && go list -u -m -f '{{if and .Update (not .Indirect) (not .Replace)}}{{.Path}} {{.Version}} -> {{.Update.Version}}{{end}}' all) || exit 1; \
		printf '%s\n' "$$out" | sed -n "s|^.|$$module: &|p"; \
	done

# TESTFLAGS passes flags through, as CI does with make test TESTFLAGS="-v -race -failfast".
TESTFLAGS ?=

# COVER=1 makes the test targets write a coverage profile, as CI does to upload
# it. The tests live in tests/, outside the packages they exercise, so
# -coverpkg names the root module's packages or the root would show almost
# nothing. -covermode=atomic is needed under -race. COVERPROFILE is where the
# profile goes; the nested modules write coverage.txt in their own directory.
COVER ?=
COVERPROFILE ?= coverage.txt
COVERFLAGS = -coverpkg=github.com/skudra-go/ant/... -covermode=atomic
cover_flags = $(if $(COVER),$(COVERFLAGS) -coverprofile=$(COVERPROFILE))
module_cover_flags = $(if $(COVER),-covermode=atomic -coverprofile=coverage.txt)

# PACKAGES picks what make test and make golangci run on in the root module, as
# CI does to split them across runners. Left at ./..., they also cover the nested
# modules (test-modules, golangci-modules), since ./... stops at them.
PACKAGES ?= ./...

test:
	go test -parallel $(PARALLEL) $(TESTFLAGS) $(cover_flags) $(PACKAGES)
	$(if $(filter ./...,$(PACKAGES)),@$(MAKE) --no-print-directory test-modules)

# test-modules runs the tests of the nested modules.
test-modules:
	@for module in $(NESTED_MODULES); do (cd $$module && go test $(TESTFLAGS) $(module_cover_flags) ./...) || exit 1; done

# COVER_DATABASES are the databases make cover runs besides PostgreSQL. CI
# measures them all, as COVER_DATABASES="sqlite mysql mariadb sqlserver" does.
COVER_DATABASES ?= sqlite

# cover measures coverage with the PostgreSQL tests and those of COVER_DATABASES,
# writes it to coverage.txt and prints the total and each package's share. The
# PostgreSQL run takes every package, unit tests included, as CI's postgres job
# does, but the probes, which have a job of their own. It starts no database: run
# make db-up DATABASES=postgres first, as for test-pg. Where two runs cover the
# same block, the higher count wins. Open the result with
# go tool cover -html=coverage.txt.
cover:
	$(MAKE) --no-print-directory test-pg COVER=1 COVERPROFILE=coverage-postgres.txt \
		TESTS="$$(go list ./... | grep -v /tests/features/value_handling/probes/ | tr '\n' ' ')"
	@for db in $(COVER_DATABASES); do \
		$(MAKE) --no-print-directory test-$$(echo $$db | sed 's/sqlserver/mssql/') COVER=1 COVERPROFILE=coverage-$$db.txt || exit 1; \
	done
	@{ echo "mode: atomic"; \
		awk 'FNR > 1 { k = $$1 " " $$2; if (!(k in c) || $$3 > c[k]) c[k] = $$3 } END { for (k in c) print k, c[k] }' \
			$(foreach db,postgres $(COVER_DATABASES),coverage-$(db).txt) | sort; \
	} > coverage.txt
	@awk 'NR > 1 { split($$1, f, ":"); d = f[1]; sub("/[^/]*$$", "", d); all[d] += $$2; if ($$3 > 0) hit[d] += $$2 } \
		END { for (d in all) printf "%-70s %5.1f%%\n", d, 100 * hit[d] / all[d] }' coverage.txt | sort
	@go tool cover -func=coverage.txt | tail -n 1

# cover-modules writes coverage.txt in each nested module, as CI uploads them.
cover-modules:
	@$(MAKE) --no-print-directory test-modules COVER=1

bench:
	go test -run '^$$' -bench . -benchtime 2s ./tests/benchmarks/

# budgets holds hot paths to a number of allocations. They skip under -race and
# coverage, which change the numbers, so CI runs them here, with neither.
budgets:
	go test -count=1 -run Budgets -v ./tests/benchmarks

# bench-compare runs the benchmarks that need no database on this tree and on
# BASE, and fails if one got worse. It takes a few minutes: leave the machine be.
BASE ?= origin/main
bench-compare:
	python3 .github/scripts/bench_compare.py $(BASE)

# bench-build measures what ant adds to the build of an application, one factor at a
# time, next to Bun and to no ORM. ARGS picks the factors and the scenarios, as in
# ARGS="models query" and ARGS="--scenarios all none". Leave the machine be.
bench-build:
	python3 .github/scripts/bench_build.py $(ARGS)

# fmt lays the code out, in two rounds because one tool's line breaks can give the
# other something to do. lint fails on anything fmt would change.
fmt:
	@for round in 1 2; do \
		go run -C tools/antfmt . $(CURDIR) || exit 1; \
		for module in $(MODULES); do (cd $$module && golangci-lint run --fix ./...) || exit 1; done; \
	done

# ANTVET is where lint builds the analyzer, out of the source tree.
ANTVET := $(subst \,/,$(shell go env GOCACHE))/antvet-lint$(shell go env GOEXE)

# lint is vet, golangci and staticcheck. CI runs vet first, as it takes the
# least time, and golangci and staticcheck once it passes, beside the tests.
lint: vet golangci staticcheck

# vet is go vet and antvet, then layout. CI runs the two as separate steps, so the
# failing step's name says which one failed.
vet: govet layout

govet:
	go vet ./...
	go build -C tools/antvet -o $(ANTVET) ./cmd/antvet
	go vet -vettool=$(ANTVET) ./...

# layout fails on any file make fmt would change, and prints the change as a diff.
layout:
	go run -C tools/antfmt . -l -d $(CURDIR)

golangci:
	golangci-lint run $(PACKAGES)
	$(if $(filter ./...,$(PACKAGES)),@$(MAKE) --no-print-directory golangci-modules)

# golangci-modules lints the nested modules.
golangci-modules:
	@for module in $(NESTED_MODULES); do (cd $$module && golangci-lint run ./...) || exit 1; done

staticcheck:
	staticcheck ./...

db-up:
	docker compose up -d --wait $(DATABASES)

db-down:
	docker compose down -v

# dialect-tests prints DIALECT_TESTS, which CI splits into shards.
dialect-tests:
	@printf '%s\n' $(DIALECT_TESTS)

test-integration:
	ANT_TEST_DATABASES=$(ALL_DATABASES) $(call integration,./tests/...)

test-pg:
	ANT_TEST_DATABASES=postgres $(call integration,./tests/...)

test-mysql:
	ANT_TEST_DATABASES=mysql $(call integration,$(DIALECT_TESTS))

test-mariadb:
	ANT_TEST_DATABASES=mariadb $(call integration,$(DIALECT_TESTS))

test-sqlite:
	ANT_TEST_DATABASES=sqlite $(call integration,$(DIALECT_TESTS))

test-mssql:
	ANT_TEST_DATABASES=sqlserver $(call integration,$(DIALECT_TESTS))
