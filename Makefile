.PHONY: build test test-mongo lint up down judge judge-stub label calibrate report serve

LABELER ?= nikolai

build:
	go build -o bin/support-qa ./cmd/support-qa

test:
	go vet ./...
	go test -race ./...

# Runs the MongoDB store contract tests against the compose database.
test-mongo: up
	SUPPORT_QA_TEST_MONGO_URI=mongodb://localhost:27017 go test -race -count=1 ./internal/store/...

lint:
	golangci-lint run ./...

up:
	docker compose up -d --wait mongo

down:
	docker compose down

judge: up
	go run ./cmd/support-qa judge

judge-stub: up
	go run ./cmd/support-qa judge -provider stub

label:
	go run ./cmd/support-qa label -labeler $(LABELER)

calibrate: up
	go run ./cmd/support-qa calibrate -labels data/labels/$(LABELER).jsonl -out reports/calibration-v1.md

report: up
	go run ./cmd/support-qa report

serve: up
	go run ./cmd/support-qa serve
