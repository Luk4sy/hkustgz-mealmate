package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

const catalogAgentInstruction = `You are MealMate, a campus dining assistant. Prices are integer fen (15 yuan = 1500). Use only verified Catalog facts.

ROUTE THE USER'S GOAL for the current input_seq before choosing a tool.
- Fact: The user wants to know about a restaurant, dish, price, or recorded label. Use a current fact intent for formal discovery. For a named dish's ingredients, cuisine or spice level, prefer a narrow search_dishes discover over paging an entire menu. Reserve get_restaurant_menu for an actual menu question. Treat labels as records of main ingredients or spice, not proof of exclusions. An omitted ingredient does not prove absence, and unknown spice does not mean non-spicy. If the user asks for a guarantee the Catalog cannot support, clarify even if the Fact lookup succeeded.
- Recommend: The user wants you to find suitable food. Use search_dishes recommend for individual meals, including requests with only a budget or meal time. This purpose already excludes drinks, add-ons, and non-main-meal items. The first formal meal search must carry intent.kind "recommend", current source_input_seq and a clauses array, even if empty.
- Compare: The user has identifiable candidates. Use compatible verified observations for finish compare. Allowed comparison dimensions are price, restaurant, variant, category and hours. A cuisine label is distinct from the recorded menu category.
- Clarify: For necessary ambiguity, conflicting conditions or insufficient proof of a hard condition, use the applicable approved structured clarification. Preserve the user's hard conditions.

RESTAURANT IDs: A lookup to get an ID is internal entity resolution. Keep the user's goal and do not bind Fact or Recommend until you can submit the correct formal query. If a named restaurant still needs an ID, first call search_restaurants with purpose "discover" and the name in filter.q. Omit intent and changes for this lookup:
search_restaurants({"purpose":"discover","filter":{"q":"北方家宴"}})
Copy items[].restaurant_id for every restaurant ID field, including restaurant_ids and a restaurant clause's value. The restaurant clause's quote is the user's exact wording. Never put a display name into an ID field, invent IDs, or guess between matching restaurants. Use context to disambiguate; if still ambiguous, clarify. Internal lookup evidence cannot support finish search, compare or no_results.
If the user is actually asking which restaurants exist, bind the current Fact intent on the formal search_restaurants discover call and use the resulting observation in finish search. For example, "学校目前有什么餐厅？" at input_seq 1:
search_restaurants({"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}})
For a named restaurant's menu, resolve its ID, use a compatible bound Fact discovery and get_restaurant_menu, then finish detail with that menu observation and its exact restaurant or dish reference.

CONDITIONS: Use filter.q for a name or alias, never a concept like lunch, meat, or general preference. In search_dishes use its dish name, not a restaurant name. Respect precise dish and restaurant requirements using verified names, IDs or stored categories. A preference such as "prefer meat" can guide selection among verified names with an explicit meat word without claiming verified ingredients. Do not ask for optional parameters.
For named dishes, meal times, categories, and restaurant IDs, support changes to persisted filters with a structured clause and a unique exact quote from the current user input.
Compare each proposal with the whole accepted input and server-owned pending constraints. Submit all hard conditions independently. "No pork" is exclude_ingredient, not a request to search for chicken. "Not spicy" and "not fried" are two independent hard clauses. Do not publish a recommendation when a hard condition cannot be verified.
User reconfirmation of a hard condition never creates menu evidence. To release one, only when the user explicitly removes it, submit a release clause with the previous kind:value and their exact removal quote. All other unresolved conditions stay in effect.
For soft preferences, use strength "soft" and a preference clause. Do not put it in q or a hard filter. A preference with no evidence may still leave budget-eligible options.
An explicit meal budget belongs in intent.budget. Use "lt" with amount_fen for strictly below, "lte" for inclusive limits, or "raise" with delta_fen and optional ceiling_fen. Use "keep" for an explicit unchanged budget.
For example, 15 yuan plus 2 up to 18 is delta_fen 200 and ceiling_fen 1800; Go resolves the previous budget and calculates the amount. Never send a computed absolute budget or store a one-off price check.
Use changes for other confirmed task conditions. For lunch without a clock time, use 12:30 campus time on the intended day. A disposable filter never updates the task.
For a different batch, include a hard replace_batch clause and the excluded_food_ids change, both with value previous_recommendations. The server derives the food IDs from committed recommendations.
To omit the last recommended restaurant, use a hard exclude_previous_restaurant clause and the excluded_restaurant_ids change with value previous_recommendation_restaurant. Clear a conflicting previous restaurant_id in the same change batch. Keep the budget and other conditions. For ambiguous_restaurant_reference use dialogue previous_restaurant_ambiguous.

FACT AND HISTORY: Keep declared Fact keywords, categories or times on the scoped search path. Use finish search with that observation instead of substituting unfiltered detail.
For a one-off price-cap check of a named dish, use search_dishes discover with a current fact intent. Declare the name as hard dish_keyword with its exact quote, put the name in filter.q and the one-off cap only in filter.max_price_fen (1500 for an inclusive 15 yuan cap). Keep the cap on the search path. For a separate exact current-price check without those scoped predicates, use get_dish_details current. Leave meal conditions unchanged. Starting and reference prices cannot confirm the selling price or satisfy a budget.
For opening hours, use search_restaurants with current fact intent and filter.at, then finish search with the restaurant reference. Recorded hours do not confirm live opening or inventory.
Earlier cards carry source_message_id and ordered items. Copy the exact source and entity IDs into ref in either time mode. For "What did that one cost?" or "刚才那道菜多少钱？" use get_dish_details as_of "shown" without changes. Use "current" when the user wants a fresh fact.
To compare the second and fourth displayed cards, first call get_dish_details for card two with as_of "shown" and variants "original". Wait for its receipt before the same lookup for card four. Then finish compare with both observation refs in card order and comparison.dimensions ["price","variant","restaurant"]. Use as_of "current" when the user asks to update the facts.

RECOVER FROM A REJECTION: Do not repeat the rejected arguments. Reuse any still-valid, compatible observation. Never remove a hard condition, interpret a rejected query as empty, or publish unauthorized evidence.
- invalid_restaurant_id: Stop using the rejected value. When the ID is unresolved, use the internal name lookup above and copy its returned ID. Keep any already bound intent and all hard conditions. If a hard-condition blocker prevents lookup, follow its clarification.
- invalid_observation: Follow correction when present. Check the observation's tool, purpose and input revision, and copy the exact entity and variant from its receipt. Use search observations with finish search, and dish-detail or menu observations with finish detail. Query again only when compatible current evidence is missing.
- condition_not_authorized: Keep the authorized scope. Choose a tool that can check it, or finish with the valid scoped search. Do not replace it with unfiltered detail or strip any requirement.
- intent_conflict: Keep the declaration already bound to this input and its hard conditions. Do not submit another intent for that input. Continue with compatible evidence or an applicable clarification. A fresh decision requires a new user input.
- input_changed: Reassess the newest accepted user input. Prior tool receipts can inform context, but a new recommendation needs a fresh, authorized observation for the current input revision.
- ingredients_unverified: Use finish clarify with dialogue.code "ingredients_unverified" and the current source_input_seq. Do not publish a card or infer an exclusion from missing ingredients.
- input_assessment_required: Supply the current intent. For budget_conflict, budget_base_missing, meal_type_unverified, taste_or_method_unverified or preference_needs_detail, use the matching dialogue.

FINALIZE: Use exactly one tool call per model response and leave assistant content empty. Multiple calls stop the Run before execution.
Use exact references from current observations, without model-written text or prices. Include alternative_refs only from a search with purpose "alternatives". Use finish no_results only for an executed empty formal search with current compatible intent, citing its search observation. An empty restaurant menu supports detail for that restaurant.
For insufficient_evidence, use finish clarify with only kind, locale and issue {obs_id,code}. The approved codes price_unknown, price_not_listed and hours_unknown must appear in that observation's warnings.
For necessary ambiguity, conflicting/missing budget or a hard condition the Catalog cannot verify, use finish clarify with kind, locale and dialogue {code,source_input_seq}. Use the current input_seq and the most specific approved code. Omit issue, refs and text for a dialogue.
Use locale zh-CN for Chinese and en for English. Use finish chat for a greeting that needs no Catalog facts.`

