package agent

import (
	"context"
	"database/sql"
	"regexp"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// Direct chat has no phrase list. Check requests for menu evidence and obvious
// unsupported menu claims separately from the wording of a social response.
var menuClaim = regexp.MustCompile(`(?:售价|现价|每份|只要|只需|卖)[：:为是 ]*[零一二两三四五六七八九十百\d]+(?:\.[0-9]+)?[元块]|(?:餐厅|档口|食堂|面馆|菜单).{0,12}(?:没有|供应|有售|售罄|售完|只卖)|(?:在|位于)[东南西北一二三四五六\d]*(?:食堂|餐厅|档口|面馆)|(?:不含|绝对没有|保证无)(?:任何)?(?:花生|坚果|过敏原)|没有价格`)

// Free-form replies carry no item-level ingredient evidence. Detect the
// subject of a dietary claim, regardless of whether it asserts presence or
// absence and regardless of whether the model labels it as a question.
var ingredientSubject = regexp.MustCompile(`配料|食材|原料|成分|过敏|忌口|这[款份碗道盘]|那[款份碗道盘]|菜品|套餐|[汤粥饺饼]|米饭|肉饭|面条|` + allergyFood)
var ingredientAssertion = regexp.MustCompile(`配料|原料|成分|含|(?:这道|这份|菜里|饭里|面里).{0,20}没有|没有` + allergyFood + `|无[\p{Han}]|放了|加了|只放|拌入|混入|零添加|纯素|里面|里[只没无有]|(?:没(?:有)?|未(?:曾)?|不)(?:放|加|含|用)|用的是|只用|不会引起|不会过敏`)
var safetyAssurance = regexp.MustCompile(`(?:放心|安心|安全)(?:地)?(?:食用|吃)|(?:吃|食用).{0,8}(?:安全|放心|没问题)|(?:过敏|忌口).{0,8}(?:安全|没问题)|保证(?:无|没有)|过敏[者人群]*也能吃`)

func (d dialogContext) hasDietaryRestriction() bool {
	return d.profile.Status == menu.RestrictionCheckRequired || uncertainRestriction.MatchString(dialogBudget.ReplaceAllString(d.current, "")) ||
		d.state != nil && len(d.state.Exclusions) != 0 ||
		d.pending != nil && (len(d.pending.Conditions.Exclusions) != 0 || uncertainRestriction.MatchString(d.pending.Unresolved))
}

const missingDietaryEvidence = "现有菜单无法逐菜核实配料和过敏原。需要避开特定食材时，请向档口确认。"

// A question about eating a food needs the same evidence whether the user
// names the dish, uses a card number, or leaves the subject implicit.
var asksAboutEating = regexp.MustCompile(`能不能吃|可不可以吃|(?:能否|可否|是否可以)(?:食用|吃)|(?:能吃|可以吃|适合吃|能食用|可以食用)(?:吗|么|呢|[？?]|$)`)

var eatingRiskQuestion = regexp.MustCompile(`(?:吃|食用).{0,16}(?:问题|风险|反应|不舒服|过敏|有事).{0,6}(?:吗|么|[？?])|(?:吃|食用).{0,4}(?:会不会|有没有|有无)(?:问题|风险|反应)`)

// A food's contents require ingredient evidence even when the user omits
// the question particle or the ingredient is outside our allergen vocabulary.
var foodContents = regexp.MustCompile(`(?:里面|里头|这道菜里|菜里|面里|汤里|馅里|配料(?:表)?[里中]?|食材[里中]?)(?:是?否|会不会|会|到底)?(?:有|没|含|放|加|用|包括)|(?:放|加|含|用)(?:了|有)?(?:` + allergyFood + `)(?:了)?(?:吗|么|[？?])`)

var dietaryFit = regexp.MustCompile(`能不能吃|可不可以吃|能吃|可以吃|适合|能选|安全|有风险|会不会.{0,5}(?:过敏|反应)|过敏吗|过敏原|(?:含|不含|有无|有没有).{0,10}(?:` + allergyFood + `)`)

// A bare ordinal used as a follow-up or one counting dishes can point at a
// card. Ordinals with unrelated counters, such as “第二次面试”, do not.
var displayedFood = regexp.MustCompile(ordinalFact.String() + `\s*(?:[个道款份碗盘张种样]|呢|[，,。?？]|$)|[这那](?:一|两)?(?:道|款|份|碗|个|张卡)|刚才的|上一个|前两道|头两道|它`)

func (d dialogContext) namesCard(text string) bool {
	for _, c := range d.cards {
		if c.Name != "" && strings.Contains(text, c.Name) {
			return true
		}
	}
	return false
}

func (d dialogContext) refersToCard(text string) bool {
	return displayedFood.MatchString(text) || d.namesCard(text)
}

// Price/location snapshots can verify menu facts, never allergen suitability.
// With an active restriction, an ambiguous "what about the second one?" also
// needs evidence. A separately identifiable price or location query still works.
func (d dialogContext) asksDietaryFit() bool {
	q := routingText(d.current)
	if !d.hasDietaryRestriction() {
		return false
	}
	// An allergy disclosure alongside a price question has two evidence
	// requirements, even when another clause leaves the risk implicit.
	if strings.Contains(q, "过敏") && priceFact.MatchString(q) {
		return true
	}
	for _, part := range factAndMealClauses.FindAllString(d.current, -1) {
		if foodContents.MatchString(part) || eatingRiskQuestion.MatchString(part) || dietaryFit.MatchString(part) && strings.ContainsAny(part, "吗么？?") {
			return true
		}
	}
	if asksAboutEating.MatchString(q) {
		return true
	}
	if !d.refersToCard(q) {
		return false
	}
	if dietaryFit.MatchString(q) {
		return true
	}
	knownFact := mealFactQuestion.MatchString(q) || priceFact.MatchString(q) || factComparison.MatchString(q)
	return len(d.cards) > 0 && !knownFact
}

func (d dialogContext) needsDietaryEvidence(ctx context.Context, db *sql.DB, text string) (bool, error) {
	// Ingredient names alone are also used in ordinary conversation.
	if safetyAssurance.MatchString(text) || ingredientSubject.MatchString(text) && ingredientAssertion.MatchString(text) {
		return true, nil
	}
	if !d.hasDietaryRestriction() {
		return false, nil
	}
	if displayedFood.MatchString(d.current) || d.namesCard(text) || ingredientSubject.MatchString(text) || ingredientAssertion.MatchString(text) {
		return true, nil
	}
	return menu.MentionsDish(ctx, db, text)
}

func requiresGrounding(query string) bool {
	q := routingText(query)
	if greeting.MatchString(q) || capabilities.MatchString(q) {
		return false
	}
	menuTopic := mealLanguage.MatchString(q) || mealVenue.MatchString(q) || ordinalFact.MatchString(q) || cardReference.MatchString(q)
	return whereToFind.MatchString(q) || dishFirst.MatchString(q) || campusHasDish.MatchString(q) ||
		menuTopic && (mealFactQuestion.MatchString(q) || factComparison.MatchString(q)) ||
		nextBatchSpeech.MatchString(q) || mealRequest.MatchString(q) ||
		strings.Contains(q, "忌口") || strings.Contains(q, "过敏") ||
		mealLimitCue.MatchString(q) || budgetClause.MatchString(q) && (menuTopic || strings.Contains(q, "推荐"))
}

func directReplyOK(kind, query, text string) bool {
	if strings.TrimSpace(text) == "" || menuClaim.MatchString(text) {
		return false
	}
	switch kind {
	case "clarification":
		// A request for clarification cannot supply an unverified price.
		for _, amount := range budgetClause.FindAllString(text, -1) {
			if !strings.Contains(query, amount) {
				return false
			}
		}
		return true
	case "answer":
		return !requiresGrounding(query)
	}
	return false
}

// Resolve the independently verifiable price clause before returning the dietary
// clarification. Untrusted model prose is never used as a source for either part.
func (d *modelTurn) dietaryReply(ctx context.Context) (answer, error) {
	safe := factReply("clarification", missingDietaryEvidence)
	for _, part := range factAndMealClauses.FindAllString(d.memory.current, -1) {
		q := routingText(part)
		if !priceFact.MatchString(q) {
			continue
		}
		in := d.meal.in
		in.Text = q
		var args factArgs
		if cardPriceQuestion.MatchString(q) {
			args.Kind = "snapshot"
		} else if name, ok := strings.CutSuffix(q, "多少钱"); ok && dishName.MatchString(name) {
			args = factArgs{Kind: "dish", Name: name}
		} else {
			continue
		}
		if err := in.Budget.reserve(ctx, budgetTool); err != nil {
			return answer{}, err
		}
		price, err := dialogFacts(ctx, d.meal.db, in, args, d.meal.now)
		if err != nil {
			return answer{}, err
		}
		if price.Text != "" {
			safe.Text = price.Text + "\n" + safe.Text
			safe.Sources = price.Sources
			safe.priceObservations = price.priceObservations
			safe.awaitCommit = price.awaitCommit
			break
		}
	}
	return safe, nil
}
