.PHONY: build test lint gen-docs package

build:
	go build -o ipwho-integration-cloudquery .

test:
	go test -race -timeout 3m ./...

lint:
	@golangci-lint run --timeout 10m

# docs/tables is generated from the table definition
gen-docs:
	go run ./internal/gendocs docs/tables

# usage: make package VERSION=v1.0.0   (needs a docs/ folder; see README "Publishing")
package:
	go run main.go package --docs-dir docs -m 'release $(VERSION)' $(VERSION) .
