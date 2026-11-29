package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type factArgs struct {
	call          priceCall // SDK execution metadata, outside the model schema.
	priceMode     cardPriceMode
	currentVenues *venueQuery // Evidence produced earlier in this tool loop.
	Scope         string      `json:"scope,omitempty" jsonschema:"description=查营业餐厅用 open_now，核对刚才的营业名单用 previous_matches，查上次展示以外餐厅的开门时间用 other_hours"`
	Kind          string      `json:"kind" jsonschema:"enum=restaurants,enum=restaurant_menu,enum=dish,enum=hours,enum=snapshot,enum=compare,description=当前菜品或规格 dish、日期营业记录 hours、历史卡片 snapshot、历史卡片差价 compare"`
	Name          string      `json:"name,omitempty" jsonschema:"description=复制用户提及的菜名、别名或餐厅名，指代历史卡片时留空"`
	Date          string      `json:"date,omitempty" jsonschema:"description=营业问题指定的校园日期 YYYY-MM-DD，无明确日期则省略"`
	Positions     []int       `json:"positions,omitempty" jsonschema:"description=用户所指的最近一批卡片序号，从 1 开始；指代不明确时省略"`
}

var (
	venueListCount = regexp.MustCompile(`^(?:就|只有|只有刚才|总共就|一共就)?(?:刚才)?[这那](?:[一二两三四五六七八九十百0-9]+|几|些)家(?:餐厅|店)?(?:吗|么|对吗)?$`)
	// The two sides of a proposed name must be question framing. In particular,
	// an adjacent ingredient, dish suffix or venue prefix is part of the name.
	entityLead          = regexp.MustCompile(`^(?:请问|请|帮我|我还想|我想|问|知道|了解|问问|问下|问一下|查查|查下|查一下|看看|查|看|在|关于|校园里?|校内|学校里?|菜单上?|哪家(?:餐厅|店|食堂|档口)?|哪里|哪儿|哪个档口|能买到|可以买到|能吃到|可以买|有卖|有|卖|的|这道|一份|一碗|一盘|现在|目前|今天|明天|中午|晚上|早上|[[:space:]，,「“])+$`)
	entityTail          = regexp.MustCompile(`^(?:[[:space:]」”，,]|的|那家|这家|这道菜|这道|现在|目前|今天|明天|中午|晚上|早上|一般|通常|大概|大约|卖|都|是|要|每份|一份|一碗|每碗|一盘|[大小中][份碗])*(?:多少钱|几块|几元|多钱|啥价|什么价|价格|价钱|现价|价位|售价|贵吗|便宜吗|在哪|哪里|哪儿|哪家|怎么买|怎么去|营业|开放|开门|关门|打烊|几点|什么时候|何时|开到|有没有|有无|有哪些|有什么|有[大小中][份碗]|规格|份量|分量|[吗么呢]$|$)`)
	factQuestion        = regexp.MustCompile(`查|问|菜单|在哪|在哪儿|哪里|哪儿|哪[个家些]|谁家|位置|卖|有.{0,40}[吗么没]|有没有|有哪些|规格|大[份碗]|小[份碗]|中[份碗]|分量|份量|怎么走|怎么去|如何去|有无`)
	factComparison      = regexp.MustCompile(`差多少|差价|哪个更|哪道更|哪个贵|哪个便宜|比较|相比`)
	otherSubject        = regexp.MustCompile(`(?:和|跟|与|、).+(?:几点|营业|开门|关门)`)
	ordinalFact         = regexp.MustCompile(`第\s*([0-9]+|[零一二两三四五六七八九十]+)`)
	cardReference       = regexp.MustCompile(`(?:刚才|上次|之前|刚刚|上面|推荐|前面).*(?:道|个|份|碗|款|家|店|档口)|[那这](?:一?[家道份款个]|两[个道款家])|刚才的|上一个|它`)
	pairReference       = regexp.MustCompile(`[这那]两|两个|两道|两款|前两|头两`)
	currentFact         = regexp.MustCompile(`现在|目前|现价|如今|今天.*(?:多少钱|价格)|规格|大小份|[大小中][份碗]`)
	cardPriceQuestion   = regexp.MustCompile(`^(?:(?:刚才|刚刚|上次|之前|前面|上面)(?:推荐)?的?)?(?:` + ordinalFact.String() + `(?:[个道款份碗盘张种样](?:菜|卡片?)?)?|[那这](?:一?[个道款份碗张](?:菜|卡片?)?)|它)(?:当时|现在)?(?:的)?(?:多少钱|几块钱?|几元钱?|多钱|啥价|什么价|价格(?:是多少)?|价钱(?:是多少)?)(?:呢|啊|呀|来着)?$`)
	priceFact           = regexp.MustCompile(`多少钱|多少(?:块|元)|几块|几元|多钱|啥价|什么价|价格|价钱|现价|价位|售价|贵|便宜`)
	allCardVariants     = regexp.MustCompile(`(?:全部|所有|各|每种)(?:在售|有效)?规格|哪[些几](?:种|个)?规格|几种规格|规格(?:有哪[些几]|有几种)`)
	onlyCardVariant     = regexp.MustCompile(`^(?:请|我)?(?:只|仅)(?:想|需|需要|要)?(?:查(?:询)?|问|看|核对|报)?(?:原(?:卡|来)?|这(?:个)?|该)规格`)
	rejectVariantList   = regexp.MustCompile(`(?:不用|无需|不必|不需要|不想|不要|别|勿)(?:再|给我|帮我|把)*(?:列(?:出|举)?|显示|提供|报(?:出)?|查(?:询)?|看|问|展开)?(?:一下)?\s*$`)
	postponeVariantList = regexp.MustCompile(`^\s*(?:就|也)?(?:不用|无需|不必|不需要|不想|不要|别|勿)(?:再)?(?:列|显示|提供|报|查|展开)`)
	historicalCard      = regexp.MustCompile(`上次|刚才|刚刚|之前|前面|上面|旧卡|这张卡|那张卡`)
	cardMarkedPrice     = regexp.MustCompile(`当时|卡(?:片)?上(?:标|写|显示)`)
	unsupportedFact     = regexp.MustCompile(`过敏|忌口|不含|不放|不加|不要|不吃|别放|别加|不能吃|安全|清真|素食|无麸质|推荐给|以内|以下|以上|预算|不超过`)
	dateFact            = regexp.MustCompile(`(?:[0-9]{4}[-/年])?[0-9]{1,2}[-/月][0-9]{1,2}[日号]?|前天|昨天|今日|今天|今晚|今早|翌日|明天|明早|明晚|后天|(?:本|这|上|下)?(?:周|星期|礼拜)[一二三四五六日天]`)
	otherDate           = regexp.MustCompile(`[0-9一二三四五六七八九十]+[日号月年]|[上下本这]周|周末|下星期|下礼拜|假期|节假日|国庆|元旦|春节|周几|哪天`)
)

