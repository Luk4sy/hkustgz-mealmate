package main

import (
	"encoding/json"
	"strings"
	"testing"
)

const phase1BPublicFactSetup = phase1LabelTable + `
UPDATE restaurant SET name='北方家宴' WHERE id='r1';
UPDATE food SET name='鸡蛋盖饭' WHERE id='f7';
`

type phase1BPublicDish struct {
	restaurantID, foodID, name string
	price                      int64
}

func TestSlice3Phase1BPublicFactAnswerStates(t *testing.T) {
	for _, tc := range []struct {
		name, question, restaurantName, kind, field, heading, value string
		dish                                                        phase1BPublicDish
		private                                                     phase1Labels
	}{
		{
			"ingredients", "北方家宴的土豆盖饭标了哪些主要食材？", "北方家宴", "search", "ingredients", "目录主要食材", "土豆、米饭或藜麦",
			phase1BPublicDish{"r1", "f2", "土豆盖饭", 1000}, phase1F2Labels,
		},
		{
			"cuisine_current_detail", "查北方家宴土豆盖饭当前目录的菜系。", "北方家宴", "detail", "cuisine", "目录菜系", "粤菜",
			phase1BPublicDish{"r1", "f2", "土豆盖饭", 1000}, phase1F2Labels,
		},
		{
			"recorded_spicy", "兰州拉面的鸡蛋盖饭在目录里标的是辣还是不辣？", "兰州拉面", "search", "spice_level", "目录辣度", "辣",
			phase1BPublicDish{"r2", "f7", "鸡蛋盖饭", 900}, phase1F7Labels,
		},
		{
			"recorded_nonspicy", "北方家宴的土豆盖饭在目录里标的是辣还是不辣？", "北方家宴", "search", "spice_level", "目录辣度", "不辣",
			phase1BPublicDish{"r1", "f2", "土豆盖饭", 1000}, phase1F2Labels,
		},
		{
			"unknown_spice", "北方家宴的番茄盖饭有辣度记录吗？", "北方家宴", "search", "spice_level", "目录辣度", "目录未提供",
			phase1BPublicDish{"r1", "f3", "番茄盖饭", 1200}, phase1UnknownLabels,
		},
		{
			"unknown_cuisine", "北方家宴的番茄盖饭有菜系记录吗？", "北方家宴", "search", "cuisine", "目录菜系", "目录未提供",
			phase1BPublicDish{"r1", "f3", "番茄盖饭", 1200}, phase1UnknownLabels,
		},
		{
			"not_applicable", "北方家宴的鸡肉盖饭在目录中的辣度是什么状态？", "北方家宴", "search", "spice_level", "目录辣度", "不适用",
			phase1BPublicDish{"r1", "f4", "鸡肉盖饭", 1300}, phase1Labels{"cuisine": phase1Unknown, "ingredients": phase1NA, "spice_level": phase1NA},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := phase1Fixture(t, phase1BPublicFactSetup)
			run := f.start(t, f.conversation(t), "public-fact", tc.question)
			run.rawCatalog = true
			var candidates slice3Receipt
			if tc.kind == "detail" {
				// A verified food identity enables current detail without substituting
				// detail for a hard keyword-scoped search.
				candidates = phase1BPublicFactSearch(t, run, "",
					remediationClause{"restaurant", tc.dish.restaurantID, "hard", tc.restaurantName},
					remediationClause{"food", tc.dish.foodID, "hard", tc.dish.name})
			} else {
				candidates = phase1BPublicFactSearch(t, run, tc.dish.name,
					remediationClause{"restaurant", tc.dish.restaurantID, "hard", tc.restaurantName},
					remediationClause{"dish_keyword", tc.dish.name, "hard", tc.dish.name})
			}
			private := phase1BPublicCandidate(t, candidates, tc.dish)
			ref := slice3Dish(tc.dish.restaurantID, tc.dish.foodID)
			observation := candidates
			if tc.kind == "detail" {
				observation = run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
				requireSlice3Detail(t, "verified current variant", observation, ref, tc.dish.price)
				private = slice3Decode[phase1Dish](t, observation.Data)
			}
			phase1CheckLabels(t, "verified Fact input", private.Labels, tc.private)
			t.Logf("recorded current Fact tool labels for %s before finish: %s", tc.dish.foodID, private.Labels)

			published := run.publish(slice3Encode(t, map[string]any{
				"kind": tc.kind, "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(observation, ref)},
				"fact_fields": []string{tc.field},
			}))
			requireSlice3DishResult(t, published, tc.kind, ref, tc.dish.price)
			phase1BPublicRequireFactLine(t, published.Text, tc.heading, tc.value)
			for _, heading := range []string{"目录主要食材", "目录菜系", "目录辣度"} {
				if heading != tc.heading && strings.Contains(published.Text, heading) {
					t.Errorf("public answer rendered unrequested %q: %s", heading, published.Text)
				}
			}
			if tc.field == "ingredients" {
				for _, caveat := range []string{"完整配料表", "未列出"} {
					if !strings.Contains(published.Text, caveat) {
						t.Errorf("public ingredient answer did not qualify incomplete evidence (%q): %s", caveat, published.Text)
					}
				}
			}
			phase1BPublicRequireStoredResult(t, run, published)
		})
	}
}

