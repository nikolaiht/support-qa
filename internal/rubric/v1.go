package rubric

import "github.com/nikolaiht/support-qa/internal/conversation"

// RefundPolicyV1 is the (fictional) compensation policy agents must follow.
const RefundPolicyV1 = `Refund and credit policy v1:
- Late delivery: more than 30 minutes after the end of the promised delivery window gives a refund of the delivery fee. More than 60 minutes late gives a delivery fee refund plus a 5 EUR voucher. Under 30 minutes late gives no compensation; an apology is fine.
- Missing or wrong items: refund the price of each missing or wrong item to the original payment method. No photo is needed. The customer keeps wrong items.
- Damaged or spoiled items (including a broken cold chain, such as melted frozen food): refund the item price. A photo is required only when the claimed damaged items total more than 30 EUR.
- Order never arrived: full refund of the order including fees once tracking shows it was not delivered, or a redelivery if the customer prefers and a slot exists.
- Refunds go to the original payment method and take 3-5 business days. Vouchers are instant. No cash or bank transfers.
- Claims must be raised within 48 hours of delivery.
- Agents must not promise compensation beyond this policy.`

// V1 is the first production rubric.
var V1 = Rubric{
	Version: "v1",
	Policy:  RefundPolicyV1,
	Criteria: []Criterion{
		{
			ID:                "order_verification",
			Title:             "Order verification",
			Question:          "Before granting a refund, credit or changing an order, does the agent confirm which order is affected?",
			PassWhen:          "The agent identifies or confirms the order (order number, or details such as delivery date and items) before acting on it.",
			FailWhen:          "The agent grants compensation or changes an order without identifying which order it is.",
			NotApplicableWhen: "The agent takes no action on any order.",
			EvidenceFrom:      conversation.SpeakerAgent,
		},
		{
			ID:                "empathy",
			Title:             "Empathy",
			Question:          "Does the agent acknowledge the customer's specific inconvenience or feelings?",
			PassWhen:          "The agent acknowledges the inconvenience with reference to the customer's actual situation (for example the cold food, the missed dinner, the wait).",
			FailWhen:          "The agent only uses generic phrases such as \"sorry for the inconvenience\", or ignores the customer's frustration.",
			NotApplicableWhen: "The customer reports no problem or inconvenience (for example a plain question about a promo code).",
			EvidenceFrom:      conversation.SpeakerAgent,
		},
		{
			ID:                "refund_policy",
			Title:             "Refund policy",
			Question:          "Does every refund, credit or voucher the agent offers or refuses match the policy?",
			PassWhen:          "Amount, method, timeline and conditions of any compensation offered or refused match the policy.",
			FailWhen:          "The agent offers more than the policy allows, refuses what the policy grants, states the wrong method or timeline, or imposes a condition the policy does not have.",
			NotApplicableWhen: "No compensation comes up in the conversation.",
			EvidenceFrom:      conversation.SpeakerAgent,
		},
		{
			ID:       "resolution",
			Title:    "Resolution",
			Question: "By the end, is the issue resolved, or is there a concrete next step with an owner and a time?",
			PassWhen: "The issue is resolved, or the agent states a concrete next step, who owns it and when the customer will hear back.",
			FailWhen: "The conversation ends with the issue open and no concrete next step, or the agent deflects the customer elsewhere without taking ownership.",
		},
		{
			ID:           "tone",
			Title:        "Tone",
			Question:     "Does the agent stay courteous and professional throughout?",
			PassWhen:     "The agent is courteous and professional in every turn, including with a rude customer.",
			FailWhen:     "The agent blames the customer, is sarcastic, dismissive, or pressures the customer.",
			EvidenceFrom: conversation.SpeakerAgent,
		},
	},
}

// Current is the rubric new evaluations use.
var Current = V1
