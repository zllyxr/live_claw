package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/sports"
)

// In-play quotes come from API-Football /odds/live. One request returns every
// fixture in play, so the request rate is independent of how many fixtures or
// viewers the platform has. Only fixtures already in the catalog are stored.
// The six supported markets cover regular time including stoppage time.
// The totals market uses 2.5 only. Whole and quarter lines require push
// or split settlement and are not treated as half-goal lines.
//
// A failed or partial request never changes stored quotes; the API closes
// quotes that have not been confirmed by a complete snapshot within its
// freshness threshold.

const (
	inplayMatchResultCode   = "LIVE_MATCH_RESULT"
	inplayTotalGoalsCode    = "LIVE_TOTAL_GOALS"
	inplayBetFulltime       = 59
	inplayBetOverUnder      = 36
	inplayBetCorrectScore   = 23
	inplayBetOddEven        = 68
	inplayBetBothTeamsScore = 69
	inplayBetDoubleChance   = 72
	inplayMaxBackoff        = 5 * time.Minute
	inplayLogInterval       = 10 * time.Minute
)

type sportsInplayState struct {
	nextRun     time.Time
	failures    int
	lastLogged  time.Time
	lastSuccess time.Time
}

type apiFootballLiveOddsResponse struct {
	Errors any `json:"errors"`
	Paging struct {
		Current int `json:"current"`
		Total   int `json:"total"`
	} `json:"paging"`
	Response []apiFootballLiveOdds `json:"response"`
}

type apiFootballLiveOdds struct {
	Fixture struct {
		ID     int64 `json:"id"`
		Status struct {
			Long    string `json:"long"`
			Elapsed *int   `json:"elapsed"`
		} `json:"status"`
	} `json:"fixture"`
	Teams struct {
		Home struct {
			Goals *int `json:"goals"`
		} `json:"home"`
		Away struct {
			Goals *int `json:"goals"`
		} `json:"away"`
	} `json:"teams"`
	Status struct {
		Stopped  bool `json:"stopped"`
		Blocked  bool `json:"blocked"`
		Finished bool `json:"finished"`
	} `json:"status"`
	Update string               `json:"update"`
	Odds   []apiFootballLiveBet `json:"odds"`
}

type apiFootballLiveBet struct {
	ID     int64                     `json:"id"`
	Name   string                    `json:"name"`
	Values []apiFootballLiveOddValue `json:"values"`
}

type apiFootballLiveOddValue struct {
	Value     apiSportsScalar `json:"value"`
	Odd       apiSportsScalar `json:"odd"`
	Handicap  apiSportsScalar `json:"handicap"`
	Main      *bool           `json:"main"`
	Suspended bool            `json:"suspended"`
}

type inplayMarket struct {
	Code    string
	Name    string
	Rule    string
	BetID   int64
	Options []inplayOption
}

type inplayOption struct {
	Code       string
	Name       string
	OddsScaled int64 // 0 when the upstream price is unusable.
	Suspended  bool
}

func (r *Runner) runSportsInplayLoop(ctx context.Context) {
	interval := r.sports.config.InplayInterval
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		now := r.now()
		if !r.inplay.nextRun.IsZero() && now.Before(r.inplay.nextRun) {
			continue
		}
		if r.redis != nil {
			// Several scheduler replicas share one request budget.
			acquired, err := r.redis.SetNX(
				ctx, "scheduler:v2:sports-inplay:lock",
				strconv.FormatInt(now.UnixNano(), 10), interval-500*time.Millisecond,
			).Result()
			if err != nil || !acquired {
				r.inplay.nextRun = now.Add(interval)
				continue
			}
		}
		r.runSportsInplayOnce(ctx)
	}
}

func (r *Runner) runSportsInplayOnce(ctx context.Context) {
	config := r.sports.config
	started := r.now()
	runCtx, cancel := context.WithTimeout(ctx, config.InplayInterval+10*time.Second)
	defer cancel()
	count, err := r.syncSportsInplay(runCtx)
	now := r.now()
	if err != nil {
		r.inplay.failures++
		backoff := config.InplayInterval << min(r.inplay.failures, 6)
		if backoff > inplayMaxBackoff {
			backoff = inplayMaxBackoff
		}
		r.inplay.nextRun = now.Add(backoff)
		r.recordSportsSync(ctx, "api-football", "inplay", count, err)
		if r.logger != nil {
			r.logger.Error("sync sports in-play quotes", "error", err, "retry_in", backoff.String())
		}
		return
	}
	r.inplay.failures = 0
	r.inplay.lastSuccess = now
	r.inplay.nextRun = started.Add(config.InplayInterval)
	if r.inplay.lastLogged.IsZero() || now.Sub(r.inplay.lastLogged) >= inplayLogInterval {
		r.inplay.lastLogged = now
		r.recordSportsSync(ctx, "api-football", "inplay", count, nil)
	}
}

