COMPOSE ?= docker compose -f deploy/docker-compose.yml

-include .env
export

.PHONY: setup nuke demo build-linux up down logs fmt vet test load-sample run-tests

setup:
	go run ./cmd/dev setup

nuke:
	go run ./cmd/dev nuke

demo:
	go run ./cmd/dev demo

build-linux:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
		-o bin/node-linux-amd64 ./cmd/node
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
		-o bin/loadsample-linux-amd64 ./cmd/loadsample
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
		-o bin/dev-linux-amd64 ./cmd/dev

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
