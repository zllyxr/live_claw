package scheduler

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The sample is a trimmed /odds/live response captured on 2026-12-04 (bets
// for the supported regular-time markets). It replays real field shapes offline.
func loadLiveOddsSample(t *testing.T) map[int64]apiFootballLiveOdds {
	t.Helper()
	raw, err := os.ReadFile("testdata/odds_live_20261204.json")
	if err != nil {
		t.Fatal(err)
	}
	var payload apiFootballLiveOddsResponse
	if err = json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	items := make(map[int64]apiFootballLiveOdds, len(payload.Response))
	for _, item := range payload.Response {
		items[item.Fixture.ID] = item
	}
	return items
}

func marketByCode(markets []inplayMarket, code string) *inplayMarket {
	for index := range markets {
		if markets[index].Code == code {
			return &markets[index]
		}
	}
	return nil
}

func TestNormalizedInplayMarketsFromRecordedSample(t *testing.T) {
	items := loadLiveOddsSample(t)

	// 1650726: 0:0 at 16', single 2.5 line.
	markets := normalizedInplayMarkets(items[1650726])
	result := marketByCode(markets, inplayMatchResultCode)
	total := marketByCode(markets, inplayTotalGoalsCode)
	if result == nil || total == nil {
		t.Fatalf("expected both markets, got %#v", markets)
	}
	if result.Options[0].Code != "HOME_WIN" || result.Options[0].OddsScaled != 1_909_000 ||
		result.Options[1].Code != "DRAW" || result.Options[2].Code != "AWAY_WIN" {
		t.Fatalf("unexpected 1x2 options: %#v", result.Options)
	}
	if total.Options[0].Code != "OVER_2_5" || total.Options[0].OddsScaled != 1_800_000 ||
		total.Options[1].Code != "UNDER_2_5" || total.Options[1].OddsScaled != 2_000_000 {
		t.Fatalf("unexpected total options: %#v", total.Options)
	}

	// 1650725: only a whole-number Asian line (2) is offered; 2.5 is hidden.
	markets = normalizedInplayMarkets(items[1650725])
	if marketByCode(markets, inplayTotalGoalsCode) != nil || marketByCode(markets, inplayMatchResultCode) == nil {
		t.Fatalf("2.0 line must not map to the 2.5 market: %#v", markets)
	}

	// 1622853: blocked fixture, every value suspended, 2.5 flagged main.
	item := items[1622853]
	if !item.Status.Blocked {
		t.Fatal("sample fixture 1622853 should be blocked")
	}
	markets = normalizedInplayMarkets(item)
	total = marketByCode(markets, inplayTotalGoalsCode)
	if total == nil || !total.Options[0].Suspended || total.Options[0].OddsScaled != 1_750_000 {
		t.Fatalf("suspended main 2.5 line not mapped: %#v", total)
	}

	// 1650870: 1:1 at 91' — total match goals including scored goals
	// (over 2.5 needs one more goal and is priced long).
	markets = normalizedInplayMarkets(items[1650870])
	total = marketByCode(markets, inplayTotalGoalsCode)
	if total == nil || total.Options[0].OddsScaled != 5_900_000 {
		t.Fatalf("late total not mapped: %#v", total)
	}
	if inplayPeriod(items[1650870].Fixture.Status.Long) != "2H" ||
		inplayPeriod(items[1650726].Fixture.Status.Long) != "1H" {
		t.Fatal("period mapping is wrong")
	}
}

func TestNormalizedInplayTotalRejectsAmbiguousLines(t *testing.T) {
	truth, falsehood := true, false
	values := []apiFootballLiveOddValue{
		{Value: "Over", Odd: "1.9", Handicap: "2.5", Main: &falsehood},
		{Value: "Under", Odd: "1.9", Handicap: "2.5", Main: &falsehood},
		{Value: "Over", Odd: "2.4", Handicap: "2.5", Main: &falsehood},
		{Value: "Under", Odd: "1.5", Handicap: "2.5", Main: &falsehood},
	}
	if _, ok := normalizedInplayTotal(values); ok {
		t.Fatal("two unflagged 2.5 lines must be hidden")
	}
	values[2].Main, values[3].Main = &truth, &truth
	market, ok := normalizedInplayTotal(values)
	if !ok || market.Options[0].OddsScaled != 2_400_000 || market.Options[1].OddsScaled != 1_500_000 {
		t.Fatalf("main 2.5 line not selected: %#v %v", market, ok)
	}
	if _, ok = normalizedInplayTotal([]apiFootballLiveOddValue{
		{Value: "Over", Odd: "1.9", Handicap: "2.5"},
	}); ok {
		t.Fatal("a one-sided line must be hidden")
	}
	if _, ok = normalizedInplayMatchResult([]apiFootballLiveOddValue{
		{Value: "Home", Odd: "2"}, {Value: "Draw", Odd: "3"}, {Value: "Home", Odd: "2.1"},
		{Value: "Away", Odd: "4"},
	}); ok {
		t.Fatal("duplicate 1x2 outcome must be hidden")
	}
	result, ok := normalizedInplayMatchResult([]apiFootballLiveOddValue{
		{Value: "Away", Odd: "4"}, {Value: "Draw", Odd: "1"}, {Value: "Home", Odd: "2"},
	})
	if !ok || result.Options[1].Code != "DRAW" || result.Options[1].OddsScaled != 0 {
		t.Fatalf("unusable price must be kept as a suspended option: %#v %v", result, ok)
	}
}

func TestRegularTimeScore(t *testing.T) {
	two, one := 2, 1
	fixture := testUpstreamFixture(1, "AET", 2, 1, testKickoff)
	if _, _, ok := regularTimeScore(fixture); ok {
		t.Fatal("extra-time result without fulltime score must stay pending")
	}
	fixture.Score.Fulltime.Home, fixture.Score.Fulltime.Away = &one, &one
	if home, away, ok := regularTimeScore(fixture); !ok || home != 1 || away != 1 {
		t.Fatalf("fulltime score ignored: %d:%d %v", home, away, ok)
	}
	fixture = testUpstreamFixture(1, "FT", two, one, testKickoff)
	if home, away, ok := regularTimeScore(fixture); !ok || home != 2 || away != 1 {
		t.Fatalf("regular FT score: %d:%d %v", home, away, ok)
	}
}

var testKickoff = time.Date(2026, 12, 4, 16, 30, 0, 0, time.UTC)

func TestAdditionalInplayMarketsFromRecordedQuotes(t *testing.T) {
	item := loadLiveOddsSample(t)[1653365]
	markets := normalizedInplayMarkets(item)
	for _, check := range []struct {
		market, option string
		odds           int64
	}{
		{"LIVE_CORRECT_SCORE", "CS_1_1", 6000000},
		{"LIVE_DOUBLE_CHANCE", "DRAW_OR_AWAY", 1571000},
		{"LIVE_BOTH_TEAMS_SCORE", "YES", 2100000},
		{"LIVE_ODD_EVEN", "EVEN", 1800000},
	} {
		market := marketByCode(markets, check.market)
		if market == nil {
			t.Fatalf("missing %s", check.market)
		}
		found := false
		for _, opt := range market.Options {
			if opt.Code == check.option && opt.OddsScaled == check.odds && !opt.Suspended {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing recorded quote for %s", check.market, check.option)
		}
	}
	// Exclude outcomes already decided and suspend a main selection even
	// when another duplicate has a valid-looking price.
	one := 1
	item.Teams.Home.Goals, item.Teams.Away.Goals = &one, &one
	main := true
	item.Odds = append(item.Odds, apiFootballLiveBet{ID: 55, Values: []apiFootballLiveOddValue{{Value: "4-4", Odd: "4"}}})
	for i := range item.Odds {
		if item.Odds[i].ID != inplayBetCorrectScore {
			continue
		}
		item.Odds[i].Values = append(item.Odds[i].Values,
			apiFootballLiveOddValue{Value: "1-1", Odd: "9", Main: &main, Suspended: true},
			apiFootballLiveOddValue{Value: "2-1", Odd: "13"},
			apiFootballLiveOddValue{Value: "any other home win", Odd: "3"},
			apiFootballLiveOddValue{Value: "1--5", Odd: "3"},
			apiFootballLiveOddValue{Value: "4-2", Odd: "3", Handicap: "1"},
		)
	}
	markets = normalizedInplayMarkets(item)
	score := marketByCode(markets, "LIVE_CORRECT_SCORE")
	if score == nil || len(score.Options) != 2 || marketByCode(markets, "LIVE_BOTH_TEAMS_SCORE") != nil {
		t.Fatalf("unexpected ongoing markets: %+v", markets)
	}
	for _, opt := range score.Options {
		if opt.Code == "CS_1_1" && opt.Suspended && opt.OddsScaled == 9000000 {
			continue
		}
		if opt.Code == "CS_3_2" && !opt.Suspended {
			continue
		}
		t.Fatalf("unexpected score price: %+v", opt)
	}
	item.Teams.Home.Goals = nil
	markets = normalizedInplayMarkets(item)
	if marketByCode(markets, "LIVE_CORRECT_SCORE") != nil || marketByCode(markets, "LIVE_BOTH_TEAMS_SCORE") != nil {
		t.Fatal("missing score opened score-dependent markets")
	}
}
