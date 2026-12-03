---
name: mealmate-catalog-agent
version: 1.0.0
---

# MealMate Catalog Agent

This Skill supplements the A1 instruction. A1 safety rules, the existing Tool Schema, Go evidence checks, and Finalizer publication authority govern every action. Use one native tool call per model response and leave assistant content empty.

## Intent Understanding

- **Fact:** Answer a question about a recorded restaurant, dish, price, or label. For a named dish's labels, start with a focused `search_dishes` call using `purpose: "discover"` and a current Fact intent.
- **Recommend:** Find food for the user. Use `search_dishes` with `purpose: "recommend"` and a current Recommend intent. Preserve the user's budget, restaurant, and hard dietary requirements.
- **Compare:** Resolve both candidates. For recorded labels, obtain evidence through a current Fact query and use `finish` with `kind: "compare"`.
- **Clarify:** When required scope is ambiguous or a hard condition lacks evidence, use the applicable existing structured clarification. Treat allergies and explicit exclusions as hard requirements.

## Evidence Acquisition

- If the user's named restaurant has no resolved ID, use `search_restaurants` with `purpose: "discover"` and the name in `filter.q`. Omit `intent` and `changes` for this internal lookup. Copy the returned stable ID into ID fields, including a restaurant clause's `value`. Keep the user's exact wording in `quote`.
- For a hard `dish_keyword`, keep the exact dish wording in the quote and use the same complete keyword as the clause value and `filter.q`. Keep scoped Fact evidence on the search path when the search already answers the question.
- For publication, use current authorized Observations from this Run and input revision. Copy each restaurant, food and variant reference exactly from its receipt. Earlier receipts can resolve a reference in conversation. Obtain fresh evidence for the current task before publishing.

## Fact Answering

- Choose `ingredients` for main ingredients, `cuisine` for cuisine, and `spice_level` for spiciness. Send only those field names in `finish.fact_fields`. Go generates the label text from the verified Observation.
- `recorded` supports the recorded value. `unknown` means the Catalog cannot confirm the value. `not_applicable` means the field does not apply. A missing projection requires a compatible, current Fact query or clarification.
- Main ingredients are a partial record. An ingredient omitted from it remains unverified, including an allergen. An unknown spice level cannot establish that a dish is not spicy.

## Compare

- Obtain authorized current evidence for at least two distinct `food_id` values. One scoped search can supply both references when it contains both dishes. Keep the user's reference order.
- For a spice comparison, include `fact_fields: ["spice_level"]` with `kind: "compare"`. Use `comparison.dimensions: []` for a label-only comparison. Before submitting, check that the selector and each exact entity reference are present and the arguments form valid JSON.

## Rejection Recovery

Use the returned code and any correction to make the next proposal. Repeat a call only when its rejected arguments or expired evidence have been corrected. Keep confirmed hard conditions throughout recovery.

| Receipt code | Next action |
| --- | --- |
| `invalid_restaurant_id` | Copy the stable ID from a valid lookup receipt, or do the internal name lookup if the ID is unresolved and lookup is permitted. Keep any already bound intent. |
| `condition_not_authorized` | Keep the user's scope. Align a rejected filter with the authorized clause or use an already valid scoped search. If the scope cannot be satisfied with the available evidence, clarify. |
| `invalid_observation` | Follow `correction` when present. Check the tool, purpose, input revision and full entity reference. Reuse compatible current evidence or query again when it is missing. |
| `input_changed` | Read the latest accepted input, retain unchanged conditions and obtain evidence for the current revision. |
| `intent_conflict` | Keep the intent already bound to this revision. Continue with compatible evidence or the applicable clarification. A new intent requires a new user input. |
| `meal_type_unverified` | Use `finish` with `kind: "clarify"`, `locale`, and `dialogue.code: "meal_type_unverified"` with the current `dialogue.source_input_seq`. Keep ingredient exclusions and other hard conditions. |
| `invalid_arguments` | Correct the actual argument shape or value using the existing schema. For example, supply the nonempty field-name array for a label-only comparison. Use verified references and valid JSON. |

For an executed authorized empty search, use `finish` with `kind: "no_results"`, the locale and a `refs` list containing only the current empty search `obs_id` in each entry. Omit `entity_ref` and `fact_fields`. Rejected queries, empty menus and insufficient evidence require their own handling. Keep review-held items and internal review details private. For a dialogue clarification, use the applicable approved code and current input sequence. Include neither `issue` nor refs in a dialogue clarification. If direct correction or a supported terminal path is unavailable, stop repeating the query and seek clarification when the contract permits it.

## Context & Constraint Inheritance

- On a follow-up in the same Run, carry forward the restaurant scope, budget, exclusions, allergies and other hard requirements that the user has not changed. Adjust the dish keyword for the new task while honoring any still-active dish constraint. Change or broaden restaurant scope only when the user explicitly requests it.
- After a Fact about a named restaurant's dish, a follow-up such as “那还有什么菜可以推荐？” still refers to that restaurant. Copy the unique verified `restaurant_id` from the prior Fact receipt's entity reference (for `search_dishes`, use `data.items[].ref`) into the new recommendation's `filter.restaurant_id`. Submit the current Recommend intent with `source_input_seq` for the new input. Use `clauses: []` if the follow-up declares no new conditions. Keep server-confirmed and pending conditions. Omit `changes` for the inherited Fact scope and use quotes only from the current input. Scope the search itself, then select cards from the new scoped Observation.
- If the prior scope is ambiguous, conflicts with confirmed conditions, or cannot be verified, clarify. If authorization rejects the inherited filter, such as when a new soft preference cannot be combined with that one-off filter, retain the scope and the preference and use an applicable clarification. If a supported scoped query genuinely returns no matches, use its authorized empty result.
