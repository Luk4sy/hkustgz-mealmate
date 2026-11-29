package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// Limit this first single-turn path to requests whose hard constraints the
// server can independently enforce. Never drop an unrecognized exclusion.
var mealRequest = regexp.MustCompile(`^(?:今天)?(早餐|早饭|中午|午餐|午饭|晚餐|晚饭)?(?:预算)?(?:([0-9]+(?:\.[0-9]{1,2})?)元(以内|以下)?)?(?:推荐|想吃|吃点|吃)?(什么|米饭|面条|面|饭)?(?:吃什么|推荐一下|推荐)?$`)

var unsupportedFollowup = regexp.MustCompile(`明天|昨天|后天|换一批|再便宜|便宜一点|第[二2](?:个|道)`)

var mealHours = map[string]int{"breakfast": 8, "lunch": 12, "dinner": 18}

var separatedDigits = regexp.MustCompile(`[0-9.][[:space:]\p{Z},，]+[0-9.]`)
var campusTime = time.FixedZone("Asia/Shanghai", 8*3600)

type criteria struct {
	meal    string
	keyword string
	at      time.Time
	budget  *float64
}

func parseMeal(text string, now time.Time) (criteria, bool) {
	if separatedDigits.MatchString(text) {
		return criteria{}, false
	}
	compact := strings.Join(strings.Fields(strings.Trim(strings.TrimSpace(text), "。！？?！")), "")
	compact = strings.NewReplacer("，", "", ",", "").Replace(compact)
	m := mealRequest.FindStringSubmatch(compact)
	if compact == "" || m == nil || (m[1] == "" && m[2] == "" && m[4] == "") {
		return criteria{}, false
	}
	if strings.Contains(compact, "预算") && m[2] == "" {
		return criteria{}, false
	}
	var args menuArgs
	if m[1] != "" {
		meal := mealName(m[1])
		args.Meal = &meal
	}
	if m[2] != "" {
		args.Budget = &m[2]
	}
	if m[4] != "" && m[4] != "什么" {
		args.Keyword = &m[4]
	}
	c, err := args.criteria(now)
	return c, err == nil
}

type option struct {
	ID         string   `json:"variant_id"`
	Name       string   `json:"food_name"`
	Restaurant string   `json:"restaurant_name"`
	Price      *float64 `json:"price_yuan"`
}

type card struct {
	Quantity     int      `json:"quantity,omitempty"`
	CardID       string   `json:"card_id"`
	FoodID       string   `json:"food_id"`
	VariantID    string   `json:"variant_id"`
	RestaurantID string   `json:"restaurant_id"`
	Name         string   `json:"food_name"`
	Variant      *string  `json:"variant_name"`
	Price        *float64 `json:"price_yuan"`
	Currency     string   `json:"currency"`
	Restaurant   string   `json:"restaurant_name"`
	Location     *string  `json:"location"`
	Image        *string  `json:"image_url"`
	Reason       string   `json:"reason"`
	Annotations  []string `json:"annotations"`
	SourceIDs    []string `json:"source_ids"`
}

type answer struct {
	priceObservations []string          // Internal evidence used in this particular answer.
	VenueQuery        *venueQuery       `json:"venue_query,omitempty"`
	awaitCommit       bool              // Publish this answer only after its transaction commits.
	streamed          bool              // All text was published in verified segments.
	ResumeOffer       string            `json:"resume_offer,omitempty"`
	Restaurants       []restaurantCard  `json:"restaurant_cards,omitempty"`
	Kind              string            `json:"kind"`
	Text              string            `json:"text"`
	Cards             []card            `json:"cards"`
	Alternatives      []card            `json:"alternatives"`
	Partial           bool              `json:"partial"`
	Warnings          []string          `json:"warnings"`
	Sources           []json.RawMessage `json:"sources"`
}

func emit(in Request, name, text string) {
	if in.Emit != nil {
		in.Emit(Update{name, text})
	}
}
func (a *answer) say(in Request, text string) {
	a.Text += text
	emit(in, TextDelta, text)
}

func (a *answer) noResults(in Request, reason string) {
	a.Kind = "no_results"
	a.Warnings = append(a.Warnings, reason)
	a.say(in, reason)
}

type candidate struct {
	food    menu.Detail
	variant menu.Variant
}

func optionsFor(items []menu.Detail) ([]option, map[string]candidate) {
	options := []option{}
	byID := map[string]candidate{}
	for _, d := range items {
		// Offer one actual serving per dish, preferring the lowest known price.
		var best *menu.Variant
		for i := range d.Variants {
			v := &d.Variants[i]
			if v.ID != "" && (best == nil || v.PriceYuan != nil && (best.PriceYuan == nil || *v.PriceYuan < *best.PriceYuan)) {
				best = v
			}
		}
		if best == nil {
			continue
		}
		byID[best.ID] = candidate{d, *best}
		options = append(options, option{best.ID, d.Name, d.RestaurantName, best.PriceYuan})
		if len(options) == 36 {
			break
		}
	}
	return options, byID
}