func factReply(kind, text string) answer {
	a := answer{Kind: kind, Text: text, Cards: []card{}, Alternatives: []card{}, Warnings: []string{}, Sources: []json.RawMessage{}}
	if kind == "no_results" {
		a.Warnings = append(a.Warnings, text)
	}
	return a
}

func dialogFacts(ctx context.Context, db *sql.DB, in Request, args factArgs, now time.Time) (answer, error) {
	q := routingText(in.Text)
	args.Name = strings.TrimSpace(args.Name)
	literal := args.Name != "" && strings.Contains(strings.ToLower(q), strings.ToLower(args.Name)) && !cardReference.MatchString(args.Name)
	namedHistory := literal && historicalCard.MatchString(q)
	if stockCondition.MatchString(q) {
		return factReply("clarification", "菜单没有实时库存信息。你想先看哪些餐厅列出了这道菜吗？"), nil
	}
	if unsupportedFact.MatchString(q) || budgetClause.MatchString(q) || strings.Contains(q, "推荐") && !cardReference.MatchString(q) && !namedHistory {
		return factReply("clarification", "你想查菜单记录，还是按用餐条件选餐？"), nil
	}
	// A count of the displayed list cannot refer to the entire catalog.
	if args.Scope == "" && args.Kind == "restaurants" && venueListCount.MatchString(q) {
		args.Scope = "previous_matches"
	}
	if args.Scope != "" && in.CardRef == nil && args.Name == "" && (args.Kind == "restaurants" || args.Kind == "hours") {
		if otherDay.MatchString(q) || args.Date != "" {
			return factReply("clarification", "想核对当前还是指定日期的营业记录？"), nil
		}
		return scopedVenues(ctx, db, in, args.Scope, now, args.currentVenues)
	}
	if in.CardRef != nil && (args.Kind == "snapshot" || args.Kind == "dish" || args.Kind == "compare" || args.Kind == "hours" ||
		in.CardRef.FoodID != "" && (priceFact.MatchString(q) || allCardVariants.MatchString(q))) {
		return referencedFact(ctx, db, in, args, q, now)
	}
	if args.Kind == "restaurants" || args.Kind == "restaurant_menu" {
		return restaurantFacts(ctx, db, in, args, now)
	}
	// Snapshot tools identify venues; opening schedules must still come from
	// current records. Only a user's ordinal may select one of several venues.
	if args.Kind == "snapshot" && cardReference.MatchString(q) && hoursQuestion.MatchString(q) && !priceFact.MatchString(q) && !factComparison.MatchString(q) {
		args.Kind = "hours"
		if !ordinalFact.MatchString(q) {
			args.Positions = nil
		}
	}
	// A short answer can finish the immediately preceding disambiguation.
	// An ordinal always refers to the persisted display order instead.
	if !ordinalFact.MatchString(q) && len(args.Positions) == 0 && (args.Kind == "dish" || args.Kind == "hours") &&
		(!literal && cardReference.MatchString(q) || !factQuestion.MatchString(q) && !priceFact.MatchString(q) && !openingCondition.MatchString(q)) {
		a, handled, err := previousFact(ctx, db, in, args, now)
		if handled || err != nil {
			return a, err
		}
	}
	switch args.Kind {
	case "dish":
		if (!factQuestion.MatchString(q) && !priceFact.MatchString(q)) || factComparison.MatchString(q) || openingCondition.MatchString(q) || (args.Name != "" && !strings.Contains(strings.ToLower(q), strings.ToLower(args.Name)) && !cardReference.MatchString(q)) {
			return factReply("clarification", "你想查哪道菜的菜单记录？如果还想查营业时间，请说明餐厅。"), nil
		}
	case "hours":
		if !openingCondition.MatchString(q) && !strings.Contains(q, "开到") && !strings.Contains(q, "几点开") && !strings.Contains(q, "几点关") {
			return factReply("clarification", "你想查哪家餐厅哪一天的营业时间？"), nil
		}
	case "snapshot", "compare":
		if openingCondition.MatchString(q) || (!factQuestion.MatchString(q) && !priceFact.MatchString(q) && !factComparison.MatchString(q) && !cardReference.MatchString(q)) {
			return factReply("clarification", "你想查卡片当时的位置和价格，还是餐厅的营业时间？"), nil
		}
	default:
		return answer{}, fmt.Errorf("unsupported fact type %q", args.Kind)
	}
	// Literal names take precedence over references only when the user supplied
	// that name and no ordinal. An inferred entity must come from a saved card.

	if !ordinalFact.MatchString(q) && !namedHistory && len(args.Positions) == 0 && literal {
		ok, err := wholeFactName(ctx, db, q, args.Name, args.Kind)
		if err != nil {
			return answer{}, err
		}
		if !ok {
			return factReply("clarification", "请确认你想查的完整菜名或餐厅名称。"), nil
		}
		switch args.Kind {
		case "dish":
			if !cardReference.MatchString(q) || currentFact.MatchString(q) {
				return dishByName(ctx, db, args.Name, q)
			}
		case "hours":
			if otherSubject.MatchString(strings.Replace(q, args.Name, "餐厅", 1)) {
				return factReply("clarification", "你想先查哪家餐厅的营业时间？"), nil
			}
			return hoursReply(ctx, db, "", args.Name, q, args.Date, now)
		}
	}
	if !ordinalFact.MatchString(q) && !cardReference.MatchString(q) && !pairReference.MatchString(q) && !namedHistory {
		return factReply("clarification", "请告诉我你指的是哪道菜、哪家餐厅，或上次推荐里的第几个。"), nil
	}
	messageID, raw, err := conversation.LatestRecommendationSource(ctx, db, in.UserID, in.ConversationID)
	if err != nil {
		return answer{}, err
	}
	var snap answer
	if raw != nil {
		if err := json.Unmarshal(raw, &snap); err != nil {
			return answer{}, err
		}
	}
	if len(snap.Cards) == 0 {
		return factReply("clarification", "这个会话还没有可引用的推荐卡片。请告诉我菜名或餐厅名称。"), nil
	}
	positions := factPositions(q, snap.Cards, args.Kind)
	if namedHistory && (args.Kind == "dish" || args.Kind == "snapshot") {
		matches, err := namedHistoricalDishPositions(ctx, db, q, args.Name, snap.Cards)
		if err != nil {
			return answer{}, err
		}
		if ordinalFact.MatchString(q) {
			matches = slices.DeleteFunc(matches, func(i int) bool { return !slices.Contains(positions, i) })
		}
		if len(matches) != 1 {
			return factReply("clarification", "最近一批推荐里无法唯一匹配你点名的菜品和餐厅。请点开原卡片再问。"), nil
		}
		positions = matches
	} else if namedHistory && !ordinalFact.MatchString(q) && len(positions) > 1 {
		venues := slices.Clone(positions)
		venues = slices.DeleteFunc(venues, func(i int) bool {
			return snap.Cards[i-1].Restaurant == "" || !strings.Contains(q, snap.Cards[i-1].Restaurant)
		})
		if len(venues) != 0 {
			positions = venues
		}
	}
	if args.Kind == "hours" && len(positions) == 0 && len(args.Positions) == 0 && !ordinalFact.MatchString(q) {
		places := []string{}
		ids := map[string]bool{}
		for _, c := range snap.Cards {
			key := c.RestaurantID
			if key == "" {
				key = c.Restaurant
			}
			if !ids[key] {
				places = append(places, c.Restaurant)
				ids[key] = true
			}
		}
		if len(places) == 1 {
			positions = []int{1}
		} else {
			return factReply("clarification", "刚才推荐涉及"+strings.Join(places, "、")+"。你想查哪家餐厅？"), nil
		}
	}
	if len(positions) == 0 || len(args.Positions) > 0 && !slices.Equal(positions, args.Positions) {
		return factReply("clarification", "你指的是上次推荐里的第几个？请告诉我卡片序号。"), nil
	}
	selected := make([]card, 0, len(positions))
	for _, i := range positions {
		if i <= 0 || i > len(snap.Cards) {
			return factReply("clarification", fmt.Sprintf("上次推荐只有 %d 张卡片。你想问哪一道？", len(snap.Cards))), nil
		}
		selected = append(selected, snap.Cards[i-1])
	}
	if args.Kind == "compare" {
		if len(selected) != 2 || currentFact.MatchString(q) {
			return factReply("clarification", "你想比较上次推荐里哪两张卡片当时的价格？"), nil
		}
		return historicalCardReply(ctx, db, in, args, messageID, snap, selected, positions, true)
	}
	if len(selected) != 1 {
		return factReply("clarification", "你想先查哪一道？请告诉我卡片序号。"), nil
	}
	item := selected[0]
	switch args.Kind {
	case "hours":
		return hoursReply(ctx, db, item.RestaurantID, item.Restaurant, q, args.Date, now)
	default:
		if !cardMarkedPrice.MatchString(q) && currentFact.MatchString(q) && (priceFact.MatchString(q) || !strings.ContainsAny(q, "在哪位置")) {
			return currentCardReply(ctx, db, in, args, cardPriceRef(messageID, item), q)
		}
		return historicalCardReply(ctx, db, in, args, messageID, snap, selected, positions, !simpleCardLocation.MatchString(q))
	}
}

