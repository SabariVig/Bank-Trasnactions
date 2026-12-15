.DEFAULT_GOAL := help
CGO_ENABLED ?= 0

.PHONY: help run db-up db-down test vet build

help:
	@printf '%s\n' 'make run      Start PostgreSQL and run the API' \
		'make db-up    Start PostgreSQL and wait until it is healthy' \
		'make db-down  Stop the PostgreSQL container' \
		'make test     Run Go tests' \
		'make vet      Run go vet' \
		'make build    Build the API binary'

run: db-up
	CGO_ENABLED=$(CGO_ENABLED) go run ./cmd/api

db-up:
	docker compose up -d --wait postgres

db-down:
	docker compose down

test:
	go test ./...

vet:
	go vet ./...

build:
	CGO_ENABLED=$(CGO_ENABLED) go build -o bank-api ./cmd/api
