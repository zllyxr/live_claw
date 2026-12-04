package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/sports"
	"github.com/zllyxr/live_claw/backend/internal/wallet"
)

// runtimeTestDB opens the restricted production role when its DSN is set,
// otherwise it reuses the fixture connection.
func runtimeTestDB(t *testing.T, ctx context.Context, env string, fallback *sql.DB) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv(env))
	if dsn == "" {
		return fallback
	}
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type fakeInplayUpstream struct {
	mu       sync.Mutex
	status   int
	live     []map[string]any
	fixtures []map[string]any
	requests map[string]int
}

func (f *fakeInplayUpstream) set(live []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.live = http.StatusOK, live
}

func (f *fakeInplayUpstream) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests[request.URL.Path]++
	if request.Header.Get("x-apisports-key") != "test-key" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch request.URL.Path {
	case "/odds/live":
		if f.status != http.StatusOK {
			w.WriteHeader(f.status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errors": []any{}, "paging": map[string]int{"current": 1, "total": 1},
			"response": f.live,
		})
	case "/fixtures":
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{}, "response": f.fixtures})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type liveQuote struct {
	period                    string
	elapsed, home, away       int
	homeOdd, drawOdd, awayOdd string
	overOdd, underOdd         string
	homeSuspended, blocked    bool
	update                    time.Time
	fixtureID                 int64
	withoutTotal              bool
	additional                []apiFootballLiveBet
}

func (q liveQuote) payload() map[string]any {
	long := map[string]string{"1H": "First Half", "HT": "Halftime", "2H": "Second Half", "ET": "Extra Time"}[q.period]
	odds := []any{map[string]any{
		"id": 59, "name": "Fulltime Result",
		"values": []any{
			map[string]any{"value": "Home", "odd": q.homeOdd, "handicap": nil, "main": nil, "suspended": q.homeSuspended},
			map[string]any{"value": "Draw", "odd": q.drawOdd, "handicap": nil, "main": nil, "suspended": false},
			map[string]any{"value": "Away", "odd": q.awayOdd, "handicap": nil, "main": nil, "suspended": false},
		},
	}}
	if !q.withoutTotal {
		odds = append(odds, map[string]any{
			"id": 36, "name": "Over/Under Line",
			"values": []any{
				map[string]any{"value": "Over", "odd": "1.7", "handicap": "2.25", "main": false, "suspended": false},
				map[string]any{"value": "Under", "odd": "2.1", "handicap": "2.25", "main": false, "suspended": false},
				map[string]any{"value": "Over", "odd": q.overOdd, "handicap": "2.5", "main": true, "suspended": false},
				map[string]any{"value": "Under", "odd": q.underOdd, "handicap": "2.5", "main": true, "suspended": false},
			},
		})
	}
	for _, market := range q.additional {
		odds = append(odds, market)
	}
	return map[string]any{
		"fixture": map[string]any{"id": q.fixtureID, "status": map[string]any{"long": long, "elapsed": q.elapsed}},
		"league":  map[string]any{"id": 1, "season": 2026},
		"teams": map[string]any{
			"home": map[string]any{"id": 1, "goals": q.home}, "away": map[string]any{"id": 2, "goals": q.away},
		},
		"status": map[string]any{"stopped": false, "blocked": q.blocked, "finished": false},
		"update": q.update.UTC().Format(time.RFC3339),
		"odds":   odds,
	}
}

func TestSportsInplayEndToEndIntegration(t *testing.T) {
	t.Run("regular_time_settlement", func(t *testing.T) { testInplayLifecycle(t, false) })
	t.Run("abandoned_match_refund", func(t *testing.T) { testInplayLifecycle(t, true) })
}

