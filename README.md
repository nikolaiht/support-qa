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
- **Evidence must be verbatim.** A finding whose quote is not found word for word in the cited turn, at word boundaries, or comes from a speaker the criterion does not allow, is kept as `discarded` and left out of every pass rate. A verbatim quote too short to prove anything (a customer's "ok") is set aside, and the finding stands only if a real quote remains.
- **Judges never mix.** Every evaluation records its judge: rubric version, prompt fingerprint (instructions, rendering and response schema), model and settings. Reports read exactly one judge, so changing the prompt or the effort level starts a new series instead of blending into the old one.
- **Calibration.** The judge's verdicts are compared with reference labels per criterion: agreement, Cohen's kappa, confusion matrices, and every disagreement with the judge's rationale. A blind labeling CLI is included for human labels.
- **Insights.** Pass rates per criterion, channel and topic, weekly trends, and the lowest-scoring conversations with coaching notes. Available as a CLI report, a JSON API and a small dashboard.

## Idiomatic Go, in short

- A worker pool over channels caps concurrent model calls. Every judgement has its own `context` deadline, each HTTP attempt has a shorter one, and the SDK retries 429, 5xx and stalled attempts with backoff.
- Clean shutdown on SIGINT and SIGTERM. Dispatching stops at once, and in-flight calls get a grace period to finish. Every result that comes back is saved on its own deadline, because the call has been paid for. Nothing that was cut off is recorded as a failure, and a second Ctrl-C exits immediately. The dashboard drains in-flight requests before it stops.
- Idempotent runs: evaluations are upserts keyed on conversation and judge. Resume skips what is already scored, using one query. `-force` re-judges, but never replaces a scored result with a failure from, say, an API outage.
- Errors are wrapped explicitly. Permanent provider errors (400, 401, 404, an invalid setting) stop the run and exit non-zero instead of recording 40 identical failures. Transient errors become a retried outcome.
- Interfaces are declared by the packages that use them: `pipeline.Evaluator` and `pipeline.Store`, `web.Lister`, and the two-method `llm.Provider`. The tests use a scripted fake provider that records peak concurrency. An offline `stub` provider runs the whole pipeline without an API key.
- Structured logging with `log/slog`: text in a terminal, JSON in the container.
- Table-driven tests throughout, run with `-race`. Shutdown tests use `testing/synctest`, so they are deterministic and do not sleep. The MongoDB store passes the same contract test as the in-memory store, as a full round trip with `reflect.DeepEqual`, against a real MongoDB in CI.

Design decisions and alternatives are in [RFC 0001](docs/rfc/0001-llm-judge-for-support-conversations.md).

## Calibration results

Judge: `claude-opus-5-5`, settings `effort=medium max_tokens=16000`, rubric `v1-70670079917d`, prompt `p1-37ab4c0a6e19`. Full report: [reports/calibration-v1.md](reports/calibration-v1.md). Raw evaluations, including the model's answers: [reports/evaluations-v1.jsonl](reports/evaluations-v1.jsonl).

| Criterion | Agreement with reference | Cohen's kappa |
|---|---:|---:|
| order_verification | 98% | 0.96 |
| empathy | 100% | 1.00 |
| refund_policy | 100% | 1.00 |
| resolution | 98% | 0.92 |
| tone | 92% | 0.76 |
| **mean of criteria** | **98%** | **0.93** |

- **Outcomes:** 40 of 40 conversations scored. No invalid responses, refusals or truncations.
Kappa is the mean of the per-criterion kappas. Pooling all 200 verdicts into one matrix gives 0.95, but that number is inflated by the criteria's different base rates, so the report leads with the mean.

- **Outcomes:** 40 of 40 conversations scored. No invalid responses, refusals or truncations.
- **Evidence checks:** no verdict was discarded in this run. In an earlier run the check did its job: the judge quoted an agent's refund sentence correctly but cited turn 5, while the sentence is in turn 3, and that finding was discarded. A customer's one-word "unbelievable" was set aside as evidence, and the finding stood on its other quotes.
- **Stability:** three full runs gave the same verdict on 199 of 200 criteria. The one that flipped (tone in `conv-015`, pass once and fail twice) is also one of the disagreements below. Instability concentrates on borderline cases, which is where a production setup would take the majority of several runs, or send the case to a human.
- **Cost and latency:** USD 0.95 for 40 conversations, a little over 2 cents each. The rubric and policy are served from the prompt cache after the first calls. Latency per conversation was 8.8 s at the median and 11.1 s at p90. The whole run took 90 s with 4 workers.

**What the disagreements say.** Every disagreement was read against the transcript. None is a judge failure in the sense of invented evidence. They point at the rubric:

- *Tone* (`conv-005`, `conv-012`, `conv-015`). The judge failed agents who stayed polite but brushed off a reasonable objection ("I'm afraid that's the process", "otherwise the refund may be reversed"). The reference passed them on wording. The rubric does not say whether "dismissive" covers polite non-engagement. Rubric v2 should either make it explicit or split tone into *courteous wording* and *engages with the customer's objection*.
- *Order verification* (`conv-021`). The reference treated opening an investigation as "no action on an order". The judge treated it as an action, preceded by a correct verification. v2 should define what counts as acting on an order.
- *Resolution* (`conv-026`). The agent refused one item, and the judge found no concrete next step for it. The reference counted the explained refusal as resolved. v2 should state whether a clearly explained refusal closes a claim.

The reference labels stay as designed, unchanged after the judge's output had been seen, so the measurement is not tuned to the judge.

**Limits of this measurement.** The conversations were written, with LLM assistance, to show each behaviour clearly, and the judge belongs to the same model family. This agreement is therefore an upper bound and a regression baseline, not evidence of production accuracy. Real conversations are messier. Before scores are shown to anyone, the judge needs calibrating against human labels on real transcripts (`support-qa label`, then `make calibrate-human`). The rollout plan is in the RFC.

**Insights from the scored data.** Refund policy is the weakest criterion (43% pass): agents exceed policy, demand photos the policy does not require, or state the wrong refund timeline. Empathy improved from October to November, from 40–60% to 75–83% weekly. That trend was deliberately built into the synthetic data, and the pipeline recovers it.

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
