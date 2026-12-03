package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	final "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/finalize"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

type catalogSelection struct {
	Ref         catalog.Reference
	Observation *catalogObservation
	Source      *catalogSourceDish
}

func (l *live) executeCatalogFinish(ctx context.Context, db *sql.DB, digest string, call catalogToolCall) (json.RawMessage, error) {
	proposal, err := parseCatalogFinish(call.Args)
	if err != nil {
		return nil, err
	}
	run, err := l.catalogRun(ctx)
	if err != nil {
		return nil, err
	}
	if err := l.checkCatalogCall(ctx, call); err != nil {
		return nil, err
	}
	proposalSHA, err := catalogJSONDigest(proposal)
	if err != nil {
		return nil, err
	}
	if run.Status == "completed" {
		done, err := l.readCatalogCommit(ctx, digest, proposalSHA, call.Step.Rev)
		if err != nil {
			return nil, err
		}
		if done {
			return catalogFinishReceipt(l.id, call.Step.Rev)
		}
		return nil, rejectCatalog("run_closed")
	}
	if run.Status != "running" {
		return nil, rejectCatalog("run_closed")
	}
	if run.Accepted != call.Step.Rev || run.Applied != call.Step.Rev {
		return nil, rejectCatalog("input_changed")
	}
	state, err := l.catalogConstraints(ctx, digest)
	if err != nil {
		return nil, err
	}
	var intent *catalogBoundIntent
	var pending *catalogStoredConditions
	if call.RequireIntent {
		intent, pending, err = l.guardCatalogFinish(ctx, state, call.Step.Rev, proposal)
		if err != nil {
			return nil, err
		}
	}
	result, err := l.verifyCatalogProposal(ctx, db, digest, state, call.Step.Rev, proposal, call.RequireIntent, intent)
	if err != nil {
		return nil, err
	}
	if call.RequireIntent {
		if err := l.validateCatalogFinishIntent(ctx, call.Step.Rev, intent, proposal); err != nil {
			return nil, err
		}
	}
	if intent != nil && intent.soft && (proposal.Kind == "recommend" || proposal.Kind == "search") {
		if proposal.Locale == "en" {
			result.Text += " The Catalog cannot verify the requested preference yet."
		} else {
			result.Text += " 目录暂无法核实该偏好。"
		}
	}
	return l.commitCatalogResult(ctx, call.Step, digest, state.Version, proposalSHA, result, pending)
}

func (l *live) finalCatalogObservation(ctx context.Context, id, digest string, version, rev int) (*catalogObservation, error) {
	o, err := l.catalogObservationForRef(ctx, id)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return nil, rejectCatalog("invalid_observation")
	}
	if o.Receipt.InputRev != rev {
		return nil, rejectCatalog("input_changed")
	}
	if o.Digest != digest || o.Scope.Version != version {
		return nil, rejectCatalog("observation_stale")
	}
	return o, nil
}