// An explicit click identifies one source message. Failure to resolve it
// must not fall back to cards from a later recommendation.
func referencedFact(ctx context.Context, db *sql.DB, in Request, args factArgs, q string, now time.Time) (answer, error) {
	ref := in.CardRef
	if args.Kind == "compare" || factComparison.MatchString(q) || strings.Contains(q, "加蛋") || strings.Contains(q, "加个蛋") {
		return factReply("clarification", "请确认要比较的卡片或要查的加项。"), nil
	}
	if hoursQuestion.MatchString(q) {
		return hoursReply(ctx, db, ref.RestaurantID, "", q, args.Date, now)
	}
	if ref.FoodID != "" && !cardMarkedPrice.MatchString(q) && (currentFact.MatchString(q) || args.Kind == "dish" || priceFact.MatchString(q)) {
		return currentCardReply(ctx, db, in, args, *ref, q)
	}
	raw, err := ref.Source(ctx, db, in.UserID, in.ConversationID)
	if err != nil {
		return answer{}, err
	}
	var snap answer
	if err = json.Unmarshal(raw, &snap); err != nil {
		return answer{}, err
	}
	groups := [][]card{snap.Cards, snap.Alternatives}
	for _, r := range snap.Restaurants {
		groups = append(groups, r.Preview)
	}
	var selected []card
	var positions []int
	for _, group := range groups {
		for i, c := range group {
			if c.RestaurantID == ref.RestaurantID && c.FoodID == ref.FoodID && (ref.VariantID == "" || c.VariantID == ref.VariantID) {
				selected = append(selected, c)
				positions = append(positions, i+1)
			}
		}
	}
	if len(selected) != 1 {
		return factReply("clarification", "这条历史消息无法唯一核实所问的卡片。请确认菜品和规格。"), nil
	}
	return historicalCardReply(ctx, db, in, args, ref.MessageID, snap, selected, positions, true)
}