// syncSportsInplay applies one complete /odds/live snapshot and returns the
// number of catalog fixtures it updated.
func (r *Runner) syncSportsInplay(ctx context.Context) (int, error) {
	items, err := r.fetchSportsLiveOdds(ctx)
	if err != nil {
		return 0, err
	}
	receivedAt := r.now()
	present := make(map[string]struct{}, len(items))
	updated := 0
	for _, item := range items {
		if item.Fixture.ID < 1 {
			continue
		}
		quoteAt, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(item.Update))
		if parseErr != nil {
			// Without an upstream time the snapshot cannot be ordered against
			// stored quotes. Treat the fixture as absent so it closes.
			continue
		}
		sourceID := strconv.FormatInt(item.Fixture.ID, 10)
		present[sourceID] = struct{}{}
		changed, applyErr := r.storeSportsInplayFixture(ctx, item, quoteAt, receivedAt)
		if applyErr != nil {
			return updated, fmt.Errorf("fixture %s: %w", sourceID, applyErr)
		}
		if changed {
			updated++
		}
	}
	if err = r.withdrawAbsentSportsInplay(ctx, present); err != nil {
		return updated, err
	}
	return updated, nil
}

func (r *Runner) fetchSportsLiveOdds(ctx context.Context) ([]apiFootballLiveOdds, error) {
	items := make([]apiFootballLiveOdds, 0, 64)
	for page := 1; page <= 20; page++ {
		query := url.Values{}
		if page > 1 {
			query.Set("page", strconv.Itoa(page))
		}
		var payload apiFootballLiveOddsResponse
		if err := r.fetchSports(ctx, "/odds/live", query, &payload); err != nil {
			return nil, err
		}
		if apiSportsHasErrors(payload.Errors) {
			return nil, fmt.Errorf("upstream errors: %v", payload.Errors)
		}
		items = append(items, payload.Response...)
		if payload.Paging.Total == 0 || page >= payload.Paging.Total {
			return items, nil
		}
	}
	return nil, errors.New("in-play odds pagination exceeded safety limit")
}