func (l *live) verifyCatalogProposal(ctx context.Context, db *sql.DB, digest string, state catalogConstraintState, rev int,
	proposal catalogFinishArgs, requireIntent bool, intent *catalogBoundIntent) (recommendationPayload, error) {
	result := recommendationPayload{Kind: proposal.Kind, Items: []recommendationItem{}, Alternatives: []recommendationItem{}}
	if proposal.Dialogue != nil {
		if err := l.checkCatalogInput(ctx, rev, proposal.Dialogue.Seq); err != nil {
			return result, err
		}
		question := catalogDialogueQuestions[proposal.Dialogue.Code]
		if requireIntent && proposal.Dialogue.Code == "preference_needs_detail" && l.catalogReplaceRev != 0 {
			question.zh = "可以再说一下原来的用餐条件吗？比如预算、餐厅或想吃的菜。"
			question.en = "Could you restate your original meal requirements, such as your budget, restaurant, or preferred dishes?"
		}
		result.Text = question.zh
		if proposal.Locale == "en" {
			result.Text = question.en
		}
		return result, nil
	}
	var issueCode string
	if proposal.Issue != nil {
		issue := proposal.Issue
		o, err := l.finalCatalogObservation(ctx, issue.Observation, digest, state.Version, rev)
		if err != nil {
			return result, err
		}
		if o.Receipt.Status != "insufficient_evidence" || !slices.Contains(o.Receipt.Warnings, issue.Code) {
			return result, rejectCatalog("invalid_observation")
		}
		issueCode = issue.Code
	}
	var selected []catalogSelection
	var directory []*catalogObservation
	directoryProposal := proposal.Kind == "search" && len(proposal.Alternatives) == 0 && len(proposal.FactFields) == 0 &&
		!slices.ContainsFunc(proposal.Refs, func(ref catalogFinishRef) bool { return ref.Entity != nil })
	var hasSource bool
	shown := map[catalog.Reference]bool{}
	for i, ref := range proposal.Refs {
		o, err := l.finalCatalogObservation(ctx, ref.Observation, digest, state.Version, rev)
		if err != nil {
			return result, err
		}
		if requireIntent && proposal.Kind == "compare" && o.Tool == "search_restaurants" && o.Scope.IntentSHA == "" {
			return result, rejectCatalog("invalid_observation")
		}
		search := o.Tool == "search_dishes" || o.Tool == "search_restaurants"
		if proposal.Kind == "no_results" {
			if !search || o.Receipt.Status != "empty" || ref.Entity != nil || o.Scope.Purpose == "alternatives" {
				return result, rejectCatalog("invalid_observation")
			}
			continue
		}
		emptyMenuDetail := proposal.Kind == "detail" && o.Tool == "get_restaurant_menu" && o.Receipt.Status == "empty"
		if (o.Receipt.Status != "ok" && !emptyMenuDetail) || o.Scope.Purpose == "alternatives" {
			return result, rejectCatalog("invalid_observation")
		}
		if proposal.Kind == "detail" && o.Tool != "get_dish_details" && o.Tool != "get_restaurant_menu" {
			return result, &catalogObservationCorrection{
				Field: fmt.Sprintf("refs[%d]", i), RejectedObsID: o.Receipt.ID,
				ObservedTool: o.Tool, ObservedPurpose: o.Scope.Purpose,
				RequiredTools: []string{"get_dish_details", "get_restaurant_menu"},
				Hint:          "Use get_dish_details for this exact dish or get_restaurant_menu for this exact restaurant. For search results, keep the search reference and use finish search.",
			}
		}
		if proposal.Kind == "search" && !search {
			return result, &catalogObservationCorrection{
				Field: fmt.Sprintf("refs[%d]", i), RejectedObsID: o.Receipt.ID,
				ObservedTool: o.Tool, ObservedPurpose: o.Scope.Purpose,
				RequiredTools: []string{"search_dishes", "search_restaurants"},
				Hint:          "For a menu or dish detail, use finish detail with this observation and the exact entity it contains. For search results, use an existing search observation containing the entity, or run the appropriate search if needed.",
			}
		}
		if directoryProposal && isCatalogDirectoryObservation(o, intent, rev) {
			directory = append(directory, o)
			continue
		}
		selection, err := resolveCatalogSelection(ref, o)
		if err != nil {
			return result, err
		}
		if err := l.bindCatalogSelectionSource(ctx, proposal.Kind, &selection); err != nil {
			return result, err
		}
		hasSource = hasSource || selection.Source != nil
		if o.Scope.DetailAsOf == "shown" {
			shown[selection.Ref] = true
		}
		selected = append(selected, selection)
	}
	if proposal.Kind == "compare" && hasSource {
		slices.SortStableFunc(selected, compareCatalogSourceOrder)
	}
	var alternatives []catalogSelection
	for i, ref := range proposal.Alternatives {
		o, err := l.finalCatalogObservation(ctx, ref.Observation, digest, state.Version, rev)
		if err != nil {
			return result, err
		}
		if o.Receipt.Status != "ok" {
			return result, rejectCatalog("invalid_observation")
		}
		if o.Scope.Purpose != "alternatives" {
			return result, &catalogObservationCorrection{
				Field: fmt.Sprintf("alternative_refs[%d]", i), RejectedObsID: o.Receipt.ID,
				ObservedTool: o.Tool, ObservedPurpose: o.Scope.Purpose,
				RequiredTools: []string{"search_dishes", "search_restaurants"}, RequiredPurpose: "alternatives",
				Hint: "Omit alternative_refs if you have no qualifying alternative to show. Otherwise, use an eligible search observation with purpose alternatives. Keep valid matching items in refs.",
			}
		}
		selection, err := resolveCatalogSelection(ref, o)
		if err != nil {
			return result, err
		}
		alternatives = append(alternatives, selection)
	}
	if len(directory) != 0 && len(directory) != len(proposal.Refs) {
		return result, rejectCatalog("invalid_observation")
	}
	rejected := 0
	if len(selected)+len(alternatives)+len(directory) > 0 {
		var tx *sql.Tx
		var err error
		if len(shown) != len(selected) || len(alternatives)+len(directory) > 0 {
			if db == nil {
				return result, rt.Fault("catalog_unavailable")
			}
			tx, err = db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
			if err != nil {
				if ctx.Err() != nil {
					return result, ctx.Err()
				}
				return result, rt.Fault("catalog_unavailable")
			}
			defer tx.Rollback()
		}
		if len(directory) > 0 {
			selected, err = catalogDirectorySelections(ctx, tx, directory)
			if err != nil {
				return result, err
			}
		}
		result.Items, err = verifyCatalogSelections(ctx, tx, proposal.Kind, state.Conditions, selected, false, intent)
		if err == nil {
			result.Alternatives, err = verifyCatalogSelections(ctx, tx, proposal.Kind, state.Conditions, alternatives, true, nil)
		}
		if err != nil {
			return result, err
		}
		if tx != nil {
			if err := tx.Rollback(); err != nil && ctx.Err() != nil {
				return result, ctx.Err()
			}
		}
		if len(selected) > 0 && len(result.Items) == 0 || proposal.Kind == "compare" && len(result.Items) < 2 ||
			len(directory) > 0 && len(result.Items) != len(selected) {
			return result, rejectCatalog("invalid_observation")
		}
		if proposal.Compare != nil && proposal.Compare.Preferred != nil &&
			!slices.ContainsFunc(result.Items, func(item recommendationItem) bool { return item.Reference == *proposal.Compare.Preferred }) {
			return result, rejectCatalog("invalid_observation")
		}
		rejected = len(selected) - len(result.Items)
	}
	labelComparison := proposal.Kind == "compare" && len(proposal.FactFields) > 0
	if proposal.Kind == "compare" && (hasSource || labelComparison && len(proposal.Compare.Dimensions) > 0) ||
		proposal.Kind == "detail" && len(shown) > 0 {
		result.Text = catalogCardFactsText(proposal, result.Items, shown, rejected)
	} else {
		result.Text = catalogOutcomeText(proposal, result, state.Conditions.MaxPrice, issueCode, rejected)
	}
	if len(directory) != 0 {
		result.Text += catalogDirectoryScopeText(result.Items, proposal.Locale)
	}
	if len(proposal.FactFields) > 0 {
		answer, err := catalogFactAnswerText(proposal, result.Items, selected, intent)
		if err != nil {
			return result, err
		}
		result.Text += "\n\n" + answer
	}
	if slices.ContainsFunc(result.Items, func(item recommendationItem) bool {
		return item.Type == "restaurant" && item.HoursState != nil && *item.HoursState != "unknown"
	}) || slices.ContainsFunc(selected, func(selection catalogSelection) bool {
		return selection.Observation.Tool == "get_restaurant_menu" && selection.Observation.Scope.Filter.At != ""
	}) {
		if proposal.Locale == "en" {
			result.Text += " Opening status is based on the recorded schedule. The restaurant's live opening status is unverified."
		} else {
			result.Text += " 营业信息依据目录收录的营业时段。无法确认店家实时开门状态。"
		}
	}
	return result, nil
}