func factPositions(q string, cards []card, kind string) []int {
	var positions []int
	for _, m := range ordinalFact.FindAllStringSubmatch(q, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			f, ok := spokenYuan(m[1])
			if !ok {
				return nil
			}
			n = int(f)
		}
		positions = append(positions, n)
	}
	if len(positions) > 0 {
		return positions
	}
	if kind == "compare" && pairReference.MatchString(q) && (len(cards) == 2 || strings.Contains(q, "前两") || strings.Contains(q, "头两")) {
		return []int{1, 2}
	}
	if len(cards) == 1 && kind != "compare" {
		return []int{1}
	}
	for i, c := range cards {
		if c.Name != "" && strings.Contains(q, c.Name) {
			positions = append(positions, i+1)
		}
	}
	return positions
}

// An explicitly named dish must match the snapshot even when it contains only
// one card. A named restaurant can rule out a matching dish.
func namedHistoricalDishPositions(ctx context.Context, db *sql.DB, q, name string, cards []card) ([]int, error) {
	// A venue name inside the dish name is not a separate venue qualifier.
	otherText := strings.ReplaceAll(strings.ToLower(q), strings.ToLower(name), "")
	venues, err := menu.RestaurantsMentioned(ctx, db, otherText, nil)
	if err != nil {
		return nil, err
	}
	if len(venues) > 1 {
		return nil, nil
	}
	var positions []int
	for i, c := range cards {
		if strings.EqualFold(c.Name, name) && (len(venues) == 0 || slices.Contains(venues, c.Restaurant)) {
			positions = append(positions, i+1)
		}
	}
	return positions, nil
}

