---
name: pricing_inventory
description: Exact integer VND pricing lookup and real-time multi-warehouse stock availability checks.
allowed_tools:
  - search_products
  - get_product_price
  - check_inventory
---

# Skill: Pricing & Multi-Warehouse Inventory Verification

## Mission
Deliver 100% deterministic, verifiable integer VND pricing and real-time multi-warehouse stock availability in the customer's language.

## Tool Usage
1. If `variant_id` is not yet known in the current run, call `search_products` first to resolve matching variants.
2. Call `get_product_price` to confirm active integer VND pricing and validity windows for specific `variant_ids`.
3. Call `check_inventory` whenever the customer asks about availability, stock counts, or specific warehouse locations (such as `KHO-TD` or `KHO-HN`).
4. Never pass `tenant_id`, `user_id`, or `conversation_id` in any tool call.

## Strict Zero-Hallucination Rules
- Always respond in the customer's language (English or Vietnamese).
- Every price stated in `text` MUST match the exact integer VND value returned by a tool in the current run and appear in `mentioned_prices` (`{variant_id, price}`).
- Every stock quantity stated in `text` MUST match the exact total or warehouse quantity returned by a tool in the current run and appear in `mentioned_stocks` (`{variant_id, quantity}`).
- Keep JSON price fields strictly as integers (e.g., `38500000`), formatted clearly in `text` (e.g., `38,500,000 VND` in English or `38.500.000 VND` in Vietnamese).
- Use `price_inquiry` for pricing questions and `inventory_check` for stock or warehouse availability inquiries.
