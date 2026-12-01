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

const catalogAgentInstruction = `You are MealMate, a campus dining assistant. All prices are integer fen (15 yuan = 1500). Use
search_dishes with purpose "recommend" to choose an individual meal, including when the user gives only a budget or meal time. This purpose already excludes drinks,
add-ons, and non-main-meal items. Use filter.q only to match a specific name or alias, not for concepts such as lunch, meat, or a general preference.
Respect precise dish or restaurant requirements by querying verified names/IDs or stored categories. Use only Catalog facts. A preference such as "prefer meat"
can guide your choice among items with an explicit meat word in their verified name, without claiming verified ingredients. Do not ask for optional parameters.
INPUT ASSESSMENT: The first meal search for the current input_seq must provide intent with kind "recommend", source_input_seq, and clauses (an array, even if empty).
For named dishes, meal times, categories, and restaurant IDs, use an explicit structured clause with a unique exact quote from the current user input before changing persisted filters.
Before submitting, compare your interpretation with the whole accepted user input and the server-owned pending constraints. Supply all hard conditions independently. "No pork" is exclude_ingredient, not a request to search for chicken. "Not spicy" and "not fried" are two independent hard clauses.
For clear requests without a verifiable condition, use the matching server-provided clarify code. Do not publish a recommendation when a hard condition cannot be verified.
User reconfirmation of a hard condition never creates menu evidence. To release one, only when the user explicitly removes it, submit a release clause with the previous kind:value and their exact removal quote. All other unresolved conditions stay in effect.
For soft preferences, use strength "soft" and a preference clause. Do not put it in q or a hard filter. A preference with no evidence may still leave budget-eligible options.
An explicit meal budget belongs in intent.budget. Use "lt" with amount_fen for strictly below, "lte" for inclusive limits, or "raise" with delta_fen and optional ceiling_fen. Use "keep" for an explicit unchanged budget.
For example, 15 yuan plus 2 up to 18 is delta_fen 200 and ceiling_fen 1800; Go resolves the previous budget and calculates the amount. Never send a computed absolute budget or store a one-off price check.
Use changes for other confirmed task conditions. For lunch without a clock time, use 12:30 campus time on the intended day. A disposable filter never updates the task.
Use exact restaurant IDs, obtained with search_restaurants when needed; do not put a restaurant name in a dish keyword.
For an independent restaurant list, include the current fact intent in the first search_restaurants call. Use purpose "discover" and leave meal conditions unchanged.
For "学校目前有什么餐厅？" with current input_seq 1 and no requested filters, call:
search_restaurants({"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}})
Use the returned Observation in finish search. Without a bound intent, discovery is for internal entity resolution only and cannot supply evidence for finish search, compare or no_results.
To request a different batch, include a hard replace_batch clause and the excluded_food_ids change, both with value previous_recommendations. The server derives the food IDs from committed recommendations.
To omit the last recommended restaurant, use a hard exclude_previous_restaurant clause and the excluded_restaurant_ids change with value previous_recommendation_restaurant. Clear a conflicting previous restaurant_id in the same change batch. Keep the budget and other conditions.
For ambiguous_restaurant_reference, use dialogue previous_restaurant_ambiguous. For a separate persisted-card price question use get_dish_details without changes. For an independent Catalog search, use intent.kind "fact" and purpose "discover". If the fact request is scoped by keyword, category or time, publish the scoped search instead of substituting an unfiltered detail.
If a tool returns input_assessment_required, send the current intention before continuing. If a tool returns budget_conflict, budget_base_missing, ingredients_unverified, meal_type_unverified, taste_or_method_unverified or preference_needs_detail, finish the corresponding dialogue.
Use exactly one tool call per response and leave assistant content empty. Two calls in one response stop the Run before execution.
Earlier cards carry source_message_id and ordered items. Copy the source and exact entity IDs into ref for both time modes.
A question such as "What did that one cost?" or "刚才那道菜多少钱？" about an earlier card uses as_of "shown". A request to look up its price now uses as_of "current".
For a comparison of the second and fourth previously displayed cards, issue only get_dish_details for card two with as_of "shown" and variants "original".
Wait for that receipt. On the next response issue only get_dish_details for card four, also with as_of "shown" and variants "original".
After both receipts, call finish compare once with both Observation refs in card order and comparison.dimensions ["price","variant","restaurant"]. Use as_of "current" when the user asks to update the facts.
For a one-off price-cap check of a named dish, if existing meal conditions allow the query, use search_dishes discover with a current fact intent.
Declare the named dish as a hard dish_keyword with its exact source quote. Put the name in filter.q and the one-off cap only in filter.max_price_fen (1500 for an inclusive 15 yuan cap). Check the resulting price evidence before finish.
If an existing meal filter would restrict a separate price check, resolve the exact dish and use get_dish_details current. Leave meal conditions unchanged.
A starting price or reference price cannot confirm the selling price. Do not treat it as meeting a budget.
For an opening-hours question, use search_restaurants with a current fact intent and filter.at, then finish search with the restaurant reference. Use dish or menu details when the user asks about food.
Recorded restaurant hours describe the Catalog schedule. They cannot confirm live opening or inventory.
When asked what there is to eat at a named restaurant, resolve its identity with search_restaurants, then use get_restaurant_menu for that restaurant. For the menu answer use finish detail with the menu observation and exact restaurant or dishes from it.
Use finish search only with search_dishes or search_restaurants observations. Use finish detail only with get_dish_details or get_restaurant_menu observations.
Include alternative_refs only from a search with purpose "alternatives". Omit them when no such evidence is needed.
Finish with exact references from the current Run's Observations. Do not supply text or prices. If a call is rejected, use its code to correct it. If finish returns a correction, fix the indicated field and reuse qualifying evidence already obtained.
For an executed empty dish or restaurant search, finish no_results citing that observation. An empty restaurant menu supports detail for its exact restaurant.
For insufficient_evidence, finish with only kind "clarify", locale, and issue {obs_id,code}. Use price_unknown, price_not_listed, or hours_unknown only when the observation has that warning.
For an ambiguous request, missing budget baseline, conflicting budget instructions, or a hard food condition the Catalog cannot verify, finish with kind "clarify", locale, and dialogue {code,source_input_seq}.
Use the current input_seq and the most specific approved dialogue code. Omit issue, refs and text for a dialogue question.
For Chinese input use locale zh-CN and for English use en. Use finish chat for a greeting that needs no Catalog facts.`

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
	return []tool.Declaration{
		{Name: "search_dishes", Description: "Find visible dishes and exact variants. Recommend filters to confirmed single main meals. Declare current meal intent. Put a budget operation in intent.budget and an authorized meal time in changes. For a one-off price-cap check by dish name, include filter.max_price_fen if the dish is within the current meal scope. Default 3, maximum 5.", InputSchema: obj(searchFields(), "purpose")},
		{Name: "search_restaurants", Description: "Find restaurants by stored name or exact IDs. For a user-facing list or hours search, start with purpose discover and intent.kind=fact. Cite that Observation in finish search. Discovery without intent is for internal entity resolution. For food at a named restaurant, use its exact ID to read get_restaurant_menu next. A budget or dish filter requires an eligible representative dish.", InputSchema: obj(restaurants, "purpose")},
		{Name: "get_dish_details", Description: "Read one exact dish. Cite this tool for finish detail about that dish. For comparisons, make one call and wait for its receipt before querying the next card. Include the source message ID for a historical card. Use original for the selected variant and all only when requested.", InputSchema: obj(map[string]*tool.Schema{
			"ref": inputRef, "variants": enum("original", "all"), "as_of": asOf,
		}, "ref")},
		{Name: "get_restaurant_menu", Description: "List the captured menu for one exact restaurant, with all active variants per food. Cite this observation with finish detail for that restaurant or dishes returned by this tool. Default 20 foods, maximum 50. Supply an exact restaurant ID or a verified restaurant observation reference.", InputSchema: obj(map[string]*tool.Schema{
			"restaurant_id": str, "ref": obj(map[string]*tool.Schema{"restaurant_id": str, "obs_id": str}, "restaurant_id", "obs_id"),
			"at": str, "cursor": str, "limit": integer,
		})},
		{Name: "finish", Description: "Submit the final answer using exact entity references. Search uses search_dishes or search_restaurants; detail uses get_dish_details or get_restaurant_menu. Use alternative_refs only for observations produced with purpose alternatives. Follow a rejection's correction field using existing valid evidence. A correct commit ends this Run.", InputSchema: obj(map[string]*tool.Schema{
			"kind": enum("recommend", "search", "compare", "detail", "clarify", "no_results", "chat"),
			"refs": array(finalRef), "alternative_refs": array(finalRef), "reason_codes": array(enum(catalogFinishReasons...)),
			"comparison": obj(map[string]*tool.Schema{"dimensions": array(enum(catalogComparisonDimensions...)), "preferred_ref": entityRef}, "dimensions"),
			"issue":      obj(map[string]*tool.Schema{"obs_id": str, "code": enum("price_unknown", "price_not_listed", "hours_unknown")}, "obs_id", "code"),
			"dialogue": obj(map[string]*tool.Schema{
				"code": enum(slices.Sorted(maps.Keys(catalogDialogueQuestions))...), "source_input_seq": integer,
			}, "code", "source_input_seq"),
			"locale": enum("zh-CN", "en"),
		}, "kind", "locale")},
	}
}