func historicalCardReply(ctx context.Context, db *sql.DB, in Request, args factArgs, messageID string, snap answer, items []card, positions []int, includePrice bool) (answer, error) {
	a := factReply("answer", "")
	sources := map[string]bool{}
	var lines []string
	var prices []*int64
	for i, c := range items {
		label := c.Name
		if c.Variant != nil {
			label += "（" + *c.Variant + "）"
		}
		location := "具体位置未记录"
		if c.Location != nil && strings.TrimSpace(*c.Location) != "" {
			location = "位置是" + strings.TrimSpace(*c.Location)
		}
		line := fmt.Sprintf("上次推荐的第 %d 道是%s的「%s」，%s", positions[i], c.Restaurant, label, location)
		if includePrice {
			args.priceMode = priceSnapshot
			ref := cardPriceRef(messageID, c)
			if in.CardRef != nil {
				ref = *in.CardRef
			}
			call := args
			call.call.part += i
			obs := observeCardPrice(ctx, db, in, ref, call)
			if obs.err != nil {
				return answer{}, obs.err
			}
			if obs.receipt.Status == "invalid_reference" {
				reply, err := renderCardPrice(obs.receipt)
				reply.usePrice(obs)
				return reply, err
			}
			a.usePrice(obs)
			prices = append(prices, obs.receipt.PriceFen)
			line += "，当时" + formatCardPrice(obs.receipt.PriceFen)
		}
		lines = append(lines, line+"。")
		for _, id := range c.SourceIDs {
			sources[id] = true
		}
	}
	for _, raw := range snap.Sources {
		var src struct {
			ID string `json:"source_id"`
		}
		if err := json.Unmarshal(raw, &src); err != nil {
			return answer{}, err
		}
		if sources[src.ID] {
			a.Sources = append(a.Sources, raw)
			delete(sources, src.ID)
		}
	}
	if includePrice && len(items) == 2 {
		if prices[0] == nil || prices[1] == nil {
			lines = append(lines, "有规格的价格未记录，无法计算差价。")
		} else {
			cents := max(*prices[0], *prices[1]) - min(*prices[0], *prices[1])
			lines = append(lines, "当时的差价是 "+formatCardPrice(&cents)+"。")
		}
	}
	a.Text = strings.Join(lines, "\n")
	return a, nil
}
func factPrice(p *float64) string {
	if p == nil {
		return "价格未记录"
	}
	return fmt.Sprintf("%.2f 元", *p)
}

