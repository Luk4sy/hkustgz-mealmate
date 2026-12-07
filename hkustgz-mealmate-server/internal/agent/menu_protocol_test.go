package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const protocolCriteria = `{"at":"2026-11-26T12:00:00+08:00","meal":null,"keyword":null,"max_budget_yuan":null,"exclusions":[]}`
const zeroMenuCandidate = `{"food_id":"f1","variant_id":"v1","restaurant_id":"r1","food_name":"面","restaurant_name":"面馆","variant_name":null,"price_yuan":0,"source_ids":[]}`
const unknownMenuCandidate = `{"food_id":"f2","variant_id":"v2","restaurant_id":"r1","food_name":"粥","restaurant_name":"面馆","variant_name":"小份","price_yuan":null,"source_ids":["s1"]}`
const protocolIssue = `{"code":"dietary_evidence_missing","field":null,"message":"菜单无法逐菜核实。"}`

func protocolResult(status, candidates, alternatives, issues, warnings string) string {
	return `{"status":"` + status + `","data":{"query_id":"q1","criteria":` + protocolCriteria +
		`,"candidates":` + candidates + `,"alternatives":` + alternatives +
		`},"issues":` + issues + `,"warnings":` + warnings + `}`
}

func requireSameProtocolJSON(t *testing.T, got []byte, want string) {
	t.Helper()
	var left, right any
	if err := json.Unmarshal(got, &left); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &right); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(left, right) {
		t.Fatalf("wire result changed\n got %s\nwant %s", got, want)
	}
}

// AF-AT24 and AF-AT25 cover valid and invalid ToolResult wire shapes.
func TestToolResultContract(t *testing.T) {
	candidates := "[" + zeroMenuCandidate + "," + unknownMenuCandidate + "]"
	issues := "[" + protocolIssue + "]"
	success := protocolResult("success", candidates, "[]", "[]", "[]")
	partial := protocolResult("partial", candidates, "[]", "[]", `["只有两道菜符合条件"]`)
	alternative := strings.TrimSuffix(zeroMenuCandidate, "}") + `,"reason_code":"closed","difference_yuan":null}`
	empty := protocolResult("no_results", "[]", "["+alternative+"]", `[{"code":"no_matching_dishes","field":null,"message":"查无匹配"}]`, "[]")
	derived := func(status, issue string) string {
		return `{"status":"` + status + `","data":null,"issues":` + issue + `,"warnings":[]}`
	}
	clarify := derived("needs_clarification", issues)
	conflict := derived("constraint_conflict", `[{"code":"budget_conflict","field":"max_budget_yuan","message":"预算冲突","expected":"15","actual":"50"}]`)
	for _, tc := range []struct {
		name, raw string
		target    int
	}{
		{"success with zero and unknown prices", success, 2},
		{"partial count", partial, 3},
		{"confirmed empty with alternative", empty, 3},
		{"evidence missing", clarify, 3},
		{"budget conflict", conflict, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := decodeToolResult([]byte(tc.raw), tc.target)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			requireSameProtocolJSON(t, encoded, tc.raw)
		})
	}

	for _, tc := range []struct {
		name, raw string
		target    int
	}{
		{"missing data", strings.Replace(clarify, `"data":null,`, "", 1), 3},
		{"missing warnings", strings.TrimSuffix(clarify, `,"warnings":[]}`) + "}", 3},
		{"null issues", strings.Replace(clarify, issues, "null", 1), 3},
		{"null array element", strings.Replace(success, zeroMenuCandidate, "null", 1), 2},
		{"null candidates", strings.Replace(success, candidates, "null", 1), 2},
		{"unknown status", strings.Replace(clarify, "needs_clarification", "error", 1), 3},
		{"duplicate nested key", strings.Replace(success, `"at":`, `"at":null,"at":`, 1), 2},
		{"unknown nested key", strings.Replace(success, `"at":`, `"unexpected":0,"at":`, 1), 2},
		{"missing nullable candidate price", strings.Replace(success, `"price_yuan":0,`, "", 1), 2},
		{"missing nullable criteria field", strings.Replace(success, `"meal":null,`, "", 1), 2},
		{"invalid criteria time", strings.Replace(success, "2026-11-26T12:00:00+08:00", "12:00", 1), 2},
		{"success missing target", success, 3},
		{"partial met target", partial, 2},
		{"partial has no warning", strings.Replace(partial, `["只有两道菜符合条件"]`, "[]", 1), 3},
		{"technical error cannot be partial", strings.Replace(partial, `"partial"`, `"error"`, 1), 3},
		{"no results with candidates", strings.Replace(empty, `"candidates":[]`, `"candidates":`+candidates, 1), 3},
		{"no results without reason", strings.Replace(empty, `[{"code":"no_matching_dishes","field":null,"message":"查无匹配"}]`, "[]", 1), 3},
		{"conflict with query data", strings.Replace(success, `"success"`, `"constraint_conflict"`, 1), 2},
		{"clarification with no issue", derived("needs_clarification", "[]"), 3},
		{"closed alternative with a difference", strings.Replace(empty, `"difference_yuan":null`, `"difference_yuan":1`, 1), 3},
		{"over budget without difference", strings.Replace(empty, `"reason_code":"closed"`, `"reason_code":"over_budget"`, 1), 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeToolResult([]byte(tc.raw), tc.target); err == nil {
				t.Fatalf("accepted invalid result: %s", tc.raw)
			}
		})
	}
}

