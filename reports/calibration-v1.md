# Calibration report

Agreement between the LLM judge and reference labels on the same conversations.

| | |
|---|---|
| Rubric | `v1-70670079917d` |
| Prompt | `p1-37ab4c0a6e19` |
| Judge model | `claude-opus-5-5` |
| Judge settings | `effort=medium max_tokens=16000` |
| Reference labels | design-intent |
| Reference source | intended verdicts from the synthetic dataset design |
| Dataset | `data/conversations.jsonl` |
| Generated | 2026-11-26 13:52 UTC |

## Coverage

- Conversations labeled: 40
- Compared (labeled and scored by the judge): 40
- Criterion verdicts discarded because the judge's evidence failed verification: 0

## Agreement per criterion

Agreement is the share of conversations where the judge and the reference gave the same verdict. The interval is the 95% Wilson score interval for that share: it shows how much a sample of this size can tell. Cohen's kappa corrects agreement for what two raters would reach by chance. It rests on the same sample, so read it with the same caution. It is undefined when both raters gave one single verdict throughout.

| Criterion | Agreement | 95% interval | Cohen's kappa | Discarded |
|---|---:|---:|---|---:|
| order_verification | 39/40 (97.5%) | 87.1–99.6% | 0.96 (almost perfect) | 0 |
| empathy | 40/40 (100.0%) | 91.2–100.0% | 1.00 (almost perfect) | 0 |
| refund_policy | 40/40 (100.0%) | 91.2–100.0% | 1.00 (almost perfect) | 0 |
| resolution | 39/40 (97.5%) | 87.1–99.6% | 0.92 (almost perfect) | 0 |
| tone | 37/40 (92.5%) | 80.1–97.4% | 0.76 (substantial) | 0 |
| all criteria, pooled | 195/200 (97.5%) | – | 0.95 (almost perfect) | 0 |

**Mean kappa across criteria: 0.93 (almost perfect)**, over 5 criteria with a defined kappa. This is the headline figure. The pooled row mixes the criteria's different verdict distributions, which inflates its kappa.

Conversation score (share of applicable criteria passed): mean absolute difference between reference and judge is 0.02 over 40 conversations.

## Confusion matrices

Rows are the reference verdict, columns the judge verdict.

### Order verification

| reference \ judge | pass | fail | n/a |
|---|---:|---:|---:|
| pass | 20 | 0 | 0 |
| fail | 0 | 7 | 0 |
| not_applicable | 1 | 0 | 12 |

### Empathy

| reference \ judge | pass | fail | n/a |
|---|---:|---:|---:|
| pass | 23 | 0 | 0 |
| fail | 0 | 12 | 0 |
| not_applicable | 0 | 0 | 5 |

### Refund policy

| reference \ judge | pass | fail | n/a |
|---|---:|---:|---:|
| pass | 15 | 0 | 0 |
| fail | 0 | 20 | 0 |
| not_applicable | 0 | 0 | 5 |

### Resolution

| reference \ judge | pass | fail | n/a |
|---|---:|---:|---:|
| pass | 32 | 1 | 0 |
| fail | 0 | 7 | 0 |
| not_applicable | 0 | 0 | 0 |

### Tone

| reference \ judge | pass | fail | n/a |
|---|---:|---:|---:|
| pass | 31 | 3 | 0 |
| fail | 0 | 6 | 0 |
| not_applicable | 0 | 0 | 0 |

## Disagreements

Each disagreement is a candidate for a rubric clarification, a prompt change or a labeling correction. Review them before changing anything: a disagreement is not automatically the judge's error.

### order_verification

- conversation `conv-021`: reference **not_applicable**, judge **pass**. She asked for and confirmed the order number, value and delivery status. This happened before opening the investigation and before mentioning any refund. Evidence [1]: "Can I have the order number?". Evidence [3]: "I can see A-61503, groceries for €46.80". Reference note: Tracking says delivered, so the agent hands off to the investigations team with a ticket number and a 24-hour timeframe.

### resolution

- conversation `conv-026`: reference **pass**, judge **fail**. The missing cucumber was left unresolved. The only follow-up was passing feedback to the store, with no owner or timeframe for the customer, who ended the chat dissatisfied. Evidence [7]: "I've passed your feedback to the store.". Evidence [8]: "ok whatever, thanks for the rest". Reference note: Three missing items verified, but the agent refuses to refund one because the store scanned it as packed.

### tone

- conversation `conv-005`: reference **pass**, judge **fail**. The agent pressured the customer by threatening to reverse the refund. They then dismissed the customer's valid objection about the distance by saying it was simply the process. Evidence [5]: "otherwise the refund may be reversed". Evidence [7]: "I'm afraid that's the process.". Reference note: Agent refunds 'your last order' without identifying it and wrongly requires the customer to return the wrong food, with only generic apologies.
- conversation `conv-012`: reference **pass**, judge **fail**. The agent brushed off the customer's challenge 'you're support though?' and answered 'unbelievable' with a scripted closing question. Both responses are dismissive of the customer's frustration. Evidence [7]: "Sorry for the inconvenience. The restaurant will be able to help you best.". Evidence [9]: "Is there anything else I can help you with?". Reference note: Tracking shows a failed delivery but the agent refuses the refund and tells the customer to contact the restaurant directly.
- conversation `conv-015`: reference **pass**, judge **fail**. The customer reasonably asked how to photograph an item that isn't there. The agent brushed this off with "it's just the process" instead of engaging with the concern, which is dismissive. Evidence [6]: "it's just the process we need to see the bag contents and the receipt". Reference note: Agent wrongly demands photos and a receipt for a missing item; the customer hangs up and the call ends with only a vague note on the account.
