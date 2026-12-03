package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

type catalogScope struct {
	Purpose        string            `json:"purpose,omitempty"`
	Filter         catalogConditions `json:"filter"`
	Version        int               `json:"constraint_version"`
	Limit          int               `json:"limit,omitempty"`
	RestaurantIDs  []string          `json:"restaurant_ids,omitempty"`
	RestaurantQ    string            `json:"restaurant_q,omitempty"`
	MenuID         string            `json:"menu_id,omitempty"`
	Detail         catalog.Reference `json:"detail"`
	DetailMode     string            `json:"detail_mode,omitempty"`
	DetailAsOf     string            `json:"detail_as_of,omitempty"`
	DetailSourceID string            `json:"detail_source_message_id,omitempty"`
	IntentSHA      string            `json:"intent_sha256,omitempty"`
}

type catalogQuery struct {
	Name              string
	Purpose           string
	Scope             catalogScope
	Cursor            *string
	After             json.RawMessage
	Changes           []catalogChange
	State             catalogConstraintState
	Source            int
	Shown             []catalogSourceDish
	PreferenceUnknown bool
	ApplyBudget       bool
	includeMenuLabels bool
}

type catalogMenuRef struct {
	RestaurantID string `json:"restaurant_id"`
	Observation  string `json:"obs_id"`
}

type catalogMenuArgs struct {
	RestaurantID string          `json:"restaurant_id"`
	Ref          *catalogMenuRef `json:"ref"`
	At           string          `json:"at"`
	Cursor       *string         `json:"cursor"`
	Limit        *int            `json:"limit"`
}

type catalogDetailArgs struct {
	Ref struct {
		catalog.Reference
		SourceMessageID json.RawMessage `json:"source_message_id"`
	} `json:"ref"`
	Variants string `json:"variants"`
	AsOf     string `json:"as_of"`
}

func catalogLimit(limit *int, defaultSize, maximum int) (int, error) {
	if limit == nil {
		return defaultSize, nil
	}
	if *limit < 1 || *limit > maximum {
		return 0, rejectCatalog("invalid_arguments")
	}
	return *limit, nil
}

