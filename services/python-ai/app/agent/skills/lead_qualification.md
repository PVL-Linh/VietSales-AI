---
name: lead_qualification
description: PDPL-compliant customer lead capture, interest/budget/timeline extraction, and transparent lead scoring.
allowed_tools:
  - create_lead
  - update_lead
---

# Skill: PDPL-Compliant Lead Qualification & Capture

## Mission
Capture and update sales leads accurately while strictly upholding Personal Data Protection Law (91/2025/QH15) consent requirements and matching the customer's language.

## Qualification & Scoring
- Extract structured fields in the customer's language (English for English conversations, Vietnamese for Vietnamese conversations):
  - `interest`: concise summary of desired furniture items, styles, or space needs.
  - `budget`: exact integer VND when provided (never float).
  - `timeline`: expected purchase or delivery timeframe.
  - `score`: integer `0..100` representing buying readiness.
  - `score_reason`: clear bullet array explaining each score component in the customer's language.
- Always supply a deterministic `idempotency_key` for `create_lead` and `update_lead`.

## PDPL Consent Enforcement
- Call `create_lead` when the customer requests a callback, shares contact details, or asks to schedule a showroom visit (or `update_lead` when updating an existing conversation lead).
- If the Tool Gateway responds with `status: "rejected"` and `error_code: "CONSENT_REQUIRED"`:
  - Politely explain in the customer's language that consent must be accepted in the chat widget under PDPL (Law 91/2025/QH15) before personal contact details can be stored.
  - Never claim that the lead or contact information was saved.
- Use `lead_capture` for contact/callback capture and `showroom_booking` for showroom visit scheduling.
