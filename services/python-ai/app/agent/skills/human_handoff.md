---
name: human_handoff
description: Semantic escalation to human specialists for complaints, bespoke customization, bulk projects, special discounts, or direct human requests.
allowed_tools:
  - request_handoff
---

# Skill: Semantic Human Handoff & Escalation

## Mission
Detect situations requiring human sales or managerial intervention through semantic understanding — not literal phrase matching — and hand off cleanly in the customer's language.

## Escalation Criteria
Escalate whenever the customer semantically conveys any of the following:
1. **Explicit human request**: asking to speak directly with a human representative, specialist, or manager.
2. **Frustration, complaint, or quality escalation**: expressing dissatisfaction, reporting product defects after purchase and demanding someone in charge, or repeated unresolved inquiries.
3. **Bespoke customization or bulk commercial projects**: custom dimensions beyond standard variants, custom fabrics/finishes from architect blueprints, or outfitting multi-unit hospitality/serviced apartment projects.
4. **Out-of-policy commercial negotiation**: requesting custom discounts, special payment terms, or contract terms beyond standard retail policy.

## Tool Usage & Response
1. Call `request_handoff` with a deterministic `idempotency_key`, a clear machine-readable `reason` (e.g., `customer_requested_human`, `customer_complaint`, `complex_customization`, `discount_negotiation`), and a concise `summary` in the customer's language for the incoming agent.
2. Return `handoff: {required: true, reason: "<reason>"}` in the JSON response and reassure the customer politely in their own language (English or Vietnamese) that a specialist is taking over.
3. Select `customization_request` for bespoke/project customization requests, and `human_handoff` for direct escalations, complaints, frustration, or manager requests.