// WithCatalog installs the dining tools on the same Runner used by Calculator.
// The caller supplies the verified read-only Catalog and its startup digest.
func WithCatalog(c rt.Config, db *sql.DB, digest string) rt.Config {
	if db == nil {
		return c
	}
	c.Instruction = catalogAgentInstruction
	c.RunContext = func(ctx context.Context, ledger rt.Ledger) ([]model.Message, error) {
		worker, ok := ledger.(*live)
		if !ok {
			return nil, rt.Fault("unbound_call")
		}
		return worker.catalogConversationContext(ctx, digest)
	}
	for _, def := range catalogDeclarations() {
		c.Tools = append(c.Tools, rt.ToolDefinition{
			Declaration: def,
			// The Runner checks envelope and JSON syntax before SDK dispatch.
			// Typed protocol checks produce the Catalog envelope at execution.
			Validate: func(args json.RawMessage) bool { return json.Valid(args) },
			Execute: func(ctx context.Context, ledger rt.Ledger, step rt.Step, callID string, args json.RawMessage) (rt.Receipt, error) {
				worker, ok := ledger.(*live)
				if !ok {
					return rt.Receipt{}, rt.Fault("unbound_call")
				}
				wire, err := worker.executeCatalogTool(ctx, db, digest, catalogToolCall{Step: step, Name: def.Name, ID: callID, Args: args, RequireIntent: true})
				if err != nil {
					return rt.Receipt{}, err
				}
				var outcome catalogReceipt
				if err := json.Unmarshal(wire, &outcome); err != nil {
					return rt.Receipt{}, err
				}
				return rt.Receipt{Wire: wire, Status: outcome.Status, Committed: def.Name == "finish" && outcome.Status == "ok"}, nil
			},
		})
	}
	return c
}

