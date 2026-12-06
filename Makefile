GO ?= go

compose-up:
	docker compose -f compose.local.yaml up -d --wait postgres
compose-down:
	docker compose -f compose.local.yaml down
compose-logs:
	docker compose -f compose.local.yaml logs --follow postgres
migrateup:
	@test -n "$(DB_SOURCE)" || (echo "DB_SOURCE is required" && exit 1)
	migrate -path db/migration -database "$(DB_SOURCE)" up
migration-check:
	./scripts/check-migrations.sh
sqlc:
	sqlc generate
generated-check:
	./scripts/check-generated.sh
format:
	gofmt -w $$(find . -path './.local' -prune -o -type f -name '*.go' -print)
format-check:
	test -z "$$(gofmt -l $$(find . -path './.local' -prune -o -type f -name '*.go' -print))"
vet:
	$(GO) vet ./...
test:
	$(GO) test -count=1 ./...
test-race:
	$(GO) test -race -count=1 -timeout=300s ./...
test-invariants:
	./scripts/test-financial-invariants.sh
ci: format-check vet generated-check migration-check test-invariants test-race
.PHONY: compose-up compose-down compose-logs migrateup migration-check sqlc generated-check format format-check vet test test-race test-invariants ci