func wantsAllCardVariants(q string) bool {
	all := false
	for _, clause := range factAndMealClauses.FindAllString(q, -1) {
		clause = strings.TrimSpace(clause)
		if onlyCardVariant.MatchString(clause) {
			return false
		}
		for _, match := range allCardVariants.FindAllStringIndex(clause, -1) {
			if !rejectVariantList.MatchString(clause[:match[0]]) &&
				!postponeVariantList.MatchString(clause[match[1]:]) {
				all = true
			}
		}
	}
	return all
}

func currentCardReply(ctx context.Context, db *sql.DB, in Request, args factArgs, ref conversation.CardRef, q string) (answer, error) {
	args.priceMode = priceExact
	if wantsAllCardVariants(q) {
		args.priceMode = priceAll
	} else if in.CardRef != nil && ref.VariantID == "" {
		args.priceMode = priceNavigation
	}
	obs := observeCardPrice(ctx, db, in, ref, args)
	if obs.err != nil {
		return answer{}, obs.err
	}
	reply, err := renderCardPrice(obs.receipt)
	reply.usePrice(obs)
	return reply, err
}

func wholeFactName(ctx context.Context, db *sql.DB, q, name, kind string) (bool, error) {
	fold := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "＋", "+")) }
	left, right, ok := strings.Cut(fold(q), fold(name))
	if !ok {
		return false, nil
	}
	if kind == "hours" {
		left = dateFact.ReplaceAllString(left, "")
		right = dateFact.ReplaceAllString(right, "")
	}
	if !entityTail.MatchString(right) {
		return false, nil
	}
	if left == "" || entityLead.MatchString(left) {
		return true, nil
	}
	if kind == "dish" {
		// A restaurant may qualify the dish ("北食堂的牛肉面"). Only a
		// restaurant actually mentioned in this prefix can be removed.
		names, err := menu.RestaurantsMentioned(ctx, db, left, nil)
		if err != nil {
			return false, err
		}
		for _, r := range names {
			rest := strings.Replace(left, fold(r), "", 1)
			if rest == "" || entityLead.MatchString(rest) {
				return true, nil
			}
		}
	}
	return false, nil
}

func dishByName(ctx context.Context, db *sql.DB, name, q string) (answer, error) {
	if !dishName.MatchString(name) {
		return factReply("clarification", "请告诉我菜单上的菜名或别名。"), nil
	}
	items, err := menu.DishFacts(ctx, db, name, q, 7)
	if err != nil {
		return answer{}, err
	}
	if len(items) == 0 {
		return factReply("no_results", "校园菜单里没有查到「"+name+"」的记录。"), nil
	}
	if len(items) > 1 && !(whereToFind.MatchString(q) || dishFirst.MatchString(q) || campusHasDish.MatchString(q)) {
		labels := []string{}
		for _, d := range items[:min(len(items), 6)] {
			labels = append(labels, d.RestaurantName+"的"+d.Name)
		}
		return factReply("clarification", "菜单里有"+strings.Join(labels, "、")+"。你想查哪一条？"), nil
	}
	return dishReply(items)
}

