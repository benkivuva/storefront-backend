.RECIPEPREFIX = >
.PHONY: test vet lint tidy fmt

test:
> go test -race -cover ./...

vet:
> go vet ./...

lint:
> golangci-lint run ./...

tidy:
> go mod tidy

fmt:
> gofmt -l -w .

up:
> docker compose up -d --wait

down:
> docker compose down

logs:
> docker compose logs -f --tail=100

MIGRATION_DATABASE_URL ?= postgres://storefront:storefront@localhost:5432/storefront?sslmode=disable

migrate-up:
> MIGRATION_DATABASE_URL=$(MIGRATION_DATABASE_URL) go run ./cmd/migrate up

migrate-down:
> MIGRATION_DATABASE_URL=$(MIGRATION_DATABASE_URL) go run ./cmd/migrate down

migrate-version:
> MIGRATION_DATABASE_URL=$(MIGRATION_DATABASE_URL) go run ./cmd/migrate version

test-int:
> go test -race -v ./test/integration/...

# Executable provider contract. Fixtures always run; SANDBOX=1 adds the
# credential-gated sandbox layer. No code changes are needed to go live.
PROVIDER ?=
SANDBOX ?= 0
test-contract:
> @if [ -z "$(PROVIDER)" ]; then echo "usage: make test-contract PROVIDER=paystack|daraja|mock [SANDBOX=1]"; exit 1; fi
> PROVIDER=$(PROVIDER) CONTRACT_SANDBOX=$(SANDBOX) go test -count=1 -v ./test/contract/...

test-contract-all:
> @set -e; for p in mock paystack daraja etims bigquery; do \
>   echo "== contract: $$p"; \
>   PROVIDER=$$p CONTRACT_SANDBOX=0 go test -count=1 ./test/contract/...; \
> done

# Security baseline. Override TRIVY/GITLEAKS when the binaries are not on PATH.
TRIVY ?= trivy
GITLEAKS ?= gitleaks
sec:
> go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0 -quiet -exclude-dir=.git -exclude-dir=.local ./...
> go run golang.org/x/vuln/cmd/govulncheck@v1.1.4 ./...
> $(TRIVY) fs --exit-code 1 --ignore-unfixed --severity HIGH,CRITICAL --scanners vuln .
> $(GITLEAKS) detect --source . --no-git --config .gitleaks.toml --redact --exit-code 1
> go test ./internal/adapter/http/... -run 'TestRouter_AuthzMatrix|TestAuthzMatrix_DocIsCurrent' -count=1


.PHONY: genkey
genkey:
> @if [ -f $(HOME)/.storefront-dev-key ]; then \
> echo "$(HOME)/.storefront-dev-key exists — not overwriting."; \
> echo "To regenerate: go run ./cmd/genkey -force -f $(HOME)/.storefront-dev-key"; \
> else \
> go run ./cmd/genkey -f $(HOME)/.storefront-dev-key; \
> fi
> @echo ""
> @echo "To use: source $(HOME)/.storefront-dev-key"
> @echo "Or add to .env: $$(cat $(HOME)/.storefront-dev-key)"
