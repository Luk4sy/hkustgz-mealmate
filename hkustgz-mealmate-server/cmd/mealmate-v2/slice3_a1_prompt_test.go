package main

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestSlice3A1PromptRestaurantResolverExample(t *testing.T) {
	f := phase1Fixture(t, "UPDATE restaurant SET name='北方家宴' WHERE id='r1';")
	run := f.start(t, f.conversation(t), "prompt-resolver", "帮我推荐北方家宴的菜。")
	run.rawCatalog = true

	// Execute the example actually delivered to the model through SDK. Its
	// presence and authority boundaries are deterministic, unlike model choice.
	const restaurantName = "北方家宴"
	example := regexp.MustCompile(`(?m)^search_restaurants\((\{[^\r\n]*\})\)$`)
	var resolver string
	for _, msg := range run.next.Request.Messages {
		if msg.Role != model.RoleSystem {
			continue
		}
		for _, call := range example.FindAllStringSubmatch(msg.Content, -1) {
			var args struct {
				Purpose string            `json:"purpose"`
				Filter  map[string]string `json:"filter"`
				Intent  json.RawMessage   `json:"intent"`
				Changes json.RawMessage   `json:"changes"`
			}
			if err := json.Unmarshal([]byte(call[1]), &args); err != nil || args.Filter["q"] != restaurantName {
				continue
			}
			if args.Purpose != "discover" || args.Intent != nil || args.Changes != nil ||
				args.Filter["restaurant_id"] != "" {
				t.Fatalf("prompt's resolver example binds intent, changes state, or uses a name as ID: %s", call[1])
			}
			resolver = call[1]
		}
	}
	if resolver == "" {
		t.Fatal("Catalog system prompt has no unbound restaurant name resolver example")
	}

	lookup := run.tool("search_restaurants", resolver)
	requireSlice3Receipt(t, "runtime executes the prompt's resolver example", lookup, "ok", "")
	resolved := slice3Decode[struct {
		Items []struct {
			ID   string `json:"restaurant_id"`
			Name string `json:"name"`
		} `json:"items"`
	}](t, lookup.Data)
	if len(resolved.Items) != 1 || resolved.Items[0].Name != restaurantName || resolved.Items[0].ID != "r1" {
		t.Fatalf("unexpected Catalog identity: %s", lookup.Data)
	}

	// A real search with a new recommendation declaration in the same input
	// would conflict if the example had already bound a Fact declaration.
	search := run.tool("search_dishes", slice3Encode(t, map[string]any{
		"purpose": "recommend",
		"intent": map[string]any{
			"kind": "recommend", "source_input_seq": 1,
			"clauses": []map[string]string{{
				"kind": "restaurant", "value": resolved.Items[0].ID,
				"strength": "hard", "quote": restaurantName,
			}},
		},
	}))
	requireSlice3Receipt(t, "same input can bind Recommend", search, "ok", "")
	candidates := slice3Decode[struct {
		Items []struct {
			Ref catalog.Reference `json:"ref"`
		} `json:"items"`
	}](t, search.Data)
	if len(candidates.Items) == 0 {
		t.Fatal("recommendation returned no candidates")
	}
	ref := candidates.Items[0].Ref
	result := run.finish("recommend", "zh-CN", slice3Select(search, ref))
	if len(result.Items) != 1 || result.Items[0].Reference != ref || ref.RestaurantID != "r1" {
		t.Fatalf("published recommendation does not match the resolved restaurant: %+v", result)
	}
}