func NewLocalMenu(db *sql.DB) Runner {
	return recommendation(db, time.Now, false, func(_ context.Context, _ selectionPrompt, search menuTool) ([]string, error) {
		options, err := search(menuArgs{})
		if err != nil {
			return nil, err
		}
		ids := []string{}
		for _, o := range options[:min(len(options), recommendationTarget)] {
			ids = append(ids, o.ID)
		}
		return ids, nil
	})
}

const recommendationTarget = 3

func recommendation(db *sql.DB, clock func() time.Time, allowSpeech bool, selectIDs selector) Runner {
	return func(ctx context.Context, in Request) (json.RawMessage, error) {
		a := answer{Cards: []card{}, Alternatives: []card{}, Warnings: []string{}, Sources: []json.RawMessage{}}
		command := routingText(in.Text)
		if secondCardLocation.MatchString(command) {
			if err := a.locateSecondCard(ctx, db, in); err != nil {
				return nil, err
			}
			return json.Marshal(a)
		}
		if handled, err := a.respondToQuestion(ctx, db, in, command); err != nil {
			return nil, err
		} else if handled {
			return json.Marshal(a)
		}
		turn := mealTurn{db: db, in: in, now: clock()}
		err := turn.prepare(ctx, command, allowSpeech)
		var selected []candidate
		if err == nil {
			emit(in, Progress, "正在按账号资料、营业时段和预算查询菜单。")
			selected, err = turn.selectCurrent(ctx, selectIDs)
		}
		var outcome *menuOutcome
		if errors.As(err, &outcome) {
			if outcome.kind == "no_results" {
				turn.saveSearch(nil)
				a.noResults(in, outcome.text)
			} else {
				a.Kind = outcome.kind
				a.say(in, outcome.text)
			}
			return json.Marshal(a)
		}
		if err != nil {
			return nil, err
		}
		if err := a.renderSelection(&turn, selected); err != nil {
			return nil, err
		}
		return json.Marshal(a)
	}
}

func (a *answer) renderSelection(turn *mealTurn, selected []candidate) error {
	in := turn.in
	c := turn.criteria
	if len(selected) == 0 {
		turn.saveSearch(nil)
		a.noResults(in, turn.emptyMessage())
		return nil
	}
	sources := map[string]bool{}
	for _, item := range selected {
		reason := fmt.Sprintf("符合 %s 的已记录营业时段。", c.at.In(campusTime).Format("15:04"))
		if c.budget != nil {
			reason += fmt.Sprintf("该规格在 %.2f 元预算内。", *c.budget)
		}
		entry, err := a.buildCard(item, reason, sources)
		if err != nil {
			return err
		}
		a.Cards = append(a.Cards, entry)
	}
	turn.saveSearch(a.Cards)
	a.Kind = "recommendation"
	a.Partial = len(a.Cards) < turn.recommendationLimit()
	if a.Partial {
		reason := "按本次查询条件、营业时段和你的账号设置，只有 %d 道菜符合条件。"
		if turn.nextBatch {
			reason = "按这次的条件，只剩 %d 道还没推荐过的菜。"
		}
		a.Warnings = append(a.Warnings, fmt.Sprintf(reason, len(a.Cards)))
	}
	a.say(in, fmt.Sprintf("找到 %d 道符合条件的菜。", len(a.Cards)))
	return nil
}

func (a *answer) addSources(seen map[string]bool, groups ...[]json.RawMessage) ([]string, error) {
	ids := []string{}
	local := map[string]bool{}
	for _, group := range groups {
		for _, raw := range group {
			var src struct {
				ID string `json:"source_id"`
			}
			if err := json.Unmarshal(raw, &src); err != nil {
				return nil, err
			}
			if src.ID == "" || local[src.ID] {
				continue
			}
			local[src.ID] = true
			ids = append(ids, src.ID)
			if !seen[src.ID] {
				seen[src.ID] = true
				a.Sources = append(a.Sources, raw)
			}
		}
	}
	return ids, nil
}

func (a *answer) buildCard(item candidate, reason string, sources map[string]bool) (card, error) {
	d, v := item.food, item.variant
	id := v.ID
	entry := card{CardID: id, FoodID: d.ID, VariantID: id, RestaurantID: d.RestaurantID, Name: d.Name, Variant: v.Name, Price: v.PriceYuan, Currency: "CNY", Restaurant: d.RestaurantName, Location: d.Location, Image: d.ImageURL, Reason: reason, Annotations: []string{}, SourceIDs: []string{}}
	ids, err := a.addSources(sources, d.RestaurantSources, d.FoodSources, v.Sources)
	if err != nil {
		return card{}, err
	}
	entry.SourceIDs = ids
	return entry, nil
}

func (a *answer) addClosed(items []menu.Detail) error {
	opts, candidates := optionsFor(items)
	seen := map[string]bool{}
	for _, c := range a.Cards {
		for _, id := range c.SourceIDs {
			seen[id] = true
		}
	}
	for _, o := range opts[:min(len(opts), recommendationTarget)] {
		entry, err := a.buildCard(candidates[o.ID], "按营业表已打烊，可在其他时段考虑。", seen)
		if err != nil {
			return err
		}
		entry.Annotations = []string{"已打烊"}
		a.Alternatives = append(a.Alternatives, entry)
	}
	return nil
}