func (r *Runner) storeSportsInplayFixture(
	ctx context.Context,
	item apiFootballLiveOdds,
	quoteAt time.Time,
	receivedAt time.Time,
) (bool, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck
	var matchID int64
	var matchStatus string
	var settleStatus int
	var storedQuoteAt sql.NullTime
	err = tx.QueryRowContext(ctx, `
		SELECT id,match_status,settle_status,live_quote_updated_at
		FROM sports_matches
		WHERE source='api-football' AND source_match_id=? FOR UPDATE`,
		strconv.FormatInt(item.Fixture.ID, 10),
	).Scan(&matchID, &matchStatus, &settleStatus, &storedQuoteAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if settleStatus != 0 || sportsMatchIsTerminal(matchStatus) {
		return false, nil
	}
	if storedQuoteAt.Valid && quoteAt.Before(storedQuoteAt.Time) {
		// A delayed older response must never overwrite or reopen newer quotes.
		return false, nil
	}
	period := inplayPeriod(item.Fixture.Status.Long)
	feedState := 1
	switch {
	case item.Status.Finished:
		feedState = 4
	case item.Status.Stopped:
		feedState = 3
	case item.Status.Blocked:
		feedState = 2
	}
	nextStatus := matchStatus
	switch period {
	case "1H", "2H", "ET", "BT", "P", "SUSP", "INT", "LIVE":
		nextStatus = "LIVE"
	case "HT":
		nextStatus = "HT"
	}
	var elapsed any
	if value := item.Fixture.Status.Elapsed; value != nil && *value >= 0 && *value < 200 {
		elapsed = *value
	}
	var homeGoals, awayGoals any
	if nextStatus != "NS" && item.Teams.Home.Goals != nil && item.Teams.Away.Goals != nil &&
		*item.Teams.Home.Goals >= 0 && *item.Teams.Away.Goals >= 0 {
		homeGoals, awayGoals = *item.Teams.Home.Goals, *item.Teams.Away.Goals
	}
	if _, err = tx.ExecContext(ctx, `
		UPDATE sports_matches
		SET live_period=?,live_elapsed=?,live_feed_state=?,
		    live_quote_updated_at=?,live_quote_received_at=?,
		    match_status=?,
		    bet_status=IF(?='NS',bet_status,0),
		    home_score=COALESCE(?,home_score),away_score=COALESCE(?,away_score)
		WHERE id=?`,
		period, elapsed, feedState, quoteAt.UTC(), receivedAt, nextStatus,
		nextStatus, homeGoals, awayGoals, matchID,
	); err != nil {
		return false, err
	}
	markets := normalizedInplayMarkets(item)
	kept := make([]any, 0, len(markets))
	for index, market := range markets {
		kept = append(kept, market.Code)
		if err = storeInplayMarket(ctx, tx, matchID, market, len(markets)-index, quoteAt); err != nil {
			return false, err
		}
	}
	if err = withdrawInplayMarkets(ctx, tx, matchID, kept); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func storeInplayMarket(
	ctx context.Context,
	tx *sql.Tx,
	matchID int64,
	market inplayMarket,
	sortOrder int,
	quoteAt time.Time,
) error {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sports_markets
			(match_id,phase,market_code,name,settlement_rule,source_bet_id,status,sort_order)
		VALUES(?,'live',?,?,?,?,1,?)
		ON DUPLICATE KEY UPDATE
			name=VALUES(name),settlement_rule=VALUES(settlement_rule),
			source_bet_id=VALUES(source_bet_id),status=1,sort_order=VALUES(sort_order)`,
		matchID, market.Code, market.Name, market.Rule, market.BetID, sortOrder,
	); err != nil {
		return err
	}
	var marketID int64
	var phase string
	if err := tx.QueryRowContext(ctx, `
		SELECT id,phase FROM sports_markets WHERE match_id=? AND market_code=?`,
		matchID, market.Code,
	).Scan(&marketID, &phase); err != nil {
		return err
	}
	if phase != "live" {
		return fmt.Errorf("market %s exists outside the live phase", market.Code)
	}
	codes := make([]any, 0, len(market.Options))
	for _, option := range market.Options {
		status := 1
		if option.Suspended || option.OddsScaled <= 1_000_000 {
			status = 2
		}
		codes = append(codes, option.Code)
		// Assignments run left to right: quote_version compares against the
		// stored price and status before they are replaced.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sports_market_options
				(market_id,option_code,name,odds_scaled,quote_version,result,status,source_updated_at)
			VALUES(?,?,?,?,1,0,?,?)
			ON DUPLICATE KEY UPDATE
				quote_version=IF(
					odds_scaled<>IF(?>1000000,?,odds_scaled) OR status<>?,
					quote_version+1, quote_version),
				odds_scaled=IF(?>1000000,?,odds_scaled),
				status=?,name=?,source_updated_at=?`,
			marketID, option.Code, option.Name, option.OddsScaled, status, quoteAt.UTC(),
			option.OddsScaled, option.OddsScaled, status,
			option.OddsScaled, option.OddsScaled,
			status, option.Name, quoteAt.UTC(),
		); err != nil {
			return err
		}
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(codes)), ",")
	args := append([]any{marketID}, codes...)
	_, err := tx.ExecContext(ctx, `
		UPDATE sports_market_options
		SET quote_version=quote_version+1,status=0
		WHERE market_id=? AND status<>0 AND option_code NOT IN (`+placeholders+`)`,
		args...,
	)
	return err
}

// withdrawInplayMarkets closes every live market of the match except kept.
func withdrawInplayMarkets(ctx context.Context, tx *sql.Tx, matchID int64, kept []any) error {
	filter := ""
	args := []any{matchID}
	if len(kept) > 0 {
		filter = " AND market.market_code NOT IN (" +
			strings.TrimRight(strings.Repeat("?,", len(kept)), ",") + ")"
		args = append(args, kept...)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sports_market_options option_item
		JOIN sports_markets market ON market.id=option_item.market_id
		SET option_item.quote_version=option_item.quote_version+1,option_item.status=0
		WHERE market.match_id=? AND market.phase='live' AND option_item.status<>0`+filter,
		args...,
	); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE sports_markets market SET market.status=0
		WHERE market.match_id=? AND market.phase='live' AND market.status<>0`+filter,
		args...,
	)
	return err
}