func TestSlice3Phase1BPublicFactAnswersKeepSelectionOrder(t *testing.T) {
	for _, tc := range []struct {
		kind, question string
		fields         []string
	}{
		{"compare", "比较这些盖饭的目录辣度。", []string{"spice_level"}},
		{"search", "查一下这些盖饭在目录里的菜系和辣度。", []string{"cuisine", "spice_level"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			f := phase1Fixture(t, phase1BPublicFactSetup+`UPDATE food SET active=0 WHERE id NOT IN ('f2','f3','f7');`)
			run := f.start(t, f.conversation(t), "ordered-public-facts", tc.question)
			run.rawCatalog = true
			observation := phase1BPublicFactSearch(t, run, "盖饭", remediationClause{"dish_keyword", "盖饭", "hard", "盖饭"})
			order := []phase1BPublicDish{{"r2", "f7", "鸡蛋盖饭", 900}, {"r1", "f2", "土豆盖饭", 1000}, {"r1", "f3", "番茄盖饭", 1200}}
			if tc.kind == "compare" {
				order = order[:2]
			}
			refs := make([]slice3FinishRef, 0, len(order))
			for _, dish := range order {
				private := phase1BPublicCandidate(t, observation, dish)
				if len(private.Labels) == 0 {
					t.Fatalf("expected private Fact labels for %s before finish", dish.foodID)
				}
				refs = append(refs, slice3Select(observation, slice3Dish(dish.restaurantID, dish.foodID)))
			}
			t.Logf("current Fact Observation contains %d selected foods with labels before finish", len(refs))
			proposal := map[string]any{"kind": tc.kind, "locale": "zh-CN", "refs": refs, "fact_fields": tc.fields}
			if tc.kind == "compare" {
				proposal["comparison"] = map[string]any{"dimensions": []string{}}
			}
			published := run.publish(slice3Encode(t, proposal))
			if published.Kind != tc.kind || len(published.Items) != len(order) || len(published.Alternatives) != 0 {
				t.Fatalf("unexpected public selection: %+v", published)
			}
			for i, dish := range order {
				requireSlice3Item(t, published.Items[i], slice3Dish(dish.restaurantID, dish.foodID), dish.price)
				if published.Items[i].Name != dish.name {
					t.Errorf("public item name %q, want %q", published.Items[i].Name, dish.name)
				}
			}
			var sections []string
			remaining := published.Text
			for i, dish := range order {
				start := strings.Index(remaining, dish.name)
				if start < 0 {
					t.Fatalf("public Fact text did not follow selected dish order %v: %s", order, published.Text)
				}
				remaining = remaining[start+len(dish.name):]
				if i+1 == len(order) {
					sections = append(sections, remaining)
					break
				}
				end := strings.Index(remaining, order[i+1].name)
				if end < 0 {
					t.Fatalf("public Fact text lacks the next selected dish %q: %s", order[i+1].name, published.Text)
				}
				sections = append(sections, remaining[:end])
			}
			phase1BPublicRequireFactLine(t, sections[0], "目录辣度", "辣")
			phase1BPublicRequireFactLine(t, sections[1], "目录辣度", "不辣")
			if tc.kind == "search" {
				phase1BPublicRequireFactLine(t, sections[0], "目录菜系", "川菜")
				phase1BPublicRequireFactLine(t, sections[1], "目录菜系", "粤菜")
				phase1BPublicRequireFactLine(t, sections[2], "目录辣度", "目录未提供")
				phase1BPublicRequireFactLine(t, sections[2], "目录菜系", "目录未提供")
			}
			phase1BPublicRequireStoredResult(t, run, published)
		})
	}
}

