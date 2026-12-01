package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

const recommendationSchemaVersion = 1

type recommendationItem struct {
	catalog.Reference
	Type            string               `json:"type"`
	Name            string               `json:"name"`
	RestaurantName  string               `json:"restaurant_name,omitempty"`
	VariantLabel    *string              `json:"variant_label"`
	PriceFen        *int64               `json:"price_fen"`
	PriceBasis      *string              `json:"price_basis"`
	Category        *string              `json:"category"`
	Address         *string              `json:"address"`
	ImageURL        *string              `json:"image_url"`
	HoursState      *string              `json:"hours_state,omitempty"`
	MenuCount       *int                 `json:"menu_count,omitempty"`
	Representatives []recommendationItem `json:"representatives,omitempty"`
	Unmet           []string             `json:"unmet,omitempty"`
}

type recommendationPayload struct {
	Kind         string               `json:"kind"`
	Text         string               `json:"text"`
	Items        []recommendationItem `json:"items"`
	Alternatives []recommendationItem `json:"alternatives"`
}

var catalogDialogueQuestions = map[string]struct{ zh, en string }{
	"budget_base_missing": {
		"你原先这顿的预算是多少？",
		"What was your original budget for this meal?",
	},
	"budget_conflict": {
		"你想采用新的预算上限，还是重新给一个上限？",
		"Would you like to use the new budget cap or give me a different one?",
	},
	"previous_restaurant_ambiguous": {
		"你想排除哪家餐厅？",
		"Which restaurant would you like to exclude?",
	},
	"preference_needs_detail": {
		"你更在意哪种口味，或想避开哪类菜？",
		"What flavor do you prefer, or what kind of dish would you like to avoid?",
	},
	"ingredients_unverified": {
		"目录里的食材信息不足。你愿意改按目录能核实的菜品类别查找吗？",
		"The catalog does not have enough ingredient information. Would you like to search by a recorded dish category?",
	},
	"meal_type_unverified": {
		"目录里的混合菜型无法逐项核实。你想按哪一类有明确记录的菜来找？",
		"I cannot verify each dish in mixed catalog categories. Which clearly recorded type of dish should I look for?",
	},
	"taste_or_method_unverified": {
		"目录里的口味和烹饪方式信息不足。你愿意改按目录能核实的条件查找吗？",
		"The catalog does not have enough information about flavor and cooking methods. Would you like to search using a condition the catalog can verify?",
	},
}

func dishRecommendationItem(v catalog.Variant, unmet []string) recommendationItem {
	return recommendationItem{
		Type: "dish", Reference: v.Reference, Name: v.FoodName, RestaurantName: v.RestaurantName,
		VariantLabel: nullCatalogString(v.VariantName), PriceFen: nullCatalogInt(v.PriceFen), PriceBasis: nullCatalogString(v.PriceBasis),
		Category: nullCatalogString(v.Category), Address: nullCatalogString(v.Location), ImageURL: nullCatalogString(v.ImageURL), Unmet: unmet,
	}
}

