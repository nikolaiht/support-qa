.PHONY: build test test-mongo lint up down judge judge-stub label calibrate calibrate-human report serve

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

# The API key comes from the environment, or else from the macOS Keychain
# item created with: security add-generic-password -a "$$USER" -s support-qa-anthropic -w
judge: up
	@ANTHROPIC_API_KEY="$${ANTHROPIC_API_KEY:-$$(security find-generic-password -s support-qa-anthropic -w 2>/dev/null)}" \
		go run ./cmd/support-qa judge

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