func phase1BPublicFactSearch(t *testing.T, run *slice3Run, keyword string, clauses ...remediationClause) slice3Receipt {
	t.Helper()
	got := run.tool("search_dishes", slice3Encode(t, map[string]any{
		"purpose": "discover", "limit": 5, "filter": map[string]string{"q": keyword},
		"intent": remediationIntent{Kind: "fact", Seq: 1, Clauses: clauses},
	}))
	requireSlice3Receipt(t, "verified Fact discovery", got, "ok", "")
	return got
}

func phase1BPublicCandidate(t *testing.T, got slice3Receipt, dish phase1BPublicDish) phase1Dish {
	t.Helper()
	for _, item := range slice3Decode[phase1SearchPage](t, got.Data).Items {
		if item.Ref == slice3Dish(dish.restaurantID, dish.foodID) && int64(item.Price) == dish.price && item.Name == dish.name {
			return item
		}
	}
	t.Fatalf("Fact receipt did not contain verified dish %+v: %s", dish, got.Data)
	return phase1Dish{}
}

func phase1BPublicRequireFactLine(t *testing.T, text, heading, value string) {
	t.Helper()
	positions := strings.Split(text, heading)
	for _, rest := range positions[1:] {
		// Each field has its own text segment. A value from a later field (or a
		// second dish) cannot satisfy this check.
		segment, _, _ := strings.Cut(rest, "\n")
		if value == "辣" && strings.Contains(segment, "不辣") {
			continue
		}
		if strings.Contains(segment, value) {
			return
		}
	}
	t.Errorf("public answer lacks %s conveying %q: %q", heading, value, text)
}

func phase1BPublicRequireStoredResult(t *testing.T, run *slice3Run, published slice3Published) {
	t.Helper()
	var stored string
	var version int
	if err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT payload_json, schema_version FROM v2_recommendation_result WHERE run_id=?`, run.id).Scan(&stored, &version); err != nil {
		t.Fatal(err)
	}
	fields := slice3Decode[map[string]json.RawMessage](t, []byte(stored))
	for _, key := range []string{"kind", "text", "items", "alternatives"} {
		if _, exists := fields[key]; !exists {
			t.Errorf("persisted result is missing existing field %q", key)
		}
	}
	if version != 1 || len(fields) != 4 || slice3Decode[string](t, fields["text"]) != published.Text {
		t.Fatalf("persisted Result version or text differs from the committed public result: version=%d payload=%s", version, stored)
	}
	phase1GuardNoLabel(t, "persisted public result", []byte(stored))
	if strings.Contains(stored, `"fact_fields"`) {
		t.Errorf("private finish selector leaked into persisted Result: %s", stored)
	}
	phase1CheckNoPrivateLabelData(t, []byte(stored))
}