func (l *live) parseCatalogQuery(ctx context.Context, db *sql.DB, call catalogToolCall, digest string, state catalogConstraintState, intent *catalogBoundIntent) (catalogQuery, error) {
	q := catalogQuery{Name: call.Name, Scope: catalogScope{Version: state.Version}}
	switch call.Name {
	case "search_dishes":
		var args catalogSearchArgs
		if err := decodeCatalogObject(call.Args, &args); err != nil {
			return q, err
		}
		return l.searchCatalogQuery(ctx, db, call, digest, q, state, args, intent)

	case "search_restaurants":
		var args catalogRestaurantSearchArgs
		if err := decodeCatalogObject(call.Args, &args); err != nil {
			return q, err
		}
		ids, err := normalizeRestaurantIDs(args.RestaurantIDs)
		if err != nil {
			return q, err
		}
		q.Scope.RestaurantIDs = ids
		q.Scope.RestaurantQ = strings.ToLower(strings.TrimSpace(args.Filter.Q))
		args.Filter.Q = ""
		return l.searchCatalogQuery(ctx, db, call, digest, q, state, args.catalogSearchArgs, intent)

	case "get_restaurant_menu":
		var args catalogMenuArgs
		if err := decodeCatalogObject(call.Args, &args); err != nil {
			return q, err
		}
		limit, err := catalogLimit(args.Limit, 20, 50)
		if err != nil {
			return q, err
		}
		at, err := parseScheduleTime(args.At)
		if err != nil {
			return q, rejectCatalog("invalid_arguments")
		}
		if args.Ref == nil && args.RestaurantID == "" {
			return q, rejectCatalog("invalid_arguments")
		}
		if args.Ref != nil {
			if err := l.checkCatalogMenuRef(ctx, *args.Ref, digest); err != nil {
				return q, err
			}
			if args.RestaurantID != "" && args.RestaurantID != args.Ref.RestaurantID {
				return q, rejectCatalog("entity_conflict")
			}
			args.RestaurantID = args.Ref.RestaurantID
		}
		if call.RequireIntent {
			if err := validateCatalogRestaurant(ctx, db, args.RestaurantID); err != nil {
				return q, err
			}
			intentSHA, err := l.catalogFactScope(call, state, false, args.RestaurantID, "")
			if err != nil {
				return q, err
			}
			q.Scope.IntentSHA = intentSHA
			q.includeMenuLabels = l.catalogIntent.matchesFactScope(call.Step.Rev, intentSHA)
		}
		q.Scope.MenuID, q.Scope.Limit, q.Cursor = args.RestaurantID, limit, args.Cursor
		if !at.IsZero() {
			q.Scope.Filter.At = at.UTC().Format(time.RFC3339Nano)
		}
		return q, nil

	case "get_dish_details":
		var args catalogDetailArgs
		if err := decodeCatalogObject(call.Args, &args); err != nil {
			return q, err
		}
		if args.Ref.RestaurantID == "" || args.Ref.FoodID == "" {
			return q, rejectCatalog("invalid_arguments")
		}
		if (args.AsOf != "" && args.AsOf != "current" && args.AsOf != "shown") ||
			(args.Variants != "" && args.Variants != "original" && args.Variants != "all") {
			return q, rejectCatalog("invalid_arguments")
		}
		if call.RequireIntent {
			intentSHA, err := l.catalogFactScope(call, state, args.Ref.SourceMessageID != nil, args.Ref.RestaurantID, args.Ref.FoodID)
			if err != nil {
				return q, err
			}
			q.Scope.IntentSHA = intentSHA
			q.includeMenuLabels = l.catalogIntent.matchesFactScope(call.Step.Rev, intentSHA)
		}
		q.Scope.Detail, q.Scope.DetailMode = args.Ref.Reference, args.Variants
		if args.Ref.SourceMessageID == nil && args.AsOf != "shown" {
			return q, nil
		}
		if args.Ref.SourceMessageID != nil && json.Unmarshal(args.Ref.SourceMessageID, &q.Scope.DetailSourceID) != nil {
			return q, rejectCatalog("invalid_arguments")
		}
		all := args.Variants == "all"
		dishes, err := l.sourceCatalogDishes(ctx, q.Scope.DetailSourceID, q.Scope.Detail, all)
		if err != nil {
			return q, err
		}
		if !all {
			q.Scope.Detail.VariantID = dishes[0].Item.VariantID
		}
		if args.AsOf == "shown" {
			q.Scope.DetailAsOf, q.Shown = "shown", dishes
		}
		return q, nil
	default:
		return q, rejectCatalog("invalid_arguments")
	}
}

func (l *live) searchCatalogQuery(ctx context.Context, db *sql.DB, call catalogToolCall, digest string, q catalogQuery, state catalogConstraintState,
	args catalogSearchArgs, intent *catalogBoundIntent) (catalogQuery, error) {
	switch args.Purpose {
	case "discover", "recommend", "alternatives":
	default:
		return q, rejectCatalog("invalid_arguments")
	}
	if args.Purpose == "alternatives" && len(args.Changes) != 0 {
		return q, rejectCatalog("invalid_arguments")
	}
	limit, err := catalogLimit(args.Limit, 3, 5)
	if err != nil {
		return q, err
	}
	if call.RequireIntent {
		var err error
		args, err = l.prepareCatalogSearch(ctx, db, call, &q, state, args, intent)
		if err != nil {
			return q, err
		}
	}
	next, source, err := l.stageCatalogChanges(ctx, state, call.Step.Rev, digest, args.Changes)
	if err != nil {
		return q, err
	}
	if q.ApplyBudget {
		// The new cap and resolution of the earlier budget blocker have
		// the same commit boundary as the Observation.
		next.Pending = withoutCatalogBudgetBlocker(next.Pending)
	}
	base := next.Conditions
	factScope := call.RequireIntent && intent.matchesFactScope(call.Step.Rev, q.Scope.IntentSHA)
	if factScope || (call.RequireIntent && q.Scope.IntentSHA == "" && call.Name == "search_restaurants") {
		// Fact queries execute only their current scope. Keep the task and
		// its version on next; the Observation still binds to that version.
		base = catalogConditions{}
	}
	filter, err := narrowCatalogFilter(base, args.Filter)
	if err != nil {
		return q, err
	}
	if call.RequireIntent {
		if err := validateCatalogSearchScope(ctx, db, &q, catalogSearchArgs{Filter: filter.catalogFilterInput}); err != nil {
			return q, err
		}
		if bound := intent; bound != nil && bound.request.Seq == call.Step.Rev {
			if bound.factFood != "" {
				if filter.FoodID != "" && filter.FoodID != bound.factFood {
					return q, rejectCatalog("entity_conflict")
				}
				filter.FoodID = bound.factFood
			}
			if err := bound.checkDeclaredScope(filter); err != nil {
				return q, err
			}
			if err := l.checkDeclaredExclusions(ctx, digest, bound, filter); err != nil {
				return q, err
			}
		}
		if err := validateCatalogEffectiveScope(ctx, db, q, filter); err != nil {
			return q, err
		}
	}
	q.includeMenuLabels = factScope && call.Name == "search_dishes" && args.Purpose == "discover"
	q.Scope.Filter, q.Scope.Version, q.Scope.Limit, q.Scope.Purpose = filter, next.Version, limit, args.Purpose
	q.Cursor, q.Purpose, q.State, q.Source, q.Changes = args.Cursor, args.Purpose, next, source, args.Changes
	return q, nil
}

