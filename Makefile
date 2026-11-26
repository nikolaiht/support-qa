.PHONY: build test test-mongo lint up down judge judge-stub label calibrate calibrate-human report serve

LABELER ?= nikolai

# Local settings and secrets (ANTHROPIC_API_KEY) live in .env, which git
# ignores. Copy .env.example to .env to start. Values in .env win over
# variables set in the shell.
-include .env
export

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
	go run ./cmd/support-qa judge $(ARGS)

judge-stub: up
	go run ./cmd/support-qa judge -provider stub

label:
	go run ./cmd/support-qa label -labeler $(LABELER)

# Reference labels: the verdicts each synthetic conversation was written to have.
calibrate: up
	go run ./cmd/support-qa calibrate -labels data/reference/design-intent.jsonl \
		-source "intended verdicts from the synthetic dataset design" -out reports/calibration-v1.md

# The same report against your own blind labels from 'make label'.
calibrate-human: up
	go run ./cmd/support-qa calibrate -labels data/labels/$(LABELER).jsonl -out reports/calibration-v1-$(LABELER).md

report: up
	go run ./cmd/support-qa report

serve: up
	go run ./cmd/support-qa serve