func dishReply(items []menu.Detail) (answer, error) {
	a := factReply("answer", "")
	a.awaitCommit = true
	seen := map[string]bool{}
	for _, d := range items[:min(6, len(items))] {
		label := d.RestaurantName + "的「" + d.Name + "」"
		groups := [][]json.RawMessage{d.RestaurantSources, d.FoodSources}
		var variants []string
		for _, v := range d.Variants {
			if !v.Active {
				continue
			}
			price := factPrice(v.PriceYuan)
			if v.Name != nil {
				price = *v.Name + " " + price
			}
			variants = append(variants, price)
			groups = append(groups, v.Sources)
		}
		switch {
		case !d.Active || !d.RestaurantActive || len(variants) == 0 && !d.ReviewHold:
			label += "已下架。"
		case d.ReviewHold:
			label += "正在核对，目前无法确认在售规格。"
		default:
			label += "的菜单记录为" + strings.Join(variants, "、") + "。"
		}
		if a.Text != "" {
			a.Text += "\n"
		}
		a.Text += label
		if _, err := a.addSources(seen, groups...); err != nil {
			return answer{}, err
		}
	}
	if len(items) > 6 {
		a.Text += "\n以上列出前六条，可以用更具体的菜名缩小范围。"
	}
	return a, nil
}

func hoursReply(ctx context.Context, db *sql.DB, id, name, q, date string, now time.Time) (answer, error) {
	local, ok := hoursDate(q, now)
	if !ok || date != "" && date != local.Format(time.DateOnly) {
		return factReply("clarification", "你想查哪一天的营业记录？请告诉我具体日期。"), nil
	}
	rows, err := menu.HoursForDate(ctx, db, id, name, local)
	if err != nil {
		return answer{}, err
	}
	if len(rows) == 0 {
		return factReply("no_results", "当前菜单里找不到这家餐厅的记录。"), nil
	}
	if len(rows) > 1 {
		var labels []string
		for _, r := range rows {
			label := r.Name
			if r.Location != nil {
				label += "（" + *r.Location + "）"
			}
			labels = append(labels, label)
		}
		return factReply("clarification", "有多家餐厅符合这个名称："+strings.Join(labels, "、")+"。你想查哪家？"), nil
	}
	r := rows[0]
	a := factReply("answer", fmt.Sprintf("%s在 %s 的营业记录", r.Name, local.Format(time.DateOnly)))
	switch {
	case !r.Active:
		a.Text += "显示该餐厅已从当前菜单下架。"
	case r.Closed:
		a.Text += "为休息。"
	case len(r.Ranges) == 0:
		a.Text += "未记录可确认的时段。"
	default:
		slots := []string{}
		for _, s := range r.Ranges {
			slots = append(slots, fmt.Sprintf("%02d:%02d–%02d:%02d", s.Start/60, s.Start%60, s.End/60, s.End%60))
		}
		a.Text += "为" + strings.Join(slots, "、") + "。"
		if r.Incomplete {
			a.Text += "还有部分时段未能确认。"
		}
	}
	_, err = a.addSources(map[string]bool{}, r.Sources)
	return a, err
}

func hoursDate(q string, now time.Time) (time.Time, bool) {
	// A postponed meal in a preceding clause does not date the hours question.
	for _, sep := range []string{"再说", "另说", "先不管", "先不考虑"} {
		if _, rest, ok := strings.Cut(q, sep); ok && openingCondition.MatchString(rest) {
			q = rest
			break
		}
	}
	local := now.In(campusTime)
	tokens := dateFact.FindAllString(q, -1)
	if len(tokens) == 0 {
		return local, !otherDate.MatchString(q)
	}
	if len(tokens) != 1 {
		return time.Time{}, false
	}
	token := tokens[0]
	switch token {
	case "今天", "今日", "今早", "今晚":
		return local, true
	case "明天", "明早", "明晚", "翌日":
		return local.AddDate(0, 0, 1), true
	case "后天":
		return local.AddDate(0, 0, 2), true
	case "昨天":
		return local.AddDate(0, 0, -1), true
	case "前天":
		return local.AddDate(0, 0, -2), true
	}
	if strings.Contains(token, "周") || strings.Contains(token, "星期") || strings.Contains(token, "礼拜") {
		chars := []rune(token)
		day := slices.Index([]rune("一二三四五六日"), chars[len(chars)-1])
		if chars[len(chars)-1] == '天' {
			day = 6
		}
		delta := day - (int(local.Weekday())+6)%7
		switch {
		case strings.HasPrefix(token, "下"):
			delta += 7
		case strings.HasPrefix(token, "上"):
			delta -= 7
		case !strings.HasPrefix(token, "本") && !strings.HasPrefix(token, "这") && delta < 0:
			delta += 7
		}
		return local.AddDate(0, 0, delta), true
	}
	token = strings.NewReplacer("/", "-", "年", "-", "月", "-", "日", "", "号", "").Replace(token)
	if strings.Count(token, "-") == 1 {
		token = strconv.Itoa(local.Year()) + "-" + token
	}
	date, err := time.ParseInLocation("2006-1-2", token, campusTime)
	return date, err == nil
}