func (l *live) checkCatalogMenuRef(ctx context.Context, ref catalogMenuRef, digest string) error {
	if ref.RestaurantID == "" || ref.Observation == "" {
		return rejectCatalog("invalid_arguments")
	}
	observation, err := l.catalogObservationForRef(ctx, ref.Observation)
	if err != nil {
		return err
	}
	if observation == nil || observation.Digest != digest {
		return rejectCatalog("invalid_observation")
	}
	refs, err := observation.references()
	if err != nil {
		return err
	}
	for _, entity := range refs {
		if entity.RestaurantID == ref.RestaurantID {
			return nil
		}
	}
	return rejectCatalog("invalid_observation")
}

func (o *catalogObservation) references() ([]catalog.Reference, error) {
	var data struct {
		Items []struct {
			catalog.Reference
			Ref  catalog.Reference   `json:"ref"`
			Dish []catalog.Reference `json:"eligible_dish_refs"`
		} `json:"items"`
		Ref        catalog.Reference `json:"ref"`
		Restaurant catalog.Reference `json:"restaurant"`
		Variants   []struct {
			ID string `json:"variant_id"`
		} `json:"variants"`
		Groups []struct {
			Items []struct {
				Ref      catalog.Reference `json:"ref"`
				Variants []struct {
					ID string `json:"variant_id"`
				} `json:"variants"`
			} `json:"items"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(o.Receipt.Data, &data); err != nil {
		return nil, err
	}
	refs := make([]catalog.Reference, 0, len(data.Items))
	for _, item := range data.Items {
		if item.Ref.RestaurantID != "" {
			refs = append(refs, item.Ref)
		}
		if item.RestaurantID != "" {
			refs = append(refs, item.Reference)
			refs = append(refs, item.Dish...)
		}
	}
	if data.Ref.RestaurantID != "" {
		for _, variant := range data.Variants {
			ref := data.Ref
			ref.VariantID = variant.ID
			refs = append(refs, ref)
		}
	}
	if data.Restaurant.RestaurantID != "" {
		refs = append(refs, data.Restaurant)
		for _, group := range data.Groups {
			for _, item := range group.Items {
				for _, variant := range item.Variants {
					ref := item.Ref
					ref.VariantID = variant.ID
					refs = append(refs, ref)
				}
			}
		}
	}
	return refs, nil
}

type catalogQueryResult struct {
	Status   string
	Data     object
	Warnings []string
	NextKey  json.RawMessage
}

func readCatalogQuery(ctx context.Context, db *sql.DB, q catalogQuery) (catalogQueryResult, error) {
	switch q.Name {
	case "search_dishes":
		return searchCatalogDishes(ctx, db, q)
	case "search_restaurants":
		return searchCatalogRestaurants(ctx, db, q)
	case "get_dish_details":
		return readCatalogDish(ctx, db, q)
	default:
		return readCatalogMenu(ctx, db, q)
	}
}
