package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSpokenMenuConstraints(t *testing.T) {
	const request = "中午想来碗面，手头就十五块"
	const valid = `{"meal":"lunch","keyword":"面","max_budget_yuan":"15"}`
	for _, tc := range []struct {
		name, text, args string
		ok               bool
	}{
		{"spoken budget", request, valid, true},
		{"omit budget", request, `{"meal":"lunch","keyword":"面"}`, false},
		{"alter budget", request, strings.Replace(valid, "15", "50", 1), false},
		{"lower bound", "中午想来碗面，至少十五块", valid, false},
		{"wrong meal", request, strings.Replace(valid, "lunch", "dinner", 1), false},
		{"missing keyword", request, `{"meal":"lunch","max_budget_yuan":"15"}`, false},
		{"invented exclusion", request, strings.TrimSuffix(valid, "}") + `,"exclusions":["别加辣"]}`, false},
		{"zero budget", "来碗面，手头就零块", `{"keyword":"面","max_budget_yuan":"0"}`, true},
		{"zero is not unlimited", "来碗面，手头就零块", `{"keyword":"面","max_budget_yuan":null}`, false},
		{"no budget", "来碗面", `{"keyword":"面","max_budget_yuan":null}`, true},
		{"compound", "第二个在哪？另外我花生过敏", `{"exclusions":["我花生过敏"]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var args menuArgs
			if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
				t.Fatal(err)
			}
			c, err := args.criteria(friday())
			if err != nil || args.matchesSpeech(tc.text, c) != tc.ok {
				t.Fatalf("request %q, args %s, err %v", tc.text, tc.args, err)
			}
		})
	}
}

func TestSpokenReselectionKeepsBudget(t *testing.T) {
	for _, retryBudget := range []string{"15", "18"} {
		t.Run(retryBudget, func(t *testing.T) {
			db := foodDB(t)
			_, err := db.Exec(`UPDATE food SET name='青菜面';
INSERT INTO food(id,code,name,restaurant_id,variants_json,source_csv_row,workbook_sha256,review_hold)
VALUES('f2','f2','番茄面','r','[{"variant_id":"other","price_yuan":12,"active":true}]',2,lower(hex(zeroblob(32))),0)`)
			if err != nil {
				t.Fatal(err)
			}
			attempt := 0
			pick := func(_ context.Context, _ string, search menuTool) ([]string, error) {
				attempt++
				budget := "15"
				if attempt > 1 {
					budget = retryBudget
				}
				meal, keyword := "lunch", "面"
				options, err := search(menuArgs{Meal: &meal, Keyword: &keyword, Budget: &budget})
				if err != nil {
					return nil, err
				}
				if attempt == 1 {
					if len(options) != 2 {
						t.Fatalf("first offer %v", options)
					}
					_, err = db.Exec(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',18) WHERE id='f'`)
					return []string{"cheap"}, err
				}
				if len(options) != 1 || options[0].ID != "other" {
					t.Fatalf("second offer %v", options)
				}
				return []string{"other"}, nil
			}
			raw, err := recommendation(db, friday, true, pick)(t.Context(), Request{UserID: "a", Text: "中午想来碗面，手头就十五块"})
			var out answer
			if err != nil || json.Unmarshal(raw, &out) != nil || attempt != 2 {
				t.Fatal(string(raw), err, attempt)
			}
			if retryBudget == "18" {
				if out.Kind != "clarification" || len(out.Cards) != 0 {
					t.Fatal(out)
				}
			} else if out.Kind != "recommendation" || len(out.Cards) != 1 || out.Cards[0].VariantID != "other" {
				t.Fatal(out)
			}
		})
	}
}