func catalogOutcomeText(p catalogFinishArgs, result recommendationPayload, budget *int64, issue string, rejected int) string {
	if p.Kind == "detail" && len(result.Items) == 1 {
		item := result.Items[0]
		if item.Type == "dish" && (item.PriceFen == nil || item.PriceBasis == nil || *item.PriceBasis != "listed") {
			price := catalogFactPrice(item, p.Locale)
			if p.Locale == "en" {
				if price != "" {
					return fmt.Sprintf("The Catalog lists %s. The actual selling price is unverified.", price)
				}
				return "The Catalog does not list a price for this variant."
			}
			if price != "" {
				return fmt.Sprintf("目录收录的价格为 %s。无法确认实际售价。", price)
			}
			return "目录尚未收录这个规格的价格。"
		}
		if item.Type == "restaurant" && item.MenuCount != nil && *item.MenuCount == 0 {
			if p.Locale == "en" {
				return fmt.Sprintf("The Catalog has no menu items for %s yet.", item.Name)
			}
			return fmt.Sprintf("%s 的已收录菜单暂时没有可展示的菜品。", item.Name)
		}
	}
	if p.Locale == "en" {
		switch p.Kind {
		case "clarify":
			switch issue {
			case "price_unknown":
				return "The menu does not list a price for a matching option, so I cannot verify it against the budget."
			case "price_not_listed":
				return "The menu only provides starting or reference prices for these options. A fixed price cannot be verified."
			default:
				return "The recorded schedule does not confirm that this restaurant is open at the requested time."
			}
		case "chat":
			return "I’m MealMate. I can help you choose a meal or explore the campus menu."
		case "no_results":
			return "This search found no matching options in the recorded menu."
		}
		text := fmt.Sprintf("Here are %d verified options.", len(result.Items))
		if p.Kind == "recommend" && budget != nil {
			text = fmt.Sprintf("I found %d verified options within %s yuan.", len(result.Items), catalogMoney(*budget))
		}
		if rejected > 0 {
			text += fmt.Sprintf(" I left out %d options that did not pass verification.", rejected)
		}
		return text
	}

	switch p.Kind {
	case "clarify":
		switch issue {
		case "price_unknown":
			return "相关菜品缺少可核实的价格，暂时无法判断是否符合预算。"
		case "price_not_listed":
			return "相关菜品只收录了起价或参考价，暂时无法核实是否符合预算。"
		default:
			return "已收录的营业安排不足以确认该餐厅在指定时段营业。"
		}
	case "chat":
		return "我是 MealMate，可以帮你按需求选餐，或者找学校附近的店和菜。"
	case "no_results":
		return "这次查询的范围内，已收录菜单没有符合条件的选项。"
	}

	text := fmt.Sprintf("找到了 %d 个已核实的选项。", len(result.Items))
	if p.Kind == "recommend" && budget != nil {
		text = fmt.Sprintf("找到了 %d 个符合 %s 元预算的选项。", len(result.Items), catalogMoney(*budget))
	}
	if rejected > 0 {
		text += fmt.Sprintf("还有 %d 个选项未通过核验。", rejected)
	}
	return text
}

func catalogMoney(fen int64) string {
	if fen%100 == 0 {
		return fmt.Sprintf("%d", fen/100)
	}
	return fmt.Sprintf("%d.%02d", fen/100, fen%100)
}

func catalogFinishReceipt(runID string, rev int) (json.RawMessage, error) {
	payload, err := json.Marshal(object{"run_id": runID, "result_ref": runID})
	if err != nil {
		return nil, err
	}
	return json.Marshal(catalogReceipt{Status: "ok", InputRev: rev, Data: payload, Warnings: []string{}})
}

func (l *live) commitCatalogResult(ctx context.Context, step rt.Step, digest string, version int, proposalSHA string,
	payload recommendationPayload, pending *catalogStoredConditions) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	l.gate.Lock()
	defer l.gate.Unlock()
	messageID := id()
	err = admissionTransaction(ctx, l.m.db, func(tx *sql.Tx) error {
		var run catalogRunState
		var currentVersion int
		err := tx.QueryRowContext(ctx, `
SELECT r.status,r.accepted_rev,r.applied_rev,COALESCE(s.version,0)
FROM v2_run r JOIN v2_conversation c ON c.id=r.conversation LEFT JOIN v2_constraint_state s ON s.run_id=r.id
WHERE r.id=? AND c.owner=?`, l.id, l.owner).
			Scan(&run.Status, &run.Accepted, &run.Applied, &currentVersion)
		if err != nil {
			return err
		}
		if run.Status != "running" {
			return rejectCatalog("run_closed")
		}
		if run.Accepted != step.Rev || run.Applied != step.Rev {
			return rejectCatalog("input_changed")
		}
		if currentVersion != version {
			return rejectCatalog("observation_stale")
		}

		if pending != nil {
			stateJSON, err := json.Marshal(pending)
			if err != nil {
				return err
			}
			// Existing SQLite rows require a positive physical version.
			// Metadata is attached only to a successful terminal transaction
			// and never adds a condition change audit.
			if _, err := tx.ExecContext(ctx, `
INSERT INTO v2_constraint_state(run_id,version,updated_input_seq,state_json) VALUES(?,?,?,?)
ON CONFLICT(run_id) DO UPDATE SET state_json=excluded.state_json`,
				l.id, max(1, version), step.Rev, string(stateJSON)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO v2_recommendation_result(run_id,schema_version,catalog_sha256,input_rev,proposal_sha256,payload_json)
VALUES(?,?,?,?,?,?)`, l.id, recommendationSchemaVersion, digest, step.Rev, proposalSHA, string(body)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE v2_run SET status='completed',message_id=?,text=? WHERE id=?`, messageID, payload.Text, l.id); err != nil {
			return err
		}
		if err := emit(ctx, tx, l.id, "result", object{"kind": payload.Kind, "message_id": messageID, "result_ref": l.id}); err != nil {
			return err
		}
		if err := emit(ctx, tx, l.id, "done", object{"status": "completed"}); err != nil {
			return err
		}
		return ctx.Err()
	})
	if errors.Is(err, errCommitAck) || err == catalogRejection("run_closed") {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settlementAttemptTimeout)
		defer cancel()
		done, readErr := l.readCatalogCommit(readCtx, digest, proposalSHA, step.Rev)
		if readErr != nil {
			return nil, rt.Fault("settlement_pending")
		}
		if done {
			return catalogFinishReceipt(l.id, step.Rev)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if _, rejected := err.(catalogRejection); rejected {
			return nil, err
		}
		return nil, rt.Fault("commit_failed")
	}
	return catalogFinishReceipt(l.id, step.Rev)
}

