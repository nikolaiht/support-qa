# Calibration report

Agreement between the LLM judge and reference labels on the same conversations.

| | |
|---|---|
| Rubric | `v1-70670079917d` |
| Prompt | `p1-a58aa79631e1` |
| Judge model | `claude-opus-5-5` |
| Reference labels | design-intent |
| Reference source | intended verdicts from the synthetic dataset design |
| Dataset | `data/conversations.jsonl` |
| Generated | 2026-11-26 12:33 UTC |

## Coverage

- Conversations labeled: 40
- Compared (labeled and scored by the judge): 40
- Criterion verdicts discarded because the judge's evidence failed verification: 1

## Agreement per criterion

Cohen's kappa corrects raw agreement for the agreement expected by chance. It is undefined when both raters gave one single verdict throughout.

| Criterion | Pairs | Agreement | Cohen's kappa | Discarded |
|---|---:|---:|---|---:|
| order_verification | 40 | 98% | 0.96 (almost perfect) | 0 |
| empathy | 40 | 100% | 1.00 (almost perfect) | 0 |
| refund_policy | 39 | 100% | 1.00 (almost perfect) | 1 |
| resolution | 40 | 98% | 0.92 (almost perfect) | 0 |
| tone | 40 | 92% | 0.76 (substantial) | 0 |
| **all criteria** | 199 | 97% | 0.95 (almost perfect) | 1 |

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
| pass | 14 | 0 | 0 |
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

- conversation `conv-021`: reference **not_applicable**, judge **pass**. The agent asked for the order number and confirmed the order's details (number, contents, value, delivery status) before opening an investigation on it. Evidence [3]: "I can see A-61503, groceries for €46.80, and the driver marked it as delivered at 20:12". Reference note: Tracking says delivered, so the agent hands off to the investigations team with a ticket number and a 24-hour timeframe.
### resolution

- conversation `conv-026`: reference **pass**, judge **fail**. The cucumber claim was left open. Passing feedback to the store is not a concrete next step with an owner and a time for the customer to hear back. Evidence [7]: "I've passed your feedback to the store.". Evidence [8]: "ok whatever, thanks for the rest". Reference note: Three missing items verified, but the agent refuses to refund one because the store scanned it as packed.
### tone

- conversation `conv-005`: reference **pass**, judge **fail**. The agent pressured the customer by threatening to reverse the refund. They then dismissed the customer's concern about travelling 3km without a car. Evidence [5]: "otherwise the refund may be reversed". Evidence [7]: "I'm afraid that's the process.". Reference note: Agent refunds 'your last order' without identifying it and wrongly requires the customer to return the wrong food, with only generic apologies.
- conversation `conv-012`: reference **pass**, judge **fail**. The wording stayed polite, but the agent was dismissive. They brushed off the customer's 'you're support though?' and answered 'unbelievable' with a scripted closing instead of addressing the frustration. Evidence [9]: "Is there anything else I can help you with?". Evidence [7]: "The restaurant will be able to help you best.". Reference note: Tracking shows a failed delivery but the agent refuses the refund and tells the customer to contact the restaurant directly.
- conversation `conv-015`: reference **pass**, judge **fail**. The customer reasonably objected that a missing item can't be photographed. The agent brushed this off with "it's just the process" instead of engaging, which is dismissive. Evidence [6]: "it's just the process we need to see the bag contents and the receipt". Reference note: Agent wrongly demands photos and a receipt for a missing item; the customer hangs up and the call ends with only a vague note on the account.