func isCatalogDirectoryObservation(o *catalogObservation, intent *catalogBoundIntent, rev int) bool {
	scope := o.Scope
	filter := scope.Filter
	return o.Tool == "search_restaurants" && scope.Purpose == "discover" &&
		intent.matchesFactScope(rev, scope.IntentSHA) && len(intent.request.Clauses) == 0 && intent.request.Budget == nil &&
		scope.RestaurantQ == "" && len(scope.RestaurantIDs) == 0 &&
		filter.catalogFilterInput == (catalogFilterInput{}) && filter.FoodID == "" &&
		len(filter.ExcludedFoodIDs) == 0 && len(filter.ExcludedRestaurantIDs) == 0
}

// An observation-only finish for an unfiltered Fact search refers to its full
// directory scope. Keep page size and cursor semantics on the search itself.
func catalogDirectorySelections(ctx context.Context, db catalog.Reader, observations []*catalogObservation) ([]catalogSelection, error) {
	restaurants, err := catalog.VisibleRestaurants(ctx, db)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, rt.Fault("catalog_unavailable")
	}
	visible := make(map[string]bool, len(restaurants))
	selections := make([]catalogSelection, 0, len(restaurants))
	for _, restaurant := range restaurants {
		visible[restaurant.ID] = true
		selections = append(selections, catalogSelection{
			Ref: catalog.Reference{RestaurantID: restaurant.ID}, Observation: observations[0],
		})
	}
	for _, observation := range observations {
		var data struct {
			Items []catalog.Reference `json:"items"`
			Total *int                `json:"total"`
		}
		if err := json.Unmarshal(observation.Receipt.Data, &data); err != nil || data.Total == nil ||
			*data.Total != len(restaurants) || len(data.Items) == 0 {
			return nil, rejectCatalog("invalid_observation")
		}
		for _, item := range data.Items {
			if !visible[item.RestaurantID] || item.FoodID != "" || item.VariantID != "" {
				return nil, rejectCatalog("invalid_observation")
			}
		}
	}
	return selections, nil
}

