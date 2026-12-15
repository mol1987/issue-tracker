export PGDATA := $(CURDIR)/.postgres
export PGHOST := $(PGDATA)
export PGPORT := 5432
export PGUSER := $(shell id -un)
export PGDATABASE := issue_tracker

.PHONY: db-up db-down db-shell db-test

db-up:
	@test -f "$$PGDATA/PG_VERSION" || initdb --auth-local=peer --auth-host=reject --encoding=UTF8 --locale=C
	@pg_isready -q -d postgres || pg_ctl status >/dev/null || pg_ctl -l "$$PGDATA/server.log" -o "-c listen_addresses='' -k ." -w start
	@psql -X -v ON_ERROR_STOP=1 -d postgres -Atc "SELECT 1 FROM pg_database WHERE datname = 'issue_tracker'" | grep -qx 1 || createdb issue_tracker
	psql -X -v ON_ERROR_STOP=1 -f db/schema.sql

db-shell: db-up
	psql

db-test: db-up
	psql -X -v ON_ERROR_STOP=1 -f db/test.sql

db-down:
	pg_ctl -w stop

.PHONY: build serve test

build: bin/tracker

bin/tracker: $(shell find cmd internal -name '*.go' ! -name '*_test.go') go.mod go.sum
	go build -o $@ ./cmd/tracker

serve: build db-up
	./bin/tracker serve

test: db-test
	TRACKER_TEST_DB=1 go test -count=1 ./...
