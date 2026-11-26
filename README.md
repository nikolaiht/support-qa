# support-qa

A Go service that scores customer-support conversations, chat and transcribed phone calls, against a versioned quality rubric with an LLM judge. It turns the results into scores, trends and coaching notes, and measures how far the judge can be trusted.

It is a standalone project built on synthetic data: 40 fictional conversations from a food and grocery delivery platform (late deliveries, missing and damaged items, refunds). There is no real customer data in it.

```
conversations.jsonl ──► worker pool ──► judge ──► Claude (structured output)
                         (bounded,        │
                          per-call        ├─ validate answer against the rubric schema
                          deadlines)      ├─ verify every quote verbatim in the cited turn
                                          ▼
                                       MongoDB ──► report · dashboard · calibration
```

## What it does

- **Versioned rubric in code.** Five criteria: order verification, empathy, refund policy, resolution and tone. Each one states when it passes, fails or does not apply, and whose words count as evidence. The refund policy is part of the rubric. A test pins the rubric's content hash, so a released rubric cannot change silently: a change becomes v2.
- **Structured judge.** One Claude call per conversation, constrained to a JSON schema generated from the rubric, and validated again in Go. Each criterion gets pass, fail or not applicable, with a rationale and quotes as evidence.
- **Failures are named, never scored.** `invalid_response`, `refused`, `truncated` and `provider_error` are outcomes in their own right. They are counted and retried, and they never become a zero.
- **Evidence must be verbatim.** A finding whose quote is not found word for word in the cited turn, comes from the wrong speaker, or is too short to prove anything, is kept as `discarded` and left out of every pass rate.
- **Calibration.** The judge's verdicts are compared with reference labels per criterion: agreement, Cohen's kappa, confusion matrices, and every disagreement with the judge's rationale. A blind labeling CLI is included for human labels.
- **Insights.** Pass rates per criterion, channel and topic, weekly trends, and the lowest-scoring conversations with coaching notes. Available as a CLI report, a JSON API and a small dashboard.

## Idiomatic Go, in short

- A worker pool over channels caps concurrent model calls. Every judgement has its own `context` deadline, and the SDK retries 429 and 5xx with backoff.
- Clean shutdown on SIGINT and SIGTERM: dispatching stops, in-flight calls get a grace period to finish and be saved, and nothing that was cut off is recorded as a failure. Runs are idempotent upserts keyed on conversation, rubric and model, so an interrupted run resumes where it stopped.
- Small, consumer-defined interfaces: `llm.Provider` (two methods) for the model and `store.Store` for persistence. The tests use a scripted fake that records peak concurrency. An offline `stub` provider runs the whole pipeline without an API key.
- Explicit error handling with wrapped errors, and permanent errors (400, 401, 404) told apart from transient ones.
- Structured logging with `log/slog`: text in a terminal, JSON in the container.
- Table-driven tests throughout, run with `-race`. The MongoDB store passes the same contract test as the in-memory store, against a real MongoDB in CI.

Design decisions and alternatives are in [RFC 0001](docs/rfc/0001-llm-judge-for-support-conversations.md).

## Calibration results

RESULTS_PLACEHOLDER

## Run it

Requirements: Go 1.27, Docker (for MongoDB) and an Anthropic API key for the real judge.

```bash
cp .env.example .env          # add ANTHROPIC_API_KEY (git ignores .env)
make up                       # MongoDB in Docker
make judge                    # judge data/conversations.jsonl with Claude
make report                   # scores per criterion, channel and week
make serve                    # dashboard on http://localhost:8080
make calibrate                # writes reports/calibration-v1.md
```

Without an API key, `make judge-stub` runs the same pipeline with the offline stub provider. Its results are stored under the model name `stub` and never mix with real ones. Read them with `-provider stub`.

Commands and flags:

```
support-qa judge      -concurrency 4 -call-timeout 3m -grace 30s [-force] [-limit N] [-effort medium]
support-qa label      -labeler <name>                       blind labeling, resumable
support-qa calibrate  -labels <file> [-out report.md]
support-qa report     [-json]
support-qa serve      -addr :8080
support-qa export     -out evaluations.jsonl
```

Development:

```bash
make test        # go vet + go test -race
make test-mongo  # store contract tests against the compose MongoDB
make lint        # golangci-lint (config in .golangci.yml)
docker compose up --build dashboard
```

CI (`.github/workflows/ci.yml`) runs vet, the tests with a MongoDB service container, an offline end-to-end run, golangci-lint and the Docker build.

## Layout

```
cmd/support-qa/          CLI: judge, label, calibrate, report, serve, export
internal/conversation/   conversation model, JSONL loading, indexed transcripts
internal/rubric/         versioned rubric and refund policy, pinned fingerprints
internal/judge/          prompt, response schema, validation, evidence checks, stub
internal/llm/            provider interface and test fake
internal/llm/anthropic/  Claude Messages API with structured outputs
internal/pipeline/       worker pool, deadlines, graceful shutdown, resume
internal/store/          MongoDB and in-memory stores, shared contract test
internal/insights/       pass rates, breakdowns, weekly trends, coaching list
internal/calibration/    labels, Cohen's kappa, confusion matrices, report, labeling CLI
internal/web/            dashboard and JSON API
data/                    synthetic conversations and reference labels
docs/rfc/                design RFC
reports/                 calibration report and evaluation export
```

## Data

`data/conversations.jsonl` holds 40 synthetic conversations: 24 chat and 16 phone, over seven weeks in October and November 2026. The phone conversations are written like speech-to-text output, with fillers, false starts and misrecognised words. The set mixes well-handled, mixed and poorly handled conversations, with edge cases such as compensation beyond policy, a needless photo demand, a correctly declined late claim, an abusive customer, and a call that drops mid-conversation.

Each conversation has a `design_note`, hidden from the judge and from the labeling CLI. `data/reference/design-intent.jsonl` holds the verdicts each conversation was written to have. These are the reference labels for calibration. They show whether the judge recovers the behaviour that was deliberately put into the data. They are not a substitute for human labels on real conversations. `support-qa label` produces those.