func catalogDirectoryScopeText(items []recommendationItem, locale string) string {
	var campus, offCampus, unknown int
	for _, item := range items {
		area := "unknown"
		if item.Address != nil {
			area = catalog.RecordedCampusArea(*item.Address)
		}
		switch area {
		case "on_campus":
			campus++
		case "off_campus":
			offCampus++
		default:
			unknown++
		}
	}
	if locale == "en" {
		return fmt.Sprintf(" The recorded addresses list %d on campus (including residence halls), %d off campus, and %d with campus location unverified.", campus, offCampus, unknown)
	}
	return fmt.Sprintf(" 按目录地址标注，校内及宿舍区 %d 家，校外 %d 家，位置范围未确认 %d 家。", campus, offCampus, unknown)
}

func resolveCatalogSelection(ref catalogFinishRef, observation *catalogObservation) (catalogSelection, error) {
	var selection catalogSelection
	refs, err := observation.references()
	if err != nil {
		return selection, err
	}
	if ref.Entity == nil && len(refs) == 1 {
		return catalogSelection{Ref: refs[0], Observation: observation}, nil
	}
	if ref.Entity != nil && slices.Contains(refs, *ref.Entity) {
		return catalogSelection{Ref: *ref.Entity, Observation: observation}, nil
	}
	return selection, rejectCatalog("invalid_observation")
}