func (l *live) readCatalogCommit(ctx context.Context, digest, proposalSHA string, rev int) (bool, error) {
	var confirmed bool
	err := l.m.db.QueryRowContext(ctx, `
SELECT EXISTS(
 SELECT 1 FROM v2_run r JOIN v2_conversation c ON c.id=r.conversation
 JOIN v2_recommendation_result p ON p.run_id=r.id
 WHERE r.id=? AND c.owner=? AND r.status='completed' AND r.message_id!=''
 AND r.text=json_extract(p.payload_json,'$.text') AND p.schema_version=? AND p.catalog_sha256=?
 AND p.input_rev=? AND p.proposal_sha256=?
 AND (SELECT count(*) FROM v2_event e WHERE e.run_id=r.id AND e.kind='result'
     AND json_extract(e.data,'$.result_ref')=r.id AND json_extract(e.data,'$.message_id')=r.message_id)=1
 AND (SELECT count(*) FROM v2_event e WHERE e.run_id=r.id AND e.kind='done'
     AND json_extract(e.data,'$.status')='completed')=1
 )`, l.id, l.owner, recommendationSchemaVersion, digest, rev, proposalSHA).Scan(&confirmed)
	return confirmed, err
}

type RecommendationResult struct {
	SchemaVersion int    `json:"schema_version"`
	CatalogSHA256 string `json:"catalog_sha256"`
	recommendationPayload
}

func decodeRecommendationResult(version sql.NullInt64, digest, payload sql.NullString) (*RecommendationResult, error) {
	if !version.Valid || version.Int64 != recommendationSchemaVersion || !digest.Valid || !payload.Valid {
		return nil, rt.Fault("result_integrity")
	}
	result := &RecommendationResult{SchemaVersion: int(version.Int64), CatalogSHA256: digest.String}
	if err := json.Unmarshal([]byte(payload.String), &result.recommendationPayload); err != nil {
		return nil, rt.Fault("result_integrity")
	}
	if result.Kind == "" || result.Text == "" || result.Items == nil || result.Alternatives == nil {
		return nil, rt.Fault("result_integrity")
	}
	return result, nil
}

func (m *Manager) readRecommendationResult(ctx context.Context, runID string) (*RecommendationResult, error) {
	var version sql.NullInt64
	var digest, payload sql.NullString
	err := m.db.QueryRowContext(ctx, `
SELECT schema_version,catalog_sha256,payload_json FROM v2_recommendation_result WHERE run_id=?`, runID).
		Scan(&version, &digest, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, rt.Fault("result_integrity")
	}
	if err != nil {
		return nil, err
	}
	return decodeRecommendationResult(version, digest, payload)
}

func (m *Manager) projectCatalogResultEvent(ctx context.Context, event *Event, runID string, result *RecommendationResult) error {
	if event.Kind != "result" {
		return nil
	}
	var fields object
	if err := json.Unmarshal([]byte(event.Data), &fields); err != nil {
		return err
	}
	ref, ok := fields["result_ref"]
	if !ok {
		return nil
	}
	if ref != runID {
		return rt.Fault("result_integrity")
	}
	if result == nil {
		var err error
		result, err = m.readRecommendationResult(ctx, runID)
		if err != nil {
			return err
		}
	}
	fields["schema_version"], fields["catalog_sha256"] = result.SchemaVersion, result.CatalogSHA256
	fields["kind"], fields["text"] = result.Kind, result.Text
	fields["items"], fields["alternatives"] = result.Items, result.Alternatives
	body, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	event.Data = string(body)
	return nil
}
