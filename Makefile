GO_VERSION       := 1.23.6
TEMPL_VERSION    := v0.3.833
SQLC_VERSION     := v1.28.0
GOOSE_VERSION    := v3.24.1
TAILWIND_VERSION := v4.0.9

.PHONY: css templ build test vet tidy run tools

css:
	tailwindcss -i internal/web/assets/input.css -o internal/web/assets/app.css --minify

templ:
	templ generate

tidy:
	go mod tidy

vet:
	go vet ./...

test:
	go test -v -race -count=1 ./...

build:
	go build -o bin/trudesk-server ./cmd/server

run:
	go run ./cmd/server

tools:
	go install github.com/a-h/templ/cmd/templ@$(TEMPL_VERSION)
	go install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
	go install github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION)