// AF-AT26 checks strict proposal decoding. AF-AT28 checks the clarification
// wording gate in isolation. SSE and query ownership are later integration tests.
func TestMenuProposalContract(t *testing.T) {
	const recommend = `{"action":"recommend","query_id":"q1","variant_ids":["v2","v1"],"text":null}`
	const empty = `{"action":"no_results","query_id":"q1","variant_ids":[],"text":null}`
	const clarify = `{"action":"clarify","query_id":null,"variant_ids":[],"text":"菜单无法逐菜核实花生。"}`
	for _, raw := range []string{recommend, empty, clarify} {
		proposal, err := decodeMenuProposal([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(proposal)
		if err != nil {
			t.Fatal(err)
		}
		requireSameProtocolJSON(t, encoded, raw)
	}

	for _, tc := range []struct{ name, raw string }{
		{"missing required nullable field", strings.Replace(recommend, `,"text":null`, "", 1)},
		{"duplicate key", strings.Replace(recommend, `"query_id":"q1"`, `"query_id":"q0","query_id":"q1"`, 1)},
		{"unknown key", strings.Replace(recommend, `"text"`, `"TEXT"`, 1)},
		{"tool call mixed with final proposal", strings.Replace(recommend, `"text"`, `"tool_calls":[],"text"`, 1)},
		{"trailing object", recommend + "{}"},
		{"invalid action", strings.Replace(recommend, "recommend", "search_menu", 1)},
		{"unknown owner parameter", strings.Replace(recommend, `"query_id"`, `"owner":"other","query_id"`, 1)},
		{"null variant list", strings.Replace(recommend, `["v2","v1"]`, "null", 1)},
		{"null variant ID", strings.Replace(recommend, `["v2","v1"]`, `["v2",null]`, 1)},
		{"duplicate variant ID", strings.Replace(recommend, `"v2"`, `"v1"`, 1)},
		{"recommend without variants", strings.Replace(recommend, `["v2","v1"]`, "[]", 1)},
		{"recommend without query", strings.Replace(recommend, `"q1"`, "null", 1)},
		{"clarify with query", strings.Replace(clarify, `"query_id":null`, `"query_id":"q1"`, 1)},
		{"clarify without text", strings.Replace(clarify, `"菜单无法逐菜核实花生。"`, "null", 1)},
		{"no results with selected dish", strings.Replace(empty, "[]", `["v1"]`, 1)},
		{"no results missing query", strings.Replace(empty, `"q1"`, "null", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeMenuProposal([]byte(tc.raw)); err == nil {
				t.Fatalf("accepted invalid proposal: %s", tc.raw)
			}
		})
	}

	for _, raw := range []string{recommend, empty} {
		if _, err := decodeMenuProposal([]byte(strings.Replace(raw, `"text":null`, `"text":"只要 8 元，放心吃。"`, 1))); err == nil {
			t.Fatalf("fact-bearing action accepted model prose: %s", raw)
		}
	}
	const allowed = "菜单无法逐菜核实花生。"
	proposal, err := decodeMenuProposal([]byte(clarify))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := proposal.clarificationText([]string{allowed}); err != nil || got != allowed {
		t.Fatalf("approved clarification returned %q, %v", got, err)
	}
	for _, text := range []string{"八元，确认不含花生。", allowed + "放心吃。", "预算是多少？"} {
		mutated, err := decodeMenuProposal([]byte(strings.Replace(clarify, allowed, text, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := mutated.clarificationText([]string{allowed}); err == nil || got != "" {
			t.Fatalf("unapproved clarification returned %q, %v", got, err)
		}
	}
}
