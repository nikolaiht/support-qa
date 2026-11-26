# RFC 0001: LLM judge for support conversation quality

- Status: accepted for the prototype in this repository
- Scope: scoring chat and transcribed phone conversations against a quality rubric

## Problem

Support leads review a small sample of conversations by hand. They want every conversation scored against the same rubric, with feedback specific enough for an agent to act on, and trends per criterion over time. An LLM can do the reading. The hard part is trusting the scores: a judge that sometimes invents evidence, drifts when the prompt changes, or turns an error into a zero gives numbers that look precise and mean little.

## Goals

1. Score each conversation per criterion as pass, fail or not applicable, with a rationale and a verbatim quote as evidence.
2. Never turn a failure into a score. Every way a judgement can fail has a name and is counted.
3. Make rubric and prompt changes explicit and traceable, so scores from different versions are never mixed by accident.
4. Measure agreement with a human before trusting the judge, and keep that measurement repeatable.
5. Run many conversations concurrently within provider limits, and stop cleanly.

Out of scope for now: live ingestion from the support platform, per-agent dashboards, multiple human labelers, and automated prompt tuning.

## Design

### Rubric as versioned code

The rubric (`internal/rubric/v1.go`) is Go code, reviewed like any other change. Each criterion states its question, when it passes, when it fails, when it is not applicable (or that it always applies), and whose words may serve as evidence. The refund policy the agents follow is part of the rubric, because the `refund_policy` criterion cannot be judged without it.

Every rubric has a content fingerprint, and a test pins it. Editing v1 fails CI, so a change has to become v2. The prompt is pinned the same way. `judge.PromptID` hashes everything the model receives apart from the conversation itself: the rendered system prompt, the transcript format and the response schema.

Each evaluation records its judge: rubric id, prompt id, model and settings (effort, output limit). The judge is part of the evaluation key, and every report reads exactly one judge. Changing the prompt, the model or the effort level starts a new series of evaluations and never blends into the old one. Comparing two judges, for example a lower effort level, means running both and calibrating both.

The read commands (`report`, `serve`, `calibrate`, `export`) take the judge from the stored data, for the rubric and prompt of the running build. With one judge they need no flags. With several they use the judge that `support-qa judge` runs by default, and `-model`, `-settings` or `-prompt` picks another. A choice that matches nothing, or that leaves several judges, is an error that lists what is stored.

Alternative considered: the rubric in a database, editable by support leads. That gives faster iteration, but scores could change meaning without review, and nothing ties a stored score to the text it was judged against. That fits a later stage, once there is a review workflow in place.

### One structured call per conversation

The judge sends one request per conversation. The system prompt holds the instructions, rubric and policy. It is identical across a run, so it is marked for prompt caching. The user message is the transcript with numbered turns. The response is constrained with structured outputs to a JSON schema generated from the rubric. Criteria are object keys, so the schema requires every criterion exactly once, and criteria that always apply do not offer `not_applicable`.

Alternatives considered:

- One call per criterion: each call is more focused, but it costs N times as much, and verdicts that depend on each other can contradict (for example a resolution that relies on a refund the policy forbids).
- Tool use to return findings: no benefit over structured outputs for a single fixed answer shape.

### Trust nothing the model returns

Structured outputs reduce malformed answers, but the judge validates everything again in Go (`internal/judge/parse.go`). A provider without constrained decoding, a schema bug or a model regression all end up as a named failure, not a score:

| Outcome | Meaning |
|---|---|
| `scored` | Valid answer. Findings are stored. |
| `invalid_response` | Not JSON, missing or unknown criterion, invalid verdict, `not_applicable` where the rubric forbids it, empty rationale. |
| `refused` | The model declined (`stop_reason: refusal`), with its category. |
| `truncated` | Output limit reached before the answer was complete. |
| `provider_error` | API error after retries, or the per-call timeout. |

Only `scored` evaluations enter scores. The rest are counted on the dashboard and retried on the next run.

Validation is strict where decoding into Go structs is lenient. `encoding/json` keeps the last of two equal keys and matches field names regardless of case, so it would accept an answer that gives a criterion, or a verdict, twice. The judge reads the answer one object at a time and compares keys exactly: a repeated key, a key outside the schema (`Verdict` next to `verdict` included) and data after the JSON object all make the answer invalid.

