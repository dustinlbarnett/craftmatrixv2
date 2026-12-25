.PHONY: check check-db lint-specs

check:
	@test -z "$$(gofmt -l .)" || { echo "Run gofmt on:"; gofmt -l .; exit 1; }
	go vet ./...
	go build ./...
	go test -race ./...

# Needs an empty PostgreSQL 16 database in DATABASE_URL.
check-db:
	@test -n "$(DATABASE_URL)" || { echo "Set DATABASE_URL to an empty database"; exit 1; }
	set -e; for f in contracts/db/[0-9]*.sql contracts/db/constraints_test.sql; do \
		psql "$(DATABASE_URL)" -qAt -o /dev/null -v ON_ERROR_STOP=1 -f $$f; done

lint-specs:
	npx --yes @redocly/cli@2.99.0 lint contracts/*.yaml \
		--skip-rule security-defined --skip-rule info-license --skip-rule operation-4xx-response