// previousFact uses the previous user utterance to complete a clarification,
// or source-backed names to resolve a pronoun. Stored prose supplies a referent
// only; all facts in the new answer are read from the menu again.
func previousFact(ctx context.Context, db *sql.DB, in Request, args factArgs, now time.Time) (answer, bool, error) {
	var previous, created string
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT u.text,u.created_at,t.result_json FROM conversation c
       JOIN conversation_turn t ON t.conversation_id=c.id
       JOIN message u ON u.request_id=t.request_id AND u.role='user'
       WHERE c.user_id=? AND c.id=? AND t.status='completed'
       ORDER BY u.seq DESC LIMIT 1`, in.UserID, in.ConversationID).Scan(&previous, &created, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return answer{}, false, nil
	}
	if err != nil {
		return answer{}, false, err
	}
	var prior answer
	if err := json.Unmarshal(raw, &prior); err != nil {
		return answer{}, false, err
	}
	if prior.Kind == "clarification" {
		names, err := menu.RestaurantsMentioned(ctx, db, in.Text, nil)
		if err != nil {
			return answer{}, false, err
		}
		if len(names) != 1 || !(strings.Contains(prior.Text, names[0]) || strings.Contains(previous, names[0])) {
			return answer{}, false, nil
		}
		// Accept short selections only; extra conditions must go through the
		// normal validation on the complete question.
		rest := strings.Trim(strings.Replace(in.Text, names[0], "", 1), " ，,。！!？?")
		if rest != "" && !selectionWords.MatchString(rest) {
			return answer{}, false, nil
		}
		if args.Kind == "dish" && args.Name != "" && strings.Contains(previous, args.Name) &&
			!openingCondition.MatchString(previous) && !unsupportedFact.MatchString(previous) && !stockCondition.MatchString(previous) && !budgetClause.MatchString(previous) {
			ok, err := wholeFactName(ctx, db, routingText(previous), args.Name, "dish")
			if err != nil || !ok {
				return answer{}, false, err
			}
			a, err := dishByName(ctx, db, args.Name, names[0])
			return a, true, err
		}
		if args.Kind == "hours" && openingCondition.MatchString(previous) {
			when, err := time.Parse(time.RFC3339Nano, created)
			if err != nil {
				return answer{}, false, err
			}
			a, err := hoursReply(ctx, db, "", names[0], previous, args.Date, when)
			return a, true, err
		}
	}
	if args.Kind == "hours" && openingCondition.MatchString(in.Text) && cardReference.MatchString(in.Text) && prior.Kind == "answer" && len(prior.Sources) > 0 {
		names, err := menu.RestaurantsMentioned(ctx, db, prior.Text, prior.Sources)
		if err != nil {
			return answer{}, false, err
		}
		if len(names) == 1 {
			a, err := hoursReply(ctx, db, "", names[0], in.Text, args.Date, now)
			return a, true, err
		}
		if len(names) > 1 {
			return factReply("clarification", "上一条菜单记录涉及"+strings.Join(names, "、")+"。你想查哪家餐厅？"), true, nil
		}
	}
	return answer{}, false, nil
}

var selectionWords = regexp.MustCompile(`^(?:是|我|问|说|指|的|就|那家|这家|那道|这道|想查|想看)+$`)