func testInplayLifecycle(t *testing.T, abandoned bool) {
	rootDB, ctx := sportsSyncTestDB(t)
	schedulerDB := runtimeTestDB(t, ctx, "CLAW_TEST_SCHEDULER_MYSQL_DSN", rootDB)
	apiDB := runtimeTestDB(t, ctx, "CLAW_TEST_API_MYSQL_DSN", rootDB)

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	fixtureID := time.Now().UnixNano()%1_000_000_000 + 3_000_000_000
	userResult, err := rootDB.ExecContext(ctx, `
		INSERT INTO users(username,password_hash,nickname,status)
		VALUES(?,'integration-test-only','滚球联调用户',1)`, "inplay_"+suffix)
	if err != nil {
		t.Fatal(err)
	}
	userID, _ := userResult.LastInsertId()
	publicID, _ := idgen.New()
	kickoff := time.Now().Add(-25 * time.Minute).Truncate(time.Second)
	matchResult, err := rootDB.ExecContext(ctx, `
		INSERT INTO sports_matches
			(public_match_id,source,source_match_id,competition,home_name,away_name,
			 kickoff_at,bet_close_at,match_status,bet_status,settle_status,min_bet,max_bet)
		VALUES(?,'api-football',?,'滚球联赛','主队','客队',?,?,'NS',1,0,10,500000)`,
		publicID, strconv.FormatInt(fixtureID, 10), kickoff, kickoff.Add(-5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	matchID, _ := matchResult.LastInsertId()
	marketResult, err := rootDB.ExecContext(ctx, `
		INSERT INTO sports_markets(match_id,market_code,name,settlement_rule,status,sort_order)
		VALUES(?,'MATCH_RESULT','胜平负','full_time_result',1,1)`, matchID)
	if err != nil {
		t.Fatal(err)
	}
	prematchMarketID, _ := marketResult.LastInsertId()
	if _, err = rootDB.ExecContext(ctx, `
		INSERT INTO sports_market_options(market_id,option_code,name,odds_scaled,result,status)
		VALUES(?,'HOME_WIN','主胜',2500000,0,1),(?,'DRAW','平',3000000,0,1),(?,'AWAY_WIN','客胜',2800000,0,1)`,
		prematchMarketID, prematchMarketID, prematchMarketID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = rootDB.ExecContext(cleanup, `DELETE item FROM sports_bet_items item JOIN sports_bet_orders o ON o.id=item.order_id WHERE o.match_id=?`, matchID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM sports_bet_orders WHERE match_id=?`, matchID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM sports_settlement_runs WHERE match_id=?`, matchID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE opt FROM sports_market_options opt JOIN sports_markets m ON m.id=opt.market_id WHERE m.match_id=?`, matchID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM sports_markets WHERE match_id=?`, matchID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM sports_matches WHERE id=?`, matchID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM wallet_ledger_entries WHERE user_id=?`, userID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM wallet_holds WHERE user_id=?`, userID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM wallet_accounts WHERE user_id=?`, userID)
		_, _ = rootDB.ExecContext(cleanup, `DELETE FROM users WHERE id=?`, userID)
	})

	const startingBalance = 10_000
	if _, err = wallet.New(rootDB).Apply(ctx, wallet.ApplyRequest{
		UserID: userID, Amount: startingBalance, BusinessType: "test_inplay_credit",
		BusinessID: "inplay-" + suffix, Description: "in-play integration test funds",
	}); err != nil {
		t.Fatal(err)
	}

	upstream := &fakeInplayUpstream{status: http.StatusOK, requests: map[string]int{}}
	server := httptest.NewServer(upstream)
	defer server.Close()
	runner := &Runner{
		db: schedulerDB, wallet: wallet.New(schedulerDB), now: time.Now,
		logger: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}
	runner.ConfigureSportsSync(SportsSyncConfig{
		BaseURL: server.URL, APIKey: "test-key", InplayEnabled: true, InplayInterval: 30 * time.Second,
	})
	apiWallet := wallet.New(apiDB)
	service := sports.New(apiDB, apiWallet)
	service.ConfigureInplay(sports.InplayConfig{Display: true, Betting: true, StaleAfter: 90 * time.Second})

	t1 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	base := liveQuote{
		fixtureID: fixtureID, period: "1H", elapsed: 20, homeOdd: "2.0", drawOdd: "3.2", awayOdd: "3.8",
		overOdd: "1.9", underOdd: "1.9", update: t1,
	}
	applySnapshot := func(quotes ...liveQuote) {
		t.Helper()
		items := make([]map[string]any, 0, len(quotes))
		for _, quote := range quotes {
			items = append(items, quote.payload())
		}
		upstream.set(items)
		if _, err := runner.syncSportsInplay(ctx); err != nil {
			t.Fatal(err)
		}
	}
	type optionRow struct {
		id, odds, version int64
		status            int
	}
	option := func(market, code string) optionRow {
		t.Helper()
		var row optionRow
		if err := rootDB.QueryRowContext(ctx, `
			SELECT opt.id,opt.odds_scaled,opt.quote_version,opt.status
			FROM sports_market_options opt JOIN sports_markets m ON m.id=opt.market_id
			WHERE m.match_id=? AND m.market_code=? AND opt.option_code=?`,
			matchID, market, code).Scan(&row.id, &row.odds, &row.version, &row.status); err != nil {
			t.Fatalf("%s/%s: %v", market, code, err)
		}
		return row
	}
	available := func() int64 {
		t.Helper()
		balance, err := apiWallet.Balance(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		return balance.Available
	}
	errorCode := func(err error) int {
		if err == nil {
			return 0
		}
		code, _ := sports.PublicError(err)
		return code
	}
	bet := func(trace string, optionID int64, version string, amount int64) (map[string]any, error) {
		item := fmt.Sprintf(`{"option_id":%d,"amount":%d`, optionID, amount)
		if version != "" {
			item += `,"quote_version":` + version
		}
		return service.PlaceBet(ctx, sports.BetRequest{
			UserID: userID, MatchID: publicID, ClientTraceID: trace, ItemsJSON: "[" + item + "}]",
		})
	}

	// 1. First complete snapshot opens both regular-time markets.
	applySnapshot(base)
	var status, period string
	var feedState, betStatus int
	if err = rootDB.QueryRowContext(ctx, `SELECT match_status,live_period,live_feed_state,bet_status FROM sports_matches WHERE id=?`, matchID).
		Scan(&status, &period, &feedState, &betStatus); err != nil || status != "LIVE" || period != "1H" || feedState != 1 || betStatus != 0 {
		t.Fatalf("match after first snapshot: %s %s %d %d %v", status, period, feedState, betStatus, err)
	}
	home := option("LIVE_MATCH_RESULT", "HOME_WIN")
	draw := option("LIVE_MATCH_RESULT", "DRAW")
	over := option("LIVE_TOTAL_GOALS", "OVER_2_5")
	if home.odds != 2_000_000 || home.version != 1 || home.status != 1 || over.odds != 1_900_000 {
		t.Fatalf("unexpected first quotes: %#v %#v", home, over)
	}

	// 2. A pre-match odds refresh must not touch live markets.
	var prematch apiFootballOdds
	prematch.Fixture.ID = fixtureID
	if _, err = runner.storeSportsOdds(ctx, prematch); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal([]byte(`{"fixture":{"id":`+strconv.FormatInt(fixtureID, 10)+`},"bookmakers":[{"bets":[{"id":1,"name":"Match Winner","values":[{"value":"Home","odd":"2.6"},{"value":"Draw","odd":"3.1"},{"value":"Away","odd":"2.7"}]}]}]}`), &prematch); err != nil {
		t.Fatal(err)
	}
	if _, err = runner.storeSportsOdds(ctx, prematch); err != nil {
		t.Fatal(err)
	}
	if option("LIVE_MATCH_RESULT", "HOME_WIN").status != 1 {
		t.Fatal("pre-match odds refresh closed the live market")
	}

	// 3. The API shows only live markets for the started match.
	bundle, err := service.MatchMarkets(ctx, publicID, userID)
	if err != nil {
		t.Fatal(err)
	}
	markets := bundle["markets"].([]map[string]any)
	if bundle["phase"] != "live" || bundle["bet_open"] != "1" || len(markets) != 2 ||
		markets[0]["market_code"] != "LIVE_MATCH_RESULT" || markets[1]["market_code"] != "LIVE_TOTAL_GOALS" {
		t.Fatalf("unexpected live bundle: %#v", bundle)
	}

	// Keep the three public views consistent even if the first preview is
	// suspended but the second market still has a usable price.
	setOptions := func(status int, marketCode string) {
		t.Helper()
		_, err := rootDB.ExecContext(ctx, `
			UPDATE sports_market_options o JOIN sports_markets m ON m.id=o.market_id
			SET o.status=? WHERE m.match_id=? AND m.phase='live' AND (m.market_code=? OR ?='')`,
			status, matchID, marketCode, marketCode)
		if err != nil {
			t.Fatal(err)
		}
	}
	checkViews := func(wantState, wantOpen string) {
		t.Helper()
		list, err := service.Home(ctx, "live", "", "")
		if err != nil {
			t.Fatal(err)
		}
		var listed map[string]any
		for _, row := range list["matches"].([]map[string]any) {
			if row["match_id"] == publicID {
				listed = row
				break
			}
		}
		detail, err := service.MatchDetail(ctx, publicID)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := service.MatchMarkets(ctx, publicID, userID)
		if err != nil {
			t.Fatal(err)
		}
		for _, view := range []map[string]any{listed, detail["match"].(map[string]any), bundle, bundle["match"].(map[string]any)} {
			if view["inplay_state"] != wantState || view["bet_open"] != wantOpen || view["bet_status_text"] != bundle["bet_status_text"] {
				t.Fatalf("inconsistent market availability: want %s/%s, got %v", wantState, wantOpen, view)
			}
		}
	}
	checkViews("open", "1")
	service.ConfigureInplay(sports.InplayConfig{Display: true, Betting: false, StaleAfter: 90 * time.Second})
	checkViews("display_only", "0")
	service.ConfigureInplay(sports.InplayConfig{Display: true, Betting: true, StaleAfter: 90 * time.Second})
	setOptions(2, "LIVE_MATCH_RESULT")
	checkViews("open", "1")
	setOptions(2, "LIVE_TOTAL_GOALS")
	checkViews("suspended", "0")
	setOptions(0, "")
	checkViews("no_markets", "0")
	setOptions(1, "")
	if _, err = rootDB.ExecContext(ctx, `UPDATE sports_matches SET live_quote_updated_at=NOW()-INTERVAL 5 MINUTE WHERE id=?`, matchID); err != nil {
		t.Fatal(err)
	}
	checkViews("stale", "0")
	if _, err = bet("stale-upstream-"+suffix, home.id, "1", 100); errorCode(err) != 1014 || available() != startingBalance {
		t.Fatalf("a fresh poll with an expired upstream price must not reserve funds: %v", err)
	}
	applySnapshot(base)
	checkViews("open", "1")

	// 4. A request without the confirmed version (older client) is refused.
	if _, err = bet("old-client-"+suffix, home.id, "", 100); errorCode(err) != 1013 {
		t.Fatalf("missing version must be refused with 1013, got %v", err)
	}
	if available() != startingBalance {
		t.Fatal("refused bet changed the wallet")
	}

	// 5. Confirmed version is accepted and snapshotted; a retry is idempotent.
	order, err := bet("home-"+suffix, home.id, "1", 1000)
	if err != nil {
		t.Fatal(err)
	}
	again, err := bet("home-"+suffix, home.id, "1", 1000)
	if err != nil || again["id"] != order["id"] {
		t.Fatalf("retry created another order: %v %v %v", order["id"], again, err)
	}
	drawOrder, err := bet("draw-"+suffix, draw.id, "1", 500)
	if err != nil {
		t.Fatal(err)
	}
	var holds int
	if err = rootDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM wallet_holds WHERE user_id=?`, userID).Scan(&holds); err != nil || holds != 2 {
		t.Fatalf("expected 2 holds, got %d %v", holds, err)
	}
	var itemPhase, itemScore string
	var itemVersion, itemOdds int64
	var itemElapsed sql.NullInt64
	if err = rootDB.QueryRowContext(ctx, `
		SELECT phase,quote_version,odds_scaled,match_score,match_elapsed FROM sports_bet_items WHERE order_id=?`,
		order["id"]).Scan(&itemPhase, &itemVersion, &itemOdds, &itemScore, &itemElapsed); err != nil ||
		itemPhase != "live" || itemVersion != 1 || itemOdds != 2_000_000 || itemScore != "0:0" || itemElapsed.Int64 != 20 {
		t.Fatalf("bet snapshot: %s v%d %d %s %v %v", itemPhase, itemVersion, itemOdds, itemScore, itemElapsed, err)
	}
	if available() != startingBalance-1500 {
		t.Fatalf("available after bets = %d", available())
	}

	// 6. A price change bumps only the changed option; the old version is refused
	//    with the new quote and the wallet is unchanged.
	t2 := t1.Add(5 * time.Second)
	changed := base
	changed.update, changed.homeOdd, changed.home, changed.elapsed = t2, "2.2", 0, 24
	applySnapshot(changed)
	if got := option("LIVE_MATCH_RESULT", "HOME_WIN"); got.version != 2 || got.odds != 2_200_000 {
		t.Fatalf("changed option: %#v", got)
	}
	if got := option("LIVE_MATCH_RESULT", "DRAW"); got.version != 1 {
		t.Fatalf("unchanged option version moved: %#v", got)
	}
	_, err = bet("stale-"+suffix, home.id, "1", 100)
	if errorCode(err) != 1013 {
		t.Fatalf("old version must be refused, got %v", err)
	}
	data, _ := sports.PublicErrorData(err).(map[string]any)
	quotes, _ := data["options"].([]map[string]any)
	if len(quotes) != 1 || quotes[0]["quote_version"] != "2" || quotes[0]["odds"] != "2.2" {
		t.Fatalf("change response must carry the new quote: %#v", data)
	}
	if available() != startingBalance-1500 {
		t.Fatal("refused changed-price bet moved funds")
	}

	// 7. A delayed older response never overwrites newer quotes.
	applySnapshot(base)
	if got := option("LIVE_MATCH_RESULT", "HOME_WIN"); got.version != 2 || got.odds != 2_200_000 {
		t.Fatalf("delayed snapshot reopened old quote: %#v", got)
	}

	// 8. Option suspension and fixture blocking stop acceptance.
	suspended := changed
	suspended.update, suspended.homeSuspended = t2.Add(5*time.Second), true
	applySnapshot(suspended)
	if got := option("LIVE_MATCH_RESULT", "HOME_WIN"); got.status != 2 || got.version != 3 {
		t.Fatalf("suspended option: %#v", got)
	}
	if _, err = bet("suspended-"+suffix, home.id, "3", 100); errorCode(err) != 1014 {
		t.Fatalf("suspended option must return 1014, got %v", err)
	}
	blocked := changed
	blocked.update, blocked.blocked = t2.Add(10*time.Second), true
	applySnapshot(blocked)
	if _, err = bet("blocked-"+suffix, draw.id, "1", 100); errorCode(err) != 1014 {
		t.Fatalf("blocked fixture must return 1014, got %v", err)
	}

	// 9. Upstream failure (429) changes nothing; old data closes by itself.
	reopened := changed
	reopened.update = t2.Add(15 * time.Second)
	applySnapshot(reopened)
	upstream.mu.Lock()
	upstream.status = http.StatusTooManyRequests
	upstream.mu.Unlock()
	if _, err = runner.syncSportsInplay(ctx); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected 429 error, got %v", err)
	}
	if option("LIVE_MATCH_RESULT", "DRAW").status != 1 {
		t.Fatal("failed request changed stored quotes")
	}
	if _, err = rootDB.ExecContext(ctx, `UPDATE sports_matches SET live_quote_received_at=live_quote_received_at-INTERVAL 5 MINUTE WHERE id=?`, matchID); err != nil {
		t.Fatal(err)
	}
	if bundle, err = service.MatchMarkets(ctx, publicID, userID); err != nil || bundle["inplay_state"] != "stale" || bundle["bet_open"] != "0" {
		t.Fatalf("stale quotes must close: %v %v", bundle["inplay_state"], err)
	}
	if _, err = bet("stale-feed-"+suffix, draw.id, "1", 100); errorCode(err) != 1014 {
		t.Fatalf("stale feed must return 1014, got %v", err)
	}

	// Replay the new markets, open one order per outcome, and grade the
	// original orders after their prices have been removed from the feed.
	expanded := reopened
	expanded.update = t2.Add(18 * time.Second)
	for _, market := range loadLiveOddsSample(t)[1653365].Odds {
		switch market.ID {
		case inplayBetCorrectScore, inplayBetDoubleChance, inplayBetOddEven, inplayBetBothTeamsScore:
			expanded.additional = append(expanded.additional, market)
		}
	}
	applySnapshot(expanded)
	bundle, err = service.MatchMarkets(ctx, publicID, userID)
	if err != nil || len(bundle["markets"].([]map[string]any)) != 6 {
		t.Fatalf("expanded markets: %v %v", bundle, err)
	}
	orders := map[any]int{order["id"]: 2, drawOrder["id"]: 1}
	var extraStake, extraPayout int64
	for _, check := range []struct {
		market, code string
		win          bool
	}{
		{"LIVE_CORRECT_SCORE", "CS_1_1", true}, {"LIVE_CORRECT_SCORE", "CS_2_1", false},
		{"LIVE_DOUBLE_CHANCE", "HOME_OR_DRAW", true}, {"LIVE_DOUBLE_CHANCE", "DRAW_OR_AWAY", true}, {"LIVE_DOUBLE_CHANCE", "HOME_OR_AWAY", false},
		{"LIVE_BOTH_TEAMS_SCORE", "YES", true}, {"LIVE_BOTH_TEAMS_SCORE", "NO", false},
		{"LIVE_ODD_EVEN", "EVEN", true}, {"LIVE_ODD_EVEN", "ODD", false},
	} {
		quote := option(check.market, check.code)
		trace := check.code + "-" + suffix
		result, placeErr := bet(trace, quote.id, strconv.FormatInt(quote.version, 10), 100)
		if placeErr != nil {
			t.Fatalf("place %s: %v", check.code, placeErr)
		}
		retry, retryErr := bet(trace, quote.id, strconv.FormatInt(quote.version, 10), 100)
		if retryErr != nil || retry["id"] != result["id"] {
			t.Fatalf("retry %s: %v", check.code, retryErr)
		}
		orders[result["id"]] = 2
		extraStake += 100
		if check.win {
			orders[result["id"]] = 1
			extraPayout += 100 * quote.odds / 1000000
		}
	}
	if got := available(); got != startingBalance-1500-extraStake {
		t.Fatalf("expanded market holds: %d", got)
	}
	// Score may advance in the fixture feed before the next odds update.
	if _, err = rootDB.ExecContext(ctx, "UPDATE sports_matches SET home_score=1,away_score=1 WHERE id=?", matchID); err != nil {
		t.Fatal(err)
	}
	for _, q := range []optionRow{option("LIVE_CORRECT_SCORE", "CS_0_0"), option("LIVE_BOTH_TEAMS_SCORE", "YES")} {
		if _, err = bet("decided-"+suffix, q.id, strconv.FormatInt(q.version, 10), 100); errorCode(err) != 1014 {
			t.Fatalf("decided market: %v", err)
		}
	}
	// 10. A withdrawn line closes immediately; a fixture missing from a complete
	//     snapshot closes all of its live markets.
	noTotal := reopened
	noTotal.update, noTotal.withoutTotal = t2.Add(20*time.Second), true
	applySnapshot(noTotal)
	if option("LIVE_TOTAL_GOALS", "OVER_2_5").status != 0 || option("LIVE_MATCH_RESULT", "DRAW").status != 1 {
		t.Fatal("withdrawn 2.5 line still open")
	}
	applySnapshot()
	if option("LIVE_MATCH_RESULT", "DRAW").status != 0 {
		t.Fatal("absent fixture kept live quotes")
	}

	if abandoned {
		fixture := testUpstreamFixture(fixtureID, "ABD", 1, 1, kickoff)
		if _, err = runner.storeSportsFixture(ctx, fixture, false); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			if err = runner.settleSportsMatch(ctx, matchID); err != nil {
				t.Fatal(err)
			}
		}
		var refunded int
		if err = rootDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sports_bet_orders WHERE match_id=? AND status=3 AND total_payout=total_bet`, matchID).Scan(&refunded); err != nil || refunded != len(orders) || available() != startingBalance {
			t.Fatalf("refund orders=%d want=%d balance=%d err=%v", refunded, len(orders), available(), err)
		}
		return
	}
	// Verify other final scores against these same withdrawn markets without
	// persisting the results before the real fixture follow-up below.
	for _, scenario := range []struct {
		home, away int
		winners    string
	}{
		{0, 0, "CS_0_0,DRAW_OR_AWAY,EVEN,HOME_OR_DRAW,NO"},
		{0, 3, "DRAW_OR_AWAY,HOME_OR_AWAY,NO,ODD"},
		{2, 1, "CS_2_1,HOME_OR_AWAY,HOME_OR_DRAW,ODD,YES"},
	} {
		t.Run(fmt.Sprintf("score_%d_%d", scenario.home, scenario.away), func(t *testing.T) {
			tx, err := schedulerDB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err = finalizeSportsMarketResults(ctx, tx, matchID, scenario.home, scenario.away); err != nil {
				t.Fatal(err)
			}
			var winners string
			err = tx.QueryRowContext(ctx, `SELECT GROUP_CONCAT(o.option_code ORDER BY o.option_code SEPARATOR ',') FROM sports_market_options o JOIN sports_markets m ON m.id=o.market_id WHERE m.match_id=? AND m.market_code IN ('LIVE_CORRECT_SCORE','LIVE_DOUBLE_CHANCE','LIVE_BOTH_TEAMS_SCORE','LIVE_ODD_EVEN') AND o.result=1`, matchID).Scan(&winners)
			if err != nil || winners != scenario.winners {
				t.Fatalf("winning options %q want %q (%v)", winners, scenario.winners, err)
			}
		})
	}
	// 11. Extra time is never open even with prices.
	extra := reopened
	extra.update, extra.period, extra.elapsed = t2.Add(30*time.Second), "ET", 95
	applySnapshot(extra)
	if _, err = bet("extra-"+suffix, draw.id, strconv.FormatInt(option("LIVE_MATCH_RESULT", "DRAW").version, 10), 100); errorCode(err) != 1005 {
		t.Fatalf("extra time must be closed, got %v", err)
	}

	// 12. Finished after extra time: without the 90-minute score the result is
	//     held for review; with it, both live markets settle on 1:1.
	one, two := 1, 2
	finished := testUpstreamFixture(fixtureID, "AET", two, one, kickoff)
	upstream.mu.Lock()
	upstream.fixtures = []map[string]any{}
	raw, _ := json.Marshal(finished)
	var finishedMap map[string]any
	_ = json.Unmarshal(raw, &finishedMap)
	upstream.fixtures = []map[string]any{finishedMap}
	upstream.mu.Unlock()
	if _, err = runner.syncSportsTrackedFixtures(ctx); err != nil {
		t.Fatal(err)
	}
	var resultStatus, settleStatus int
	if err = rootDB.QueryRowContext(ctx, `SELECT result_status,settle_status,match_status FROM sports_matches WHERE id=?`, matchID).
		Scan(&resultStatus, &settleStatus, &status); err != nil || resultStatus != 2 || settleStatus != 0 || status != "FT" {
		t.Fatalf("missing regular score must wait for review: %d %d %s %v", resultStatus, settleStatus, status, err)
	}
	if err = runner.settleSportsMatches(ctx); err != nil {
		t.Fatal(err)
	}
	if available() != startingBalance-1500-extraStake {
		t.Fatal("pending-review match was settled")
	}
	finished.Score.Fulltime.Home, finished.Score.Fulltime.Away = &one, &one
	raw, _ = json.Marshal(finished)
	finishedMap = nil
	_ = json.Unmarshal(raw, &finishedMap)
	upstream.mu.Lock()
	upstream.fixtures = []map[string]any{finishedMap}
	upstream.mu.Unlock()
	if _, err = runner.syncSportsTrackedFixtures(ctx); err != nil {
		t.Fatal(err)
	}
	var regularHome, regularAway sql.NullInt64
	if err = rootDB.QueryRowContext(ctx, `SELECT result_status,settle_status,regular_home_score,regular_away_score FROM sports_matches WHERE id=?`, matchID).
		Scan(&resultStatus, &settleStatus, &regularHome, &regularAway); err != nil || resultStatus != 1 || settleStatus != 1 ||
		regularHome.Int64 != 1 || regularAway.Int64 != 1 {
		t.Fatalf("regular score not confirmed: %d %d %v:%v %v", resultStatus, settleStatus, regularHome, regularAway, err)
	}
	for _, check := range []struct {
		market, code string
		result       int
	}{
		{"LIVE_MATCH_RESULT", "DRAW", 1}, {"LIVE_MATCH_RESULT", "HOME_WIN", 2},
		{"LIVE_TOTAL_GOALS", "UNDER_2_5", 1}, {"LIVE_TOTAL_GOALS", "OVER_2_5", 2},
		{"MATCH_RESULT", "DRAW", 1},
	} {
		var result int
		if err = rootDB.QueryRowContext(ctx, `
			SELECT opt.result FROM sports_market_options opt JOIN sports_markets m ON m.id=opt.market_id
			WHERE m.match_id=? AND m.market_code=? AND opt.option_code=?`, matchID, check.market, check.code).Scan(&result); err != nil || result != check.result {
			t.Fatalf("%s/%s result=%d want %d (%v)", check.market, check.code, result, check.result, err)
		}
	}
	for i := 0; i < 2; i++ {
		if err = runner.settleSportsMatches(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Home 1000 lost; draw 500 at 3.2 pays 1600. Settling twice pays once.
	want := int64(startingBalance-1500+1600) - extraStake + extraPayout
	if got := available(); got != want {
		t.Fatalf("balance after settlement = %d, want %d", got, want)
	}
	for id, wantStatus := range orders {
		var orderStatus int
		if err = rootDB.QueryRowContext(ctx, `SELECT status FROM sports_bet_orders WHERE id=?`, id).Scan(&orderStatus); err != nil || orderStatus != wantStatus {
			t.Fatalf("order %v status=%d want %d %v", id, orderStatus, wantStatus, err)
		}
	}
	if upstream.requests["/odds/live"] < 10 {
		t.Fatalf("unexpected request count %v", upstream.requests)
	}
}
