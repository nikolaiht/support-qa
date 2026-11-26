.PHONY: build test test-mongo lint up down demo screenshot judge judge-stub label calibrate calibrate-human report serve export

LABELER ?= nikolai

# Local settings and secrets (ANTHROPIC_API_KEY) live in .env, which git
# ignores. Copy .env.example to .env to start. Values in .env win over
# variables set in the shell.
-include .env
export

# report, serve, calibrate and export read MongoDB by default. With
# EVALUATIONS=<file> they read a JSONL export instead and need no database:
#   make report EVALUATIONS=reports/evaluations-v1.jsonl
ifdef EVALUATIONS
SOURCE := -evaluations $(EVALUATIONS)
DB :=
else
SOURCE :=
DB := up
endif

build:
	go build -o bin/support-qa ./cmd/support-qa

test:
	go vet ./...
	go test -race ./...

# Runs the store contract tests against the compose database as well.
test-mongo: up
	SUPPORT_QA_TEST_MONGO_URI=mongodb://localhost:27017 go test -race -count=1 ./internal/store/...

lint:
	golangci-lint run ./...

up:
	docker compose up -d --wait mongo

down:
	docker compose down

# The dashboard with the published results, on http://localhost:8080. Needs
# only Go: no API key, no database.
demo:
	go run ./cmd/server

CHROME ?= /Applications/Google Chrome.app/Contents/MacOS/Google Chrome

# Regenerates the screenshot at the top of the README from the published
# results. Needs Google Chrome: set CHROME to its path on other systems.
screenshot:
	go build -o bin/server ./cmd/server
	bin/server -addr 127.0.0.1:8765 & trap "kill $$!" EXIT; \
	curl -fsS --retry 20 --retry-connrefused --retry-delay 1 -o /dev/null http://127.0.0.1:8765/healthz && \
	"$(CHROME)" --headless --hide-scrollbars --blink-settings=preferredColorScheme=1 \
		--force-device-scale-factor=2 --window-size=1280,900 \
		--screenshot=docs/screenshot.png http://127.0.0.1:8765/conversations/conv-001

judge: up
	go run ./cmd/support-qa judge $(ARGS)

# The whole pipeline with the offline stub provider. Its results are stored
# under the model name "stub". Read them with: make report ARGS="-model stub"
judge-stub: up
	go run ./cmd/support-qa judge -provider stub $(ARGS)

label:
	go run ./cmd/support-qa label -labeler $(LABELER)

# Reference labels: the verdicts each synthetic conversation was written to have.
calibrate: $(DB)
	go run ./cmd/support-qa calibrate $(SOURCE) -labels data/reference/design-intent.jsonl \
		-source "intended verdicts from the synthetic dataset design" -out reports/calibration-v1.md $(ARGS)

# The same report against your own blind labels from 'make label'.
calibrate-human: $(DB)
	go run ./cmd/support-qa calibrate $(SOURCE) -labels data/labels/$(LABELER).jsonl -out reports/calibration-v1-$(LABELER).md $(ARGS)

report: $(DB)
	go run ./cmd/support-qa report $(SOURCE) $(ARGS)

serve: $(DB)
	go run ./cmd/support-qa serve $(SOURCE) $(ARGS)

# Writes the evaluations that reports/ publishes.
export: $(DB)
	go run ./cmd/support-qa export $(SOURCE) -out reports/evaluations-v1.jsonl $(ARGS)
