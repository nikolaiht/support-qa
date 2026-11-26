# support-qa

[![A judged support conversation: the transcript with the judge's evidence highlighted, and beside it a verdict and a reason for each question](docs/screenshot.png)](https://support-qa-virid.vercel.app/conversations/conv-001)

One support conversation, as the judge reviewed it. The highlighted words are the quotes it gave as evidence: green where the agent passed a question, red where they failed one. Beside the transcript are the verdict and the reason for each question, and a note to the agent.

**Live demo: [support-qa-virid.vercel.app](https://support-qa-virid.vercel.app)**

[![ci](https://github.com/nikolaiht/support-qa/actions/workflows/ci.yml/badge.svg)](https://github.com/nikolaiht/support-qa/actions/workflows/ci.yml)

A Go service that scores customer-support conversations, chat and transcribed phone calls, against a versioned quality rubric with an LLM judge. It turns the results into scores, trends and coaching notes, and measures how far the judge can be trusted.

This is a demo project. I have built this kind of system before, in another language, and made this one to show how I would build it in Go. It has not run in production.

I built it in a short time with an AI coding assistant, which is why the first commits are large and close together. The domain knowledge, the design decisions and the review are mine.

It runs on synthetic data: 40 fictional conversations from a food and grocery delivery platform (late deliveries, missing and damaged items, refunds). There is no real customer data in it.

```
conversations.jsonl ──► worker pool ──► judge ──► Claude (structured output)
                         (bounded,        │
                          per-call        ├─ validate answer against the rubric schema
                          deadlines)      ├─ verify every quote verbatim in the cited turn
                                          ▼
                                       MongoDB ──► report · dashboard · calibration
```

## See it without an API key

The [live demo](https://support-qa-virid.vercel.app) is the Go service in this repository (`cmd/server`), deployed from `main`. The judged results are committed and built into it, so nothing has to be paid for or set up to run it yourself either:

```bash
make demo                                             # dashboard on http://localhost:8080; needs only Go
docker compose up --build dashboard                   # the same in a container; needs only Docker
make report EVALUATIONS=reports/evaluations-v1.jsonl  # the numbers in the terminal
make test                                             # go vet + go test -race
```

The dashboard has three kinds of page, all rendered by the Go service with `html/template` and no JavaScript:

- **What the judge found.** How the agents did on each question, the conversations most worth a talk with the agent, and every conversation.
- **One conversation.** The transcript with the judge's quotes marked where they were said, and the verdict and reason for each question beside it.
- **How far to trust it.** How often the judge agrees with the reference, question by question, in plain language, with the sample size in view.

To read instead of run: the [calibration report](reports/calibration-v1.md), the [raw evaluations](reports/evaluations-v1.jsonl) with the model's answers, and [RFC 0001](docs/rfc/0001-llm-judge-for-support-conversations.md) for the design decisions and the alternatives.

## What it does

- **Versioned rubric in code.** Five criteria: order verification, empathy, refund policy, resolution and tone. Each one states when it passes, fails or does not apply, and whose words count as evidence. The refund policy is part of the rubric. A test pins the rubric's content hash, so a released rubric cannot change silently: a change becomes v2.
- **Structured judge.** One Claude call per conversation, constrained to a JSON schema generated from the rubric, and validated again in Go. Each criterion gets pass, fail or not applicable, with a rationale and quotes as evidence.
- **Failures are named, never scored.** `invalid_response`, `refused`, `truncated` and `provider_error` are outcomes in their own right. They are counted and retried, and they never become a zero.
- **Evidence must be verbatim.** A finding whose quote is not found word for word in the cited turn, at word boundaries, or comes from a speaker the criterion does not allow, is kept as `discarded` and left out of every pass rate. A verbatim quote too short to prove anything (a customer's "ok") is set aside, and the finding stands only if a real quote remains.
- **Judges never mix.** Every evaluation records its judge: rubric version, prompt fingerprint (instructions, rendering and response schema), model and settings. Changing the prompt or the effort level therefore starts a new series instead of blending into the old one. A report reads exactly one judge: for this build's rubric and prompt, the only judge that has evaluations, or the default judge when several do. Flags choose another, and a choice that matches nothing or leaves several is an error that lists what is stored.
- **Calibration.** The judge's verdicts are compared with reference labels per criterion: agreement as a count with a 95% interval, Cohen's kappa, confusion matrices, and every disagreement with the judge's rationale. A blind labeling CLI is included for human labels.
- **Insights.** Pass rates per criterion, channel and topic, weekly trends, and the lowest-scoring conversations with coaching notes. Available as a CLI report, a JSON API and the dashboard.

## How it is built

- A worker pool over channels caps concurrent model calls. Every judgement has its own `context` deadline, each HTTP attempt has a shorter one, and the SDK retries 429, 5xx and stalled attempts with backoff.
- Clean shutdown on SIGINT and SIGTERM. Dispatching stops at once, and in-flight calls get a grace period to finish. Every result that comes back is saved on its own deadline, because the call has been paid for. Nothing that was cut off is recorded as a failure, and a second Ctrl-C exits immediately. The dashboard drains in-flight requests before it stops.
- Idempotent runs: evaluations are upserts keyed on conversation and judge. Resume skips what is already scored, using one query. `-force` re-judges. The store never replaces a scored result with an unscored one, and it checks that in the write itself, so an API outage or a second run at the same time cannot wipe results.
- Errors are wrapped explicitly. Permanent provider errors (400, 401, 403, 404, 422) stop the run and exit non-zero instead of recording 40 identical failures. Transient errors become a retried outcome. An interruption exits with 130, and any other failure is reported as itself.
- Small interfaces. The pipeline and the dashboard declare what they need (`pipeline.Evaluator`, `pipeline.Store`, `web.Reader`). The judge depends on the three-method `llm.Provider`, not on the SDK. `store.Store` is the contract that the MongoDB store and the in-memory store are both tested against.
- Structured logging with `log/slog`: text in a terminal, JSON in the container.
- The dashboard is `html/template` and inline SVG. A quote is marked in the transcript by the same function that verifies it (`judge.Locate`), so what is highlighted is exactly what was accepted as evidence. Text from conversations is escaped by the template engine and never treated as markup.
- Table-driven tests, run with `-race`. The concurrency and shutdown tests use `testing/synctest`, so they are deterministic and do not sleep. The stores share one contract test, which CI runs against a real MongoDB.
- The published numbers are tied to the data by tests. Every committed raw model answer is replayed through validation and the evidence checks, the calibration report is regenerated and compared with the committed one, and the table below is checked against both.

Three files show most of it: [`internal/pipeline/pipeline.go`](internal/pipeline/pipeline.go) (worker pool and shutdown), [`internal/judge/parse.go`](internal/judge/parse.go) (validation and evidence checks) and [`internal/calibration/agreement.go`](internal/calibration/agreement.go) (kappa and intervals).

## Calibration results

Read these numbers as a regression baseline, not as production accuracy. The conversations are synthetic, and the reference labels are the verdicts each conversation was written to have. The limits are spelled out below the table.

Judge: `claude-opus-5-5`, settings `effort=medium max_tokens=16000`, rubric `v1-70670079917d`, prompt `p1-37ab4c0a6e19`. Full report: [reports/calibration-v1.md](reports/calibration-v1.md). Raw evaluations, including the model's answers: [reports/evaluations-v1.jsonl](reports/evaluations-v1.jsonl).

| Criterion | Agreement with reference | 95% interval | Cohen's kappa |
|---|---:|---:|---:|
| order_verification | 39/40 (97.5%) | 87.1–99.6% | 0.96 |
| empathy | 40/40 (100.0%) | 91.2–100.0% | 1.00 |
| refund_policy | 40/40 (100.0%) | 91.2–100.0% | 1.00 |
| resolution | 39/40 (97.5%) | 87.1–99.6% | 0.92 |
| tone | 37/40 (92.5%) | 80.1–97.4% | 0.76 |
| **mean of criteria** | **195/200 (97.5%)** | | **0.93** |

Agreement and kappa are not the same thing. Agreement is the share of conversations where judge and reference gave the same verdict. Kappa corrects it for the agreement two raters would reach by chance, which matters because some criteria are mostly `pass`. The kappa in the last row is the mean of the per-criterion kappas. Pooling all 200 verdicts into one matrix gives 0.95, but that number is inflated by the criteria's different base rates, so the report leads with the mean.

The interval is the 95% Wilson score interval for agreement. Forty conversations per criterion is a small sample: three disagreements on tone are compatible with a true agreement anywhere from 80% to 97%, and kappa is no more certain than that.

- **Outcomes:** 40 of 40 conversations scored. No invalid responses, refusals or truncations.
- **Evidence checks:** no verdict was discarded in this run. One quote was set aside: a customer's one-word "unbelievable" in `conv-012`, where the finding stood on its other quotes. In an earlier run during development the check also discarded a finding: the judge quoted an agent's refund sentence correctly but cited turn 5, while the sentence is in turn 3. That run is not in the repository.
- **Stability:** during development, three full runs gave the same verdict on 199 of 200 criteria. The one that flipped (tone in `conv-015`, pass once and fail twice) is also one of the disagreements below. Only the final run is committed, so this is an observation, not something the repository reproduces. Instability concentrates on borderline cases, which is where a production setup would take the majority of several runs, or send the case to a human.
- **Cost and latency:** USD 0.95 for 40 conversations, a little over 2 cents each. The rubric and policy are served from the prompt cache after the first calls. Latency per conversation was 8.8 s at the median and 11.1 s at p90. The whole run took 90 s with 4 workers.

**What the disagreements say.** Every disagreement was read against the transcript. None is a judge failure in the sense of invented evidence. They point at the rubric:

- *Tone* (`conv-005`, `conv-012`, `conv-015`). The judge failed agents who stayed polite but brushed off a reasonable objection ("I'm afraid that's the process", "otherwise the refund may be reversed"). The reference passed them on wording. The rubric does not say whether "dismissive" covers polite non-engagement. Rubric v2 should either make it explicit or split tone into *courteous wording* and *engages with the customer's objection*.
- *Order verification* (`conv-021`). The reference treated opening an investigation as "no action on an order". The judge treated it as an action, preceded by a correct verification. v2 should define what counts as acting on an order.
- *Resolution* (`conv-026`). The agent refused one item, and the judge found no concrete next step for it. The reference counted the explained refusal as resolved. v2 should state whether a clearly explained refusal closes a claim.

The reference labels stay as designed, unchanged after the judge's output had been seen, so the measurement is not tuned to the judge.

**Limits of this measurement.** The conversations were written, with LLM assistance, to show each behaviour clearly, and the judge belongs to the same model family. This agreement is therefore an upper bound and a regression baseline, not evidence of production accuracy. Real conversations are messier. Before scores are shown to anyone, the judge needs calibrating against human labels on real transcripts (`support-qa label`, then `make calibrate-human`). The rollout plan is in the RFC.

**Insights from the scored data.** Refund policy is the weakest criterion (43% pass, 15 of 35): agents exceed policy, demand photos the policy does not require, or state the wrong refund timeline. Empathy passes more often in November (11 of 14 applicable conversations) than in October (12 of 21). That shift was deliberately built into the synthetic data, and the pipeline recovers it. Week by week it is noisy, with five or six conversations a week: one October week is at 80%.

## Run the judge yourself

Requirements: Go 1.27, Docker (for MongoDB) and an Anthropic API key. Judging the 40 conversations costs about one US dollar.

```bash
cp .env.example .env          # add ANTHROPIC_API_KEY (git ignores .env)
make up                       # MongoDB in Docker
make judge                    # judge data/conversations.jsonl with Claude
make report                   # scores per criterion, channel and week
make serve                    # dashboard on http://localhost:8080
make calibrate                # writes reports/calibration-v1.md
make export                   # writes reports/evaluations-v1.jsonl
```

Without an API key, `make judge-stub` runs the same pipeline with the offline stub provider. The stub does not judge: it passes every criterion that always applies and marks the rest not applicable. It is there to exercise the pipeline, and its numbers mean nothing. Its results are stored under the model name `stub` and never mix with real ones. Read them with `make report ARGS="-model stub"`.

Commands and flags:

```
support-qa judge      -concurrency 4 -call-timeout 3m -grace 30s [-force] [-limit N] [-effort medium] [-provider stub]
support-qa label      -labeler <name>                       blind labeling, resumable
support-qa calibrate  -labels <file> [-out report.md]
support-qa report     [-json]
support-qa serve      [-addr :8080] [-data conversations.jsonl] [-labels reference.jsonl]
support-qa export     [-out evaluations.jsonl]

report, serve, calibrate and export also take:
  -evaluations <file>          read a JSONL export instead of MongoDB
  -model, -settings, -prompt   report on another judge than the default
```

Development:

```bash
make test        # go vet + go test -race
make test-mongo  # the store contract tests against the compose MongoDB as well
make lint        # golangci-lint (config in .golangci.yml)
```

CI (`.github/workflows/ci.yml`) runs vet, the tests with a MongoDB service container, an offline end-to-end run that checks what was stored, golangci-lint, and the Docker build with a check that the image serves the published results.

## Layout

```
cmd/support-qa/          CLI: judge, label, calibrate, report, serve, export
cmd/server/              the dashboard with the published results, on $PORT
published.go             embeds the dataset and the results for the demo
vercel.json              runs cmd/server on Vercel
internal/conversation/   conversation model, JSONL loading, indexed transcripts
internal/rubric/         versioned rubric and refund policy, pinned fingerprints
internal/judge/          prompt, response schema, validation, evidence checks, stub
internal/llm/            provider interface and test fake
internal/llm/anthropic/  Claude Messages API with structured outputs
internal/evaluation/     the stored result of one judgement, JSONL export
internal/pipeline/       worker pool, deadlines, graceful shutdown, resume
internal/store/          MongoDB and in-memory stores, shared contract test
internal/insights/       pass rates, breakdowns, weekly trends, coaching list
internal/calibration/    labels, agreement and kappa, confusion matrices, report, labeling CLI
internal/web/            dashboard pages, evidence highlighting, JSON API
internal/demo/           the dashboard over the embedded published results
data/                    synthetic conversations and reference labels
docs/rfc/                design RFC
reports/                 calibration report and evaluation export
```

## Data

`data/conversations.jsonl` holds 40 synthetic conversations: 24 chat and 16 phone, over seven weeks in October and November 2026. The phone conversations are written like speech-to-text output, with fillers, false starts and misrecognised words. The set mixes well-handled, mixed and poorly handled conversations, with edge cases such as compensation beyond policy, a needless photo demand, a correctly declined late claim, an abusive customer, and a call that drops mid-conversation.

Each conversation has a `design_note`, hidden from the judge and from the labeling CLI. `data/reference/design-intent.jsonl` holds the verdicts each conversation was written to have. These are the reference labels for calibration. They show whether the judge recovers the behaviour that was deliberately put into the data. They are not a substitute for human labels on real conversations. `support-qa label` produces those.

## License

MIT. See [LICENSE](LICENSE).
