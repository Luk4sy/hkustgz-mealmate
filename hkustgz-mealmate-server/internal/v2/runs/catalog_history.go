package runs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

type catalogSourceDish struct {
	Item      recommendationItem
	RunOrder  int64
	CardOrder int
}

// sourceCatalogDishes binds the exact completed assistant message in this
// conversation. Historical model messages and names cannot authorize a lookup.
func (l *live) sourceCatalogDishes(ctx context.Context, messageID string, ref catalog.Reference, all bool) ([]catalogSourceDish, error) {
	if messageID == "" {
		return nil, rejectCatalog("source_not_available")
	}
	var order int64
	var version sql.NullInt64
	var digest, payload sql.NullString
	var matches int
	err := l.m.db.QueryRowContext(ctx, `
SELECT prior.rowid,p.schema_version,p.catalog_sha256,p.payload_json,count(*) OVER ()`+priorCatalogRuns+`
WHERE current.id=? AND c.owner=? AND prior.message_id=?`, l.id, l.owner, messageID).
		Scan(&order, &version, &digest, &payload, &matches)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, rejectCatalog("source_not_available")
	}
	if err != nil {
		return nil, err
	}
	result, err := decodeRecommendationResult(version, digest, payload)
	if err != nil || matches != 1 {
		return nil, rejectCatalog("source_not_available")
	}

	var dishes []catalogSourceDish
	var position int
	seen := map[string]int{}
	conflicting := false
	collect := func(item recommendationItem) {
		position++
		if item.Type != "dish" || !item.Reference.Complete() || item.Name == "" ||
			item.RestaurantID != ref.RestaurantID || item.FoodID != ref.FoodID ||
			!all && ref.VariantID != "" && item.VariantID != ref.VariantID {
			return
		}
		if prior, ok := seen[item.VariantID]; ok {
			conflicting = conflicting || !reflect.DeepEqual(dishes[prior].Item, item)
			return
		}
		seen[item.VariantID] = len(dishes)
		dishes = append(dishes, catalogSourceDish{Item: item, RunOrder: order, CardOrder: position})
	}
	for _, item := range result.Items {
		collect(item)
		for _, representative := range item.Representatives {
			collect(representative)
		}
	}
	for _, item := range result.Alternatives {
		collect(item)
	}
	_, anchored := seen[ref.VariantID]
	if conflicting || len(dishes) == 0 || !all && len(dishes) != 1 || ref.VariantID != "" && !anchored {
		return nil, rejectCatalog("entity_conflict")
	}
	return dishes, nil
}

func (l *live) bindCatalogSelectionSource(ctx context.Context, kind string, selected *catalogSelection) error {
	scope := selected.Observation.Scope
	shown := scope.DetailAsOf == "shown"
	if scope.DetailSourceID == "" {
		if shown {
			return rejectCatalog("source_not_available")
		}
		return nil
	}
	if shown && kind != "compare" && kind != "detail" {
		return rejectCatalog("invalid_observation")
	}
	ref := selected.Ref
	allCurrent := !shown && scope.DetailMode == "all"
	if allCurrent {
		// All current variants are allowed after the displayed dish has been
		// identified. Any new variant inherits that dish's historical position.
		ref = scope.Detail
	}
	dishes, err := l.sourceCatalogDishes(ctx, scope.DetailSourceID, ref, allCurrent)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(dishes, func(dish catalogSourceDish) bool { return dish.Item.Reference == selected.Ref })
	if i < 0 {
		i = 0
	}
	selected.Source = &dishes[i]
	return nil
}

func compareCatalogSourceOrder(a, b catalogSelection) int {
	switch {
	case a.Source == nil && b.Source == nil:
		return 0
	case a.Source == nil:
		return 1
	case b.Source == nil:
		return -1
	case a.Source.RunOrder != b.Source.RunOrder:
		return cmp.Compare(a.Source.RunOrder, b.Source.RunOrder)
	default:
		return cmp.Compare(a.Source.CardOrder, b.Source.CardOrder)
	}
}

func shownDishMatches(item recommendationItem, conditions catalogConditions) bool {
	filter := conditions.filter(false)
	if !filter.At.IsZero() || filter.RestaurantID != "" && filter.RestaurantID != item.RestaurantID ||
		filter.FoodID != "" && filter.FoodID != item.FoodID ||
		filter.Category != "" && (item.Category == nil || *item.Category != filter.Category) ||
		filter.Keyword != "" && !strings.Contains(strings.ToLower(item.Name), filter.Keyword) {
		return false
	}
	return filter.MaxPriceFen == nil || item.PriceFen != nil && item.PriceBasis != nil &&
		*item.PriceBasis == "listed" && *item.PriceFen <= *filter.MaxPriceFen
}
