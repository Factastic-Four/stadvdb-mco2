COMPOSE ?= docker compose -f deploy/docker-compose.yml

-include .env
export

.PHONY: setup nuke up down logs fmt vet test load-sample run-tests

setup:
	go run ./cmd/dev setup

nuke:
	go run ./cmd/dev nuke

up:
	$(COMPOSE) up -d --build --wait

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test ./...

load-sample:
	go run ./cmd/loadsample

run-tests:
	go run ./cmd/testrunner