func verifyCatalogSelections(ctx context.Context, db catalog.Reader, kind string, hard catalogConditions, selections []catalogSelection,
	alternatives bool, intent *catalogBoundIntent) ([]recommendationItem, error) {
	items := []recommendationItem{}
	seen := make(map[catalog.Reference]bool, len(selections))
	for _, selected := range selections {
		ref := selected.Ref
		if seen[ref] {
			return nil, rejectCatalog("invalid_observation")
		}
		seen[ref] = true
		o := selected.Observation
		// A matching current fact Observation supplies the complete scope for
		// a fact search or comparison. Recommendation and unbound comparison
		// keep applying the task's hard filters.
		independentFact := (kind == "search" || kind == "compare") &&
			intent.matchesFactScope(o.Receipt.InputRev, o.Scope.IntentSHA)
		if !independentFact && (kind != "detail" || alternatives) && slices.Contains(hard.ExcludedRestaurantIDs, ref.RestaurantID) {
			continue
		}
		effective := o.Scope.Filter
		if kind == "recommend" || kind == "compare" && !independentFact {
			current, err := narrowCatalogFilter(hard, effective.catalogFilterInput)
			if err != nil || (current.FoodID != "" && effective.FoodID != "" && current.FoodID != effective.FoodID) {
				continue
			}
			if current.FoodID == "" {
				current.FoodID = effective.FoodID
			}
			effective = current
		}
		if slices.Contains(effective.ExcludedFoodIDs, ref.FoodID) {
			continue
		}
		item, valid, err := verifyCatalogSelection(ctx, db, kind, selected, effective, alternatives)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, rt.Fault("catalog_unavailable")
		}
		if valid {
			items = append(items, item)
		}
	}
	return items, nil
}

func verifyCatalogSelection(ctx context.Context, db catalog.Reader, kind string, selected catalogSelection, effective catalogConditions,
	alternative bool) (recommendationItem, bool, error) {
	ref, o := selected.Ref, selected.Observation
	if o.Scope.DetailAsOf == "shown" {
		item := selected.Source.Item
		return item, shownDishMatches(item, effective), nil
	}
	filter := effective.filter(kind == "recommend" || o.Scope.Purpose == "recommend" || alternative)
	if ref.Complete() {
		dish, unmet, valid, err := verifyCatalogDish(ctx, db, ref, filter, alternative)
		return dishRecommendationItem(dish, unmet), valid, err
	}
	if ref.FoodID != "" || alternative || filter.RestaurantID != "" && filter.RestaurantID != ref.RestaurantID {
		return recommendationItem{}, false, nil
	}
	restaurant, err := catalog.ReadRestaurant(ctx, db, ref.RestaurantID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !restaurant.Active {
		return recommendationItem{}, false, nil
	}
	if err != nil {
		return recommendationItem{}, false, err
	}
	hours, err := restaurant.ScheduledState(filter.At)
	if err != nil {
		return recommendationItem{}, false, err
	}
	if kind == "recommend" && hours != nil && *hours != "open" {
		return recommendationItem{}, false, nil
	}
	item := recommendationItem{Type: "restaurant", Reference: ref, Name: restaurant.Name, Address: nullCatalogString(restaurant.Address),
		HoursState: hours, MenuCount: &restaurant.VisibleFoods}
	refs, err := o.references()
	if err != nil {
		return recommendationItem{}, false, err
	}
	for _, rep := range refs {
		if !rep.Complete() || rep.RestaurantID != ref.RestaurantID || slices.Contains(effective.ExcludedFoodIDs, rep.FoodID) {
			continue
		}
		dish, _, valid, err := verifyCatalogDish(ctx, db, rep, filter, false)
		if err != nil {
			return recommendationItem{}, false, err
		}
		if valid {
			item.Representatives = append(item.Representatives, dishRecommendationItem(dish, nil))
		}
	}
	needsDish := kind == "recommend" || filter.MaxPriceFen != nil || filter.FoodID != "" || filter.Keyword != "" || filter.Category != ""
	return item, !needsDish || len(item.Representatives) > 0, nil
}

func verifyCatalogDish(ctx context.Context, db catalog.Reader, ref catalog.Reference, filter catalog.Filter, alternative bool) (catalog.Variant, []string, bool, error) {
	if !alternative {
		dish, reason, err := final.VerifyVariant(ctx, db, filter, ref)
		return dish, nil, reason == "" && err == nil, err
	}
	dish, err := catalog.ReadVariant(ctx, db, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return dish, nil, false, nil
	}
	if err != nil {
		return dish, nil, false, err
	}
	match, relevant, err := assessCatalogDish(dish, filter)
	return dish, match.Unmet, relevant && len(match.Unmet) > 0 && len(match.Warnings) == 0, err
}