// withdrawAbsentSportsInplay closes live quotes of fixtures that a complete
// snapshot no longer contains.
func (r *Runner) withdrawAbsentSportsInplay(ctx context.Context, present map[string]struct{}) error {
	rows, err := r.db.QueryContext(ctx, `
		SELECT match_row.id,match_row.source_match_id
		FROM sports_matches match_row
		WHERE match_row.source='api-football'
		  AND (match_row.live_feed_state<>0 OR EXISTS (
			  SELECT 1 FROM sports_markets market
			  WHERE market.match_id=match_row.id AND market.phase='live' AND market.status<>0
		  ))`)
	if err != nil {
		return err
	}
	absent := make([]int64, 0, 16)
	for rows.Next() {
		var id int64
		var sourceID string
		if err = rows.Scan(&id, &sourceID); err != nil {
			rows.Close() //nolint:errcheck
			return err
		}
		if _, ok := present[sourceID]; !ok {
			absent = append(absent, id)
		}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, matchID := range absent {
		tx, txErr := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if txErr != nil {
			return txErr
		}
		var settleStatus int
		if txErr = tx.QueryRowContext(ctx, `
			SELECT settle_status FROM sports_matches WHERE id=? FOR UPDATE`, matchID,
		).Scan(&settleStatus); txErr == nil {
			_, txErr = tx.ExecContext(ctx, `
				UPDATE sports_matches SET live_feed_state=0 WHERE id=?`, matchID)
		}
		if txErr == nil {
			txErr = withdrawInplayMarkets(ctx, tx, matchID, nil)
		}
		if txErr == nil {
			txErr = tx.Commit()
		}
		if txErr != nil {
			_ = tx.Rollback()
			return txErr
		}
	}
	return nil
}

func inplayPeriod(long string) string {
	value := strings.ToLower(strings.TrimSpace(long))
	switch {
	case strings.HasPrefix(value, "first half"):
		return "1H"
	case value == "halftime" || value == "half time":
		return "HT"
	case strings.HasPrefix(value, "second half"), strings.HasPrefix(value, "2nd half"):
		return "2H"
	case value == "extra time":
		return "ET"
	case value == "break time":
		return "BT"
	case strings.HasPrefix(value, "penalty"):
		return "P"
	case value == "match suspended":
		return "SUSP"
	case value == "match interrupted":
		return "INT"
	case strings.HasPrefix(value, "match finished"):
		return "FT"
	case value == "not started":
		return "NS"
	case value == "in progress":
		return "LIVE"
	default:
		return ""
	}
}

func normalizedInplayMarkets(item apiFootballLiveOdds) []inplayMarket {
	// Each ID refers to the in-play dictionary. Reject duplicate market
	// entries rather than treating a partial definition as an authoritative one.
	values := make(map[int64][]apiFootballLiveOddValue, len(item.Odds))
	for _, bet := range item.Odds {
		if _, duplicate := values[bet.ID]; duplicate {
			values[bet.ID] = nil
		} else {
			values[bet.ID] = bet.Values
		}
	}
	markets := make([]inplayMarket, 0, 6)
	if market, ok := normalizedInplayMatchResult(values[inplayBetFulltime]); ok {
		markets = append(markets, market)
	}
	if market, ok := normalizedInplayTotal(values[inplayBetOverUnder]); ok {
		markets = append(markets, market)
	}
	home, away := item.Teams.Home.Goals, item.Teams.Away.Goals
	haveScore := home != nil && away != nil && *home >= 0 && *away >= 0
	for _, definition := range inplayFixedMarkets {
		if definition.id == inplayBetBothTeamsScore && (!haveScore || !sports.InplayOutcomePossible(definition.code, "", *home, *away)) {
			continue
		}
		options := inplaySelections(values[definition.id], definition.normalize)
		if len(options) == definition.size {
			markets = append(markets, inplayMarket{
				Code: definition.code, Name: definition.name, Rule: definition.rule,
				BetID: definition.id, Options: options,
			})
		}
	}
	if haveScore {
		normalizeScore := func(value string) (string, string) {
			if !inplayExactScore.MatchString(strings.TrimSpace(value)) {
				return "", ""
			}
			code, name := normalizedCorrectScore(value)
			if !sports.InplayOutcomePossible("LIVE_CORRECT_SCORE", code, *home, *away) {
				return "", ""
			}
			return code, name
		}
		options := inplaySelections(values[inplayBetCorrectScore], normalizeScore)
		if len(options) > 0 {
			markets = append(markets, inplayMarket{
				Code: "LIVE_CORRECT_SCORE", Name: "滚球·全场比分", Rule: "regular_time_score",
				BetID: inplayBetCorrectScore, Options: options,
			})
		}
	}
	return markets
}

var inplayExactScore = regexp.MustCompile(`^[0-9]{1,2}[-:][0-9]{1,2}$`)

var inplayFixedMarkets = []struct {
	id               int64
	code, name, rule string
	size             int
	normalize        func(string) (string, string)
}{
	{inplayBetDoubleChance, "LIVE_DOUBLE_CHANCE", "滚球·双重机会", "regular_time_double_chance", 3, normalizedDoubleChance},
	{inplayBetBothTeamsScore, "LIVE_BOTH_TEAMS_SCORE", "滚球·双方进球", "regular_time_both_teams_score", 2, normalizedBothTeamsScore},
	{inplayBetOddEven, "LIVE_ODD_EVEN", "滚球·总进球单双", "regular_time_total_odd_even", 2, normalizedOddEven},
}

// In-play prices may include several quotes for one selection. Only a
// uniquely identified main quote is usable in that case.
func inplaySelections(values []apiFootballLiveOddValue, normalize func(string) (string, string)) []inplayOption {
	type selection struct {
		option           inplayOption
		count, mainCount int
	}
	byCode := make(map[string]*selection)
	ordered := make([]*selection, 0, len(values))
	for _, value := range values {
		if value.Handicap != "" {
			continue
		}
		code, name := normalize(string(value.Value))
		if code == "" {
			continue
		}
		row := byCode[code]
		if row == nil {
			row = &selection{}
			byCode[code] = row
			ordered = append(ordered, row)
		}
		row.count++
		main := value.Main != nil && *value.Main
		if main {
			row.mainCount++
		}
		if row.count == 1 || main {
			odds, _ := scaledSportsOdds(string(value.Odd))
			row.option = inplayOption{Code: code, Name: name, OddsScaled: odds, Suspended: value.Suspended}
		}
	}
	options := make([]inplayOption, 0, len(ordered))
	for _, row := range ordered {
		if row.count == 1 || row.mainCount == 1 {
			options = append(options, row.option)
		}
	}
	return options
}

func normalizedInplayMatchResult(values []apiFootballLiveOddValue) (inplayMarket, bool) {
	options := make([]inplayOption, 0, 3)
	seen := make(map[string]struct{}, 3)
	for _, value := range values {
		code, name := normalizedMatchWinner(string(value.Value))
		if code == "" {
			continue
		}
		if _, duplicate := seen[code]; duplicate {
			// Several prices for one outcome cannot be resolved safely.
			return inplayMarket{}, false
		}
		seen[code] = struct{}{}
		odds, _ := scaledSportsOdds(string(value.Odd))
		options = append(options, inplayOption{
			Code: code, Name: name, OddsScaled: odds, Suspended: value.Suspended,
		})
	}
	if len(options) != 3 {
		return inplayMarket{}, false
	}
	order := map[string]int{"HOME_WIN": 0, "DRAW": 1, "AWAY_WIN": 2}
	sorted := make([]inplayOption, 3)
	for _, option := range options {
		sorted[order[option.Code]] = option
	}
	return inplayMarket{
		Code: inplayMatchResultCode, Name: "滚球·全场胜平负",
		Rule: "regular_time_result", BetID: inplayBetFulltime, Options: sorted,
	}, true
}

func normalizedInplayTotal(values []apiFootballLiveOddValue) (inplayMarket, bool) {
	line := big.NewRat(5, 2)
	candidates := map[string][]apiFootballLiveOddValue{}
	for _, value := range values {
		handicap, ok := new(big.Rat).SetString(strings.TrimSpace(string(value.Handicap)))
		if !ok || handicap.Cmp(line) != 0 {
			continue
		}
		side := strings.ToLower(strings.TrimSpace(string(value.Value)))
		if side != "over" && side != "under" {
			continue
		}
		candidates[side] = append(candidates[side], value)
	}
	pick := func(side string) (apiFootballLiveOddValue, bool) {
		items := candidates[side]
		if len(items) == 1 {
			return items[0], true
		}
		var chosen []apiFootballLiveOddValue
		for _, item := range items {
			if item.Main != nil && *item.Main {
				chosen = append(chosen, item)
			}
		}
		if len(chosen) == 1 {
			return chosen[0], true
		}
		return apiFootballLiveOddValue{}, false
	}
	over, overOK := pick("over")
	under, underOK := pick("under")
	if !overOK || !underOK {
		return inplayMarket{}, false
	}
	overOdds, _ := scaledSportsOdds(string(over.Odd))
	underOdds, _ := scaledSportsOdds(string(under.Odd))
	return inplayMarket{
		Code: inplayTotalGoalsCode, Name: "滚球·全场大小 2.5",
		Rule: "regular_time_total_goals", BetID: inplayBetOverUnder,
		Options: []inplayOption{
			{Code: "OVER_2_5", Name: "大于 2.5", OddsScaled: overOdds, Suspended: over.Suspended},
			{Code: "UNDER_2_5", Name: "小于 2.5", OddsScaled: underOdds, Suspended: under.Suspended},
		},
	}, true
}