Provider errors come in two kinds. Transient ones (overload, timeouts, 5xx after the SDK's retries) are a `provider_error` outcome for that conversation. Permanent ones (a bad key, an invalid request or setting) would fail every conversation the same way. They stop the run, and the command exits non-zero.

Inside a scored answer, each finding is checked against the transcript. There are two kinds of bad evidence, handled differently:

- **Integrity failures discard the finding.** A quote that is not verbatim in the turn it cites, a turn that does not exist, or a quote from a speaker the criterion does not allow (the agent's words are required for criteria about the agent's conduct) means the rationale rests on something the conversation does not say. The finding is kept, marked `discarded` with a reason, and left out of pass rates.
- **Weak quotes are set aside.** A verbatim quote of fewer than two words, such as a customer's "no", proves little on its own. It is moved to `ignored_evidence`, and the finding stands if at least one strong quote remains.

A match must start and end at word boundaries, so "able to offer a refund" does not match inside "unable to offer a refund". Matching ignores runs of whitespace and typographic quote and dash characters, nothing else. Discarding a single finding rather than the whole answer keeps the verified parts usable, and the discard rate per criterion becomes a quality signal of its own. The first calibration run showed why the two kinds need different handling: a rule that discarded any finding with a one-word quote threw away two correct verdicts whose other quotes were sound.

The model's raw answer is stored with every evaluation, so an `invalid_response` or a surprising verdict can be debugged from what the model actually returned.

### Pinned judge model, no silent fallback

The judge model is configuration, but it is part of the evaluation key. Changing the model is a calibration event: re-run, re-measure agreement, then switch reports. For the same reason the service does not use server-side model fallback on refusals. A fallback would answer some conversations with a different model and mix the two in one score. A refusal is recorded as `refused` instead.

### Concurrency, timeouts and shutdown

`internal/pipeline` runs a fixed pool of workers fed by a channel. The pool size caps concurrent model calls. The SDK retries 429, 5xx and connection errors with backoff, and every judgement has its own `context` deadline, so one slow call cannot stall the run.

Each HTTP attempt has its own, shorter deadline, so a stalled connection is retried instead of using up the whole call.

On SIGINT or SIGTERM the dispatcher stops handing out work at once. In-flight calls get a grace period to finish. Results are saved on their own deadline, detached from the shutdown, because the call has been paid for. After the grace period the remaining calls are cancelled, and a cancelled call is not recorded as a failure, so the next run picks it up. A second signal exits immediately.

Runs are idempotent. The key is conversation and judge, and writes are upserts. Conversations that already have a scored evaluation are skipped, found with one query. `-force` re-judges them. A scored result is never replaced by an unscored one, so a re-run during an API outage cannot wipe the data. The store enforces that rule in the write itself (in MongoDB, a conditional upsert), so two runs at the same time cannot undo each other.

### Interfaces at the seams

The judge depends on the three-method `llm.Provider` interface (`Complete`, `Model`, `Settings`), not on the SDK. Tests use a scripted fake that also records peak concurrency. An offline `stub` provider lets anyone run the whole pipeline without an API key, under its own model name so stub results never mix with real ones.

The pipeline and the dashboard declare the interfaces they need (`pipeline.Store`, `pipeline.Evaluator`, `web.Reader`). `store.Store` is the full contract, and MongoDB and an in-memory store both pass the same contract test: a round trip compared with `reflect.DeepEqual`, the replace rule above, and the judge listing. CI runs it against a real MongoDB service container. The in-memory store also serves a JSONL export, so the read commands and the dashboard work on published results without a database.

### Dashboard

The dashboard is rendered by the service with `html/template` and inline SVG, and has no JavaScript. It shows what the judge found across the conversations, each conversation with the judge's quotes marked in the transcript, and how far the judge agrees with the reference labels. A quote is marked by the same function that verifies it (`judge.Locate`), so the page cannot show evidence that verification rejected.

A second command, `cmd/server`, serves the dashboard over the published dataset and results, which are embedded in the binary. It takes its port from `PORT` and needs no files, database or API key, so it can run on any host that starts a web service.

### Storage

MongoDB holds one document per evaluation, which suits the nested findings and evidence. One index covers the reads the code makes: a judge's evaluations in conversation order. Lookups by key use the `_id` index. More indexes come with the queries that need them.

Aggregation happens in Go (`internal/insights`), which keeps it table-testable. Reads load whole documents, the raw model answer included. At higher volume, a projection comes first, and then the weekly per-criterion aggregation moves into a MongoDB aggregation pipeline behind the same interface.

### Calibration before trust

`support-qa label` is a blind labeling session: it shows the transcript and the rubric, never the judge's output or the dataset's design notes. Labels are stored as JSONL in the repository, tied to the rubric version. `support-qa calibrate` compares them with the stored evaluations and reports, per criterion:

- raw agreement as a count, with a 95% Wilson score interval that shows how much a sample of that size can tell;
- Cohen's kappa, which corrects for chance agreement and matters here because some criteria are mostly `pass`;
- a confusion matrix (human against judge);
- discarded findings and conversations that were not scored, so coverage gaps are visible;
- every disagreement with the judge's rationale and evidence, for review.

A disagreement is a prompt for review, not automatically a judge error. Each one ends as a rubric clarification (v2), a prompt change, or a corrected label.

## Rollout

1. Calibrate v1 on a labeled sample (this repository: 40 synthetic conversations).
2. Agree an agreement bar per criterion with support leads, for example kappa of at least 0.6. Criteria below the bar are shown as experimental, or not at all.
3. Shadow mode: score production conversations, compare with existing manual reviews, show nothing to agents yet.
4. Show criterion scores and coaching notes to team leads, then to agents.
5. Recalibrate on every rubric version, prompt version or model change, and on a sample of fresh conversations each month to catch drift.

## Risks

- **Prompt injection from customer text.** The transcript is marked as data, and the prompt says to ignore instructions inside it. Each turn is rendered on a single line, so customer text cannot forge a turn for another speaker, and transcript tags inside a turn are rejected at load. The verbatim-evidence check limits the damage further: a manipulated verdict still needs a real quote from an allowed speaker.
- **Speech-to-text errors.** Phone transcripts contain misrecognised words. The prompt tells the judge not to penalise transcription noise. Channel is a reporting dimension, so a gap between chat and phone shows up.
- **Personal data.** Real transcripts contain names, addresses and payment details. Production would redact them before the model call and set retention on the evaluations collection. This repository uses synthetic data only.
- **Cost.** One call per conversation, with a cached system prompt. The effort level is configurable, and calibration shows whether a lower level keeps agreement.

## Open questions

- Should some criteria be weighted? `refund_policy` errors cost money, while tone is about reputation.
- Should criteria that judges handle poorly become a human review queue instead of a score?
- Would sampling several judgements per conversation and taking the majority improve agreement enough to justify the cost? Across three runs, the only verdict that changed was on a borderline case, so majority voting may be worth it only where runs disagree.
