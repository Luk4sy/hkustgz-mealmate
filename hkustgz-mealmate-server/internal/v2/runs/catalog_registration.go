package runs

import (
	"context"
	"database/sql"
	"encoding/json"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

const catalogAgentInstruction = `You are MealMate, a campus dining assistant. All prices are integer fen (15 yuan = 1500). Use
search_dishes with purpose "recommend" to choose an individual meal, including when the user gives only a budget or meal time. This purpose already excludes drinks,
add-ons, and non-main-meal items. Use filter.q only to match a specific name or alias, not for concepts such as lunch, meat, or a general preference.
Respect precise dish or restaurant requirements by querying verified names/IDs or stored categories. Use only Catalog facts. A preference such as "prefer meat"
can guide your choice among items with an explicit meat word in their verified name, without claiming verified ingredients. Do not ask for optional parameters.
TASK CONDITIONS: A budget explicitly supplied for a meal recommendation is a task condition, including the first budget in a new conversation.
Put it in changes, never only in filter. Example: the current input_seq is 1 and the user asks for a meal under 18 yuan:
{"purpose":"recommend","changes":[{"field":"max_price_fen","op":"set","value":1800,"source_input_seq":1}]}.
Likewise use changes to bind an explicitly requested meal time. For lunch without a clock time, use 12:30 campus time on the intended day.
A filter is disposable and never updates the task. Use it only for one-off refinements. Omit already bound conditions unless the current user changes them.
Before finish, check the search receipt. If the user explicitly supplied a new budget and your query only filtered for it, correct that with a changes entry first.
The structured conversation context carries existing task conditions and the latest verified options. Preserve the previous confirmed budget unless the current user explicitly changes it.
When the user asks for different dishes or to exclude previously recommended dishes, call search_dishes with a changes entry
{ "field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq": <current sequence> }.
The server derives the exclusion IDs from committed recommendations in this conversation. Do not specify IDs in that change.
When the user refers to an earlier card, resolve its position in that assistant message's items, and pass its exact IDs and source_message_id to get_dish_details.
Use as_of "shown" for the price or specification displayed on the card and as_of "current" for current menu facts. For historical comparisons, get a detail observation for each card.
Use exactly one tool call per response and leave assistant content empty. Finish with ordered references from current observations, never supply text or prices.
If a tool is rejected, use its code to correct the call. For an executed empty dish or restaurant search, finish no_results citing that observation. An empty restaurant menu supports detail for its exact restaurant. For insufficient evidence,
finish clarify with issue {obs_id,code} selecting price_unknown, price_not_listed, or hours_unknown from the observation warnings.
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
				wire, err := worker.executeCatalogTool(ctx, db, digest, catalogToolCall{Step: step, Name: def.Name, ID: callID, Args: args})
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
	enum := func(values ...any) *tool.Schema { return &tool.Schema{Type: "string", Enum: values} }
	inputRef := obj(map[string]*tool.Schema{
		"restaurant_id": str, "food_id": str, "variant_id": str, "source_message_id": str,
	}, "restaurant_id", "food_id")
	entityRef := obj(map[string]*tool.Schema{"restaurant_id": str, "food_id": str, "variant_id": str}, "restaurant_id")
	filter := obj(map[string]*tool.Schema{
		"q": &tool.Schema{Type: "string", Description: "Specific name or alias substring only."}, "restaurant_id": str,
		"category": str, "max_price_fen": &tool.Schema{Type: "integer", Description: "One-off price filter only. An explicit meal budget goes in changes."},
		"at": &tool.Schema{Type: "string", Description: "One-off RFC3339 time filter. A confirmed meal time goes in changes."},
	})
	change := obj(map[string]*tool.Schema{
		"field": enum("restaurant_id", "food_id", "category", "q", "max_price_fen", "at", "excluded_food_ids"),
		"op":    enum("set", "clear"), "value": &tool.Schema{Description: "Required for set. Omit for clear. Budget is integer fen. excluded_food_ids expects previous_recommendations."},
		"source_input_seq": integer,
	}, "field", "op", "source_input_seq")
	searchFields := func() map[string]*tool.Schema {
		return map[string]*tool.Schema{"purpose": enum("discover", "recommend", "alternatives"),
			"filter": filter, "changes": &tool.Schema{Type: "array", Items: change,
				Description: "Store any user-specified meal budget or time, including the first budget, using the current input_seq. Omit inherited conditions."},
			"cursor": str, "limit": integer}
	}
	restaurants := searchFields()
	restaurants["restaurant_ids"] = array(str)
	finalRef := obj(map[string]*tool.Schema{"obs_id": str, "entity_ref": entityRef}, "obs_id")
	return []tool.Declaration{
		{Name: "search_dishes", Description: "Find visible dishes and exact variants. Recommend filters to confirmed single main meals. Put explicit task budget/time in changes, e.g. 18 yuan is 1800 fen. Default 3, maximum 5.", InputSchema: obj(searchFields(), "purpose")},
		{Name: "search_restaurants", Description: "Find restaurants by stored name or exact IDs. A budget or dish filter requires an eligible representative dish.", InputSchema: obj(restaurants, "purpose")},
		{Name: "get_dish_details", Description: "Read price and specification for one exact dish. Include the source message ID for a historical card. Use shown for displayed facts and current for the current menu. Use original for a selected variant and all when requested.", InputSchema: obj(map[string]*tool.Schema{
			"ref": inputRef, "variants": enum("original", "all"), "as_of": enum("current", "shown"),
		}, "ref")},
		{Name: "get_restaurant_menu", Description: "List a restaurant's captured menu with all active variants per food. Default 20 foods, maximum 50. Use an exact restaurant ID or a verified restaurant observation reference.", InputSchema: obj(map[string]*tool.Schema{
			"restaurant_id": str, "ref": obj(map[string]*tool.Schema{"restaurant_id": str, "obs_id": str}, "restaurant_id", "obs_id"),
			"at": str, "cursor": str, "limit": integer,
		})},
		{Name: "finish", Description: "Submit the final answer as verified observations and exact entity references. No free text or prices. A correct commit ends this Run.", InputSchema: obj(map[string]*tool.Schema{
			"kind": enum("recommend", "search", "compare", "detail", "clarify", "no_results", "chat"),
			"refs": array(finalRef), "alternative_refs": array(finalRef), "reason_codes": array(str),
			"comparison": obj(map[string]*tool.Schema{"dimensions": array(str), "preferred_ref": entityRef}, "dimensions"),
			"issue":      obj(map[string]*tool.Schema{"obs_id": str, "code": enum("price_unknown", "price_not_listed", "hours_unknown")}, "obs_id", "code"),
			"locale":     enum("zh-CN", "en"),
		}, "kind", "locale")},
	}
}