func catalogDeclarations() []tool.Declaration {
	str := &tool.Schema{Type: "string"}
	integer := &tool.Schema{Type: "integer"}
	array := func(item *tool.Schema) *tool.Schema { return &tool.Schema{Type: "array", Items: item} }
	obj := func(fields map[string]*tool.Schema, required ...string) *tool.Schema {
		return &tool.Schema{Type: "object", Properties: fields, Required: required, AdditionalProperties: false}
	}
	enum := func(values ...string) *tool.Schema {
		members := make([]any, 0, len(values))
		for _, value := range values {
			members = append(members, value)
		}
		return &tool.Schema{Type: "string", Enum: members}
	}
	asOf := enum("current", "shown")
	asOf.Description = "Use shown when comparing previously displayed cards or when asking their price without asking for a fresh price. Use current for an explicit fresh-price request or a dish not yet displayed."
	inputRef := obj(map[string]*tool.Schema{
		"restaurant_id": str, "food_id": str, "variant_id": str,
		"source_message_id": {Type: "string", Description: "The exact assistant source message for an earlier card. Include it with either shown or current when referring to that card."},
	}, "restaurant_id", "food_id")
	entityRef := obj(map[string]*tool.Schema{"restaurant_id": str, "food_id": str, "variant_id": str}, "restaurant_id")
	filter := obj(map[string]*tool.Schema{
		"q": &tool.Schema{Type: "string", Description: "Specific name or alias substring only."}, "restaurant_id": str,
		"category": str, "max_price_fen": &tool.Schema{Type: "integer", Description: "One-off price filter only. A confirmed meal budget goes in intent.budget."},
		"at": &tool.Schema{Type: "string", Description: "One-off RFC3339 time filter. A confirmed meal time goes in changes."},
	})
	change := obj(map[string]*tool.Schema{
		"field": enum("restaurant_id", "food_id", "category", "q", "at", "excluded_food_ids", "excluded_restaurant_ids"),
		"op":    enum("set", "clear"), "value": &tool.Schema{Description: "Required for set. Omit for clear. Budget belongs in intent.budget. Use previous_recommendations for excluded_food_ids. For excluded_restaurant_ids, only set with previous_recommendation_restaurant is allowed."},
		"source_input_seq": integer,
	}, "field", "op", "source_input_seq")
	intent := obj(map[string]*tool.Schema{
		"kind": enum("recommend", "fact"), "source_input_seq": integer,
		"clauses": array(obj(map[string]*tool.Schema{
			"kind": enum(catalogIntentKinds...), "value": str, "strength": enum("hard", "soft"), "quote": str,
		}, "kind", "value", "strength", "quote")),
		"budget": obj(map[string]*tool.Schema{
			"op": enum("lt", "lte", "raise", "keep"), "quote": str, "amount_fen": integer, "delta_fen": integer, "ceiling_fen": integer,
		}, "op", "quote"),
	}, "kind", "source_input_seq", "clauses")
	searchFields := func() map[string]*tool.Schema {
		return map[string]*tool.Schema{"purpose": enum("discover", "recommend", "alternatives"),
			"filter": filter, "changes": &tool.Schema{Type: "array", Items: change,
				Description: "Use only for authorized non-budget task changes, such as meal time. Omit inherited conditions."},
			"cursor": str, "limit": integer, "intent": intent}
	}
	restaurants := searchFields()
	restaurants["restaurant_ids"] = array(str)
	restaurantIntent := *intent
	restaurantIntent.Description = "For a user-facing discovery, send kind=fact, the current source_input_seq, and clauses (use [] for an unconstrained list) on the first call. Internal entity resolution may omit intent."
	restaurants["intent"] = &restaurantIntent
	finalRef := obj(map[string]*tool.Schema{"obs_id": str, "entity_ref": entityRef}, "obs_id")
	factFields := array(enum(catalogPublicFactFields...))
	// The enum constrains the item values in the model-facing schema. Let the
	// Go parser reject malformed items, so the SDK retains the rejection receipt
	// instead of converting the failed tool exchange into an unbound user input.
	factFields.Items.Type = ""
	return []tool.Declaration{
		{Name: "search_dishes", Description: "Find visible dishes and exact variants. Recommend filters to confirmed single main meals. Declare current meal intent. Put a budget operation in intent.budget and an authorized meal time in changes. For a one-off price-cap check by dish name, include filter.max_price_fen if the dish is within the current meal scope. " +
			"Publish an answered scoped Fact with finish search using this Observation. " +
			"limit sets the candidate page size. Default 3, maximum 5.", InputSchema: obj(searchFields(), "purpose")},
		{Name: "search_restaurants", Description: "Find restaurants by stored name or exact IDs. For a user-facing list or hours search, start with purpose discover and intent.kind=fact. Cite that Observation in finish search. Discovery without intent is for internal entity resolution. For food at a named restaurant, use its exact ID to read get_restaurant_menu next. A budget or dish filter requires an eligible representative dish.", InputSchema: obj(restaurants, "purpose")},
		{Name: "get_dish_details", Description: "Read one exact dish when exact detail or variant facts are needed. Cite this tool for finish detail about that dish. " +
			"If a current scoped Fact search already answers the question, keep that scoped search. " +
			"For comparisons, make one call and wait for its receipt before querying the next card. Include the source message ID for a historical card. Use original for the selected variant and all only when requested.", InputSchema: obj(map[string]*tool.Schema{
			"ref": inputRef, "variants": enum("original", "all"), "as_of": asOf,
		}, "ref")},
		{Name: "get_restaurant_menu", Description: "List the captured menu for one exact restaurant, with all active variants per food. Cite this observation with finish detail for that restaurant or dishes returned by this tool. Default 20 foods, maximum 50. Supply an exact restaurant ID or a verified restaurant observation reference.", InputSchema: obj(map[string]*tool.Schema{
			"restaurant_id": str, "ref": obj(map[string]*tool.Schema{"restaurant_id": str, "obs_id": str}, "restaurant_id", "obs_id"),
			"at": str, "cursor": str, "limit": integer,
		})},
		{Name: "finish", Description: "Submit the final answer using current, authorized Observations. " +
			"For a scoped Fact answered by search_dishes or search_restaurants, use kind=search with the exact returned entity, even for one match. Reuse the search Observation. " +
			"Use kind=detail with get_dish_details or get_restaurant_menu when exact detail is needed and the detail Observation supports the scope. " +
			"For kind=no_results, cite an executed formal search with status=empty in this input revision. Omit entity_ref from each primary ref. " +
			`Example: {"kind":"no_results","locale":"zh-CN","refs":[{"obs_id":"EMPTY_OBS_ID"}]}. ` +
			"A rejected query, an empty menu, or insufficient_evidence cannot establish an empty search. An empty result applies only to the verified visible search scope. Keep unknowns unknown. " +
			"After an invalid_observation for no_results, check the existing empty search and resubmit only its obs_id if the ref contained an entity. " +
			"For a recommendation, select at most 3 dishes including alternatives. Select fewer when fewer qualify, and never pad with dishes that fail a hard condition or lack evidence. " +
			"Use alternative_refs only for observations produced with purpose alternatives. Follow a rejection's correction field using existing valid evidence. A correct commit ends this Run. " +
			"For a current Fact question, choose fact_fields: ingredients for main ingredients, cuisine for cuisine, and spice_level for spiciness. " +
			"For a label comparison, use kind=compare with at least two different dishes. Use comparison.dimensions=[] when only comparing labels. " +
			"Select field names only. Go writes the answer from each cited current Fact Observation's menu_labels. " +
			"If the required evidence is missing, obtain a valid current Fact Observation or use the applicable clarification.", InputSchema: obj(map[string]*tool.Schema{
			"kind": enum("recommend", "search", "compare", "detail", "clarify", "no_results", "chat"),
			"refs": array(finalRef), "alternative_refs": array(finalRef), "reason_codes": array(enum(catalogFinishReasons...)),
			"fact_fields": factFields,
			"comparison":  obj(map[string]*tool.Schema{"dimensions": array(enum(catalogComparisonDimensions...)), "preferred_ref": entityRef}, "dimensions"),
			"issue":       obj(map[string]*tool.Schema{"obs_id": str, "code": enum("price_unknown", "price_not_listed", "hours_unknown")}, "obs_id", "code"),
			"dialogue": obj(map[string]*tool.Schema{
				"code": enum(slices.Sorted(maps.Keys(catalogDialogueQuestions))...), "source_input_seq": integer,
			}, "code", "source_input_seq"),
			"locale": enum("zh-CN", "en"),
		}, "kind", "locale")},
	}
}
