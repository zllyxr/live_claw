package sports

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/wallet"
)

type Error struct {
	Code    int
	Message string
	Cause   error
	// Data is returned to the client with the error, for example the current
	// quotes when a confirmed price is no longer valid.
	Data any
}

func (e *Error) Error() string {
	if e.Cause == nil {
		return e.Message
	}
	return e.Message + ": " + e.Cause.Error()
}

func PublicError(err error) (int, string) {
	var sportsError *Error
	if errors.As(err, &sportsError) {
		return sportsError.Code, sportsError.Message
	}
	if errors.Is(err, wallet.ErrInsufficientFunds) {
		return 1012, "余额不足"
	}
	return 500, "体育服务暂不可用"
}

// PublicErrorData returns the client-visible payload attached to err, if any.
func PublicErrorData(err error) any {
	var sportsError *Error
	if errors.As(err, &sportsError) {
		return sportsError.Data
	}
	return nil
}

type Service struct {
	db     *sql.DB
	wallet *wallet.Service
	now    func() time.Time
	inplay InplayConfig
}

// InplayConfig switches in-play display and betting independently. Quotes
// older than StaleAfter are closed automatically.
type InplayConfig struct {
	Display    bool
	Betting    bool
	StaleAfter time.Duration
}

const (
	errCodeQuoteChanged   = 1013
	errCodeQuoteSuspended = 1014
)

type BetRequest struct {
	UserID        int64
	MatchID       string
	ClientTraceID string
	ItemsJSON     string
}

type betInput struct {
	OptionID     json.Number `json:"option_id"`
	Amount       json.Number `json:"amount"`
	QuoteVersion json.Number `json:"quote_version"`
}

type betOption struct {
	ID           int64
	MarketID     int64
	MarketCode   string
	OptionCode   string
	Phase        string
	Name         string
	OddsScaled   int64
	QuoteVersion int64
	Amount       int64
}

const (
	placeBetTraceLockWaitSeconds = 10
	placeBetCleanupTimeout       = 5 * time.Second
)

// Each named trace lock owns one dedicated sql.Conn while the hold and order
// are created. Limit those connections so unrelated database work always has
// pool capacity during a burst of bets.
var placeBetTraceLockSlots = make(chan struct{}, 16)

func New(db *sql.DB, walletService *wallet.Service) *Service {
	return &Service{
		db: db, wallet: walletService, now: time.Now,
		inplay: InplayConfig{StaleAfter: 90 * time.Second},
	}
}

func (s *Service) ConfigureInplay(config InplayConfig) {
	if config.StaleAfter < 10*time.Second {
		config.StaleAfter = 90 * time.Second
	}
	s.inplay = config
}

func (s *Service) Home(
	ctx context.Context,
	tab string,
	date string,
	competitionType string,
) (map[string]any, error) {
	tab = strings.ToLower(strings.TrimSpace(tab))
	if tab == "" {
		tab = "today"
	}
	selectedDate := strings.TrimSpace(date)
	if selectedDate == "" {
		selectedDate = s.now().Format("2006-01-02")
	}
	from, to := dayRange(selectedDate, s.now())
	statusFilter := ""
	switch tab {
	case "live":
		statusFilter = "live"
	case "tomorrow":
		from = from.Add(24 * time.Hour)
		to = to.Add(24 * time.Hour)
	case "upcoming":
		from = s.now()
		to = from.Add(7 * 24 * time.Hour)
	case "today":
	default:
		tab = "today"
	}
	query := `
		SELECT ` + matchColumns + `
		FROM sports_matches
		WHERE match_status NOT IN ('FT','CANCELLED')
		  AND EXISTS (
			  SELECT 1
			  FROM sports_markets visible_market
			  JOIN sports_market_options visible_option
			    ON visible_option.market_id=visible_market.id
			   AND visible_option.status IN (1,2)
			   AND visible_option.odds_scaled>1000000
			  WHERE visible_market.match_id=sports_matches.id
			    AND visible_market.status=1
		  )`
	args := make([]any, 0, 6)
	if statusFilter == "live" {
		query += " AND match_status IN ('1H','HT','2H','LIVE','OT')"
	} else {
		query += " AND kickoff_at>=? AND kickoff_at<?"
		args = append(args, from, to)
	}
	competitionType = strings.TrimSpace(competitionType)
	if competitionType != "" {
		query += " AND competition_type=?"
		args = append(args, competitionType)
	}
	query += `
		ORDER BY (match_status NOT IN ('1H','HT','2H','LIVE','OT')) ASC,
		         kickoff_at,id LIMIT 100`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.now()
	matches := make([]map[string]any, 0, 32)
	upcoming := make([]map[string]any, 0, 32)
	records := make(map[int64]matchRecord, 32)
	orderedIDs := make([]int64, 0, 32)
	competitionSet := make(map[string]struct{})
	for rows.Next() {
		match, scanErr := scanMatch(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		records[match.ID] = match
		orderedIDs = append(orderedIDs, match.ID)
		if match.CompetitionType != "" {
			competitionSet[match.CompetitionType] = struct{}{}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	marketPreviews, availability, err := s.marketPreviews(ctx, records, now)
	if err != nil {
		return nil, err
	}
	for _, matchID := range orderedIDs {
		match := records[matchID]
		formatted := s.formatMatch(match, now, availability[matchID])
		preview := marketPreviews[matchID]
		if preview == nil {
			preview = []map[string]any{}
		}
		formatted["markets"] = preview
		formatted["market_count"] = availability[matchID].count
		matches = append(matches, formatted)
		if !isLiveStatus(match.Status) {
			upcoming = append(upcoming, formatted)
		}
	}
	competitions := make([]map[string]any, 0, len(competitionSet))
	for key := range competitionSet {
		competitions = append(competitions, map[string]any{"key": key, "name": key})
	}
	return map[string]any{
		"selected_tab": tab, "selected_date": selectedDate,
		"selected_competition_type": competitionType,
		"updated_at":                now.Format("2006-01-02 15:04:05"),
		"server_time":               strconv.FormatInt(now.Unix(), 10),
		"timezone":                  "Asia/Shanghai", "timezone_offset": "28800",
		"tabs": []map[string]string{
			{"key": "today", "name": "今日"},
			{"key": "live", "name": "滚球"},
			{"key": "tomorrow", "name": "明日"},
			{"key": "upcoming", "name": "近期"},
		},
		"matches": matches, "upcoming": upcoming, "competitions": competitions,
		"inplay_enabled":  boolNumber(s.inplay.Display),
		"refresh_seconds": strconv.Itoa(s.refreshSeconds(tab)),
		"top_leagues":     homeLeagues(orderedIDs, records), "quick_stats": []any{}, "analysis": []any{},
		"matches_title": "体育赛事", "quick_stats_title": "赛事数据",
	}, nil
}

type homeLeague struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Area  string `json:"area,omitempty"`
	Count int    `json:"count"`
}

func homeLeagues(matchIDs []int64, records map[int64]matchRecord) []homeLeague {
	leagues := make([]homeLeague, 0)
	indices := make(map[string]int)
	for _, id := range matchIDs {
		match := records[id]
		name := strings.TrimSpace(match.Competition)
		area := strings.TrimSpace(match.CompetitionType)
		if name == "" {
			name = area
		}
		if name == "" {
			continue
		}
		key := url.PathEscape(area) + "/" + url.PathEscape(name)
		if index, ok := indices[key]; ok {
			leagues[index].Count++
			continue
		}
		indices[key] = len(leagues)
		leagues = append(leagues, homeLeague{Key: key, Name: name, Area: area, Count: 1})
	}
	return leagues
}

func (s *Service) MatchDetail(ctx context.Context, rawMatchID string) (map[string]any, error) {
	match, err := s.match(ctx, rawMatchID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &Error{Code: 1003, Message: "赛事不存在"}
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	markets, availability, err := s.markets(ctx, match, now)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"match": s.formatMatch(match, now, availability), "markets": markets,
		"server_time": strconv.FormatInt(now.Unix(), 10),
		"timezone":    "Asia/Shanghai", "timezone_offset": "28800",
	}, nil
}

func (s *Service) MatchMarkets(
	ctx context.Context,
	rawMatchID string,
	userID int64,
) (map[string]any, error) {
	match, err := s.match(ctx, rawMatchID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &Error{Code: 1003, Message: "赛事不存在"}
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	markets, availability, err := s.markets(ctx, match, now)
	if err != nil {
		return nil, err
	}
	balance, err := s.wallet.Balance(ctx, userID)
	if userID < 1 {
		balance.Available = 0
		err = nil
	}
	if err != nil {
		return nil, err
	}
	formatted := s.formatMatch(match, now, availability)
	if s.liveView(match) {
		return map[string]any{
			"match": formatted, "markets": markets,
			"phase":       "live",
			"bet_enabled": formatted["bet_open"], "bet_open": formatted["bet_open"],
			"bet_status_text": formatted["bet_status_text"],
			"inplay_state":    formatted["inplay_state"],
			"quote_time":      nullableUnix(match.LiveReceivedAt),
			"refresh_seconds": strconv.Itoa(s.refreshSeconds("live")),
			"coin":            strconv.FormatInt(balance.Available, 10),
			"server_time":     strconv.FormatInt(now.Unix(), 10),
			"timezone":        "Asia/Shanghai", "timezone_offset": "28800",
		}, nil
	}
	betOpen := match.BetStatus == 1 && match.BetCloseAt.After(now) && !isFinishedStatus(match.Status)
	betStatusText := "盘口关闭"
	if betOpen {
		betStatusText = "可投注"
	}
	return map[string]any{
		"match": formatted, "markets": markets,
		"phase":       "prematch",
		"bet_enabled": boolNumber(betOpen), "bet_open": boolNumber(betOpen),
		"bet_status_text": betStatusText,
		"close_countdown": strconv.FormatInt(max64(match.BetCloseAt.Unix()-now.Unix(), 0), 10),
		"refresh_seconds": strconv.Itoa(s.refreshSeconds("today")),
		"coin":            strconv.FormatInt(balance.Available, 10),
		"server_time":     strconv.FormatInt(now.Unix(), 10),
		"timezone":        "Asia/Shanghai", "timezone_offset": "28800",
	}, nil
}

func (s *Service) PlaceBet(ctx context.Context, request BetRequest) (map[string]any, error) {
	request.ClientTraceID = strings.TrimSpace(request.ClientTraceID)
	if request.UserID < 1 || request.ClientTraceID == "" || len(request.ClientTraceID) > 100 {
		return nil, &Error{Code: 1001, Message: "客户端订单号无效"}
	}
	if existing, err := s.orderByTrace(ctx, request.UserID, request.ClientTraceID); err == nil {
		return existing, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	inputs, err := decodeInputs(request.ItemsJSON)
	if err != nil || len(inputs) < 1 || len(inputs) > 20 {
		return nil, &Error{Code: 1002, Message: "下注内容错误"}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	match, err := matchForShare(ctx, tx, request.MatchID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &Error{Code: 1003, Message: "赛事不存在或已下架"}
	}
	if err != nil {
		return nil, err
	}
	live := match.Status != "NS"
	if live {
		if err = s.liveBetGate(match, s.now()); err != nil {
			return nil, err
		}
	} else if match.BetStatus != 1 || !match.BetCloseAt.After(s.now()) || isFinishedStatus(match.Status) {
		return nil, &Error{Code: 1005, Message: "本场已封盘"}
	}
	wantPhase := "prematch"
	if live {
		wantPhase = "live"
	}
	options := make([]betOption, 0, len(inputs))
	seen := make(map[int64]struct{}, len(inputs))
	changed := make([]map[string]any, 0, len(inputs))
	suspended := false
	var totalBet int64
	for _, input := range inputs {
		optionID, optionErr := input.OptionID.Int64()
		amount, amountErr := input.Amount.Int64()
		if optionErr != nil || amountErr != nil || optionID < 1 || amount < 1 {
			return nil, &Error{Code: 1006, Message: "下注项错误"}
		}
		var confirmedVersion int64
		if strings.TrimSpace(input.QuoteVersion.String()) != "" {
			confirmedVersion, err = input.QuoteVersion.Int64()
			if err != nil || confirmedVersion < 0 {
				return nil, &Error{Code: 1006, Message: "下注项错误"}
			}
		}
		if _, exists := seen[optionID]; exists {
			return nil, &Error{Code: 1006, Message: "下注项重复"}
		}
		seen[optionID] = struct{}{}
		if totalBet > match.MaxBet-amount {
			return nil, &Error{Code: 1010, Message: "下注金额超过单次限制"}
		}
		var option betOption
		var optionStatus int
		err = tx.QueryRowContext(ctx, `
			SELECT opt.id,market.id,market.market_code,opt.option_code,market.phase,opt.name,
			       opt.odds_scaled,opt.quote_version,opt.status
			FROM sports_market_options opt
			JOIN sports_markets market ON market.id=opt.market_id AND market.status=1
			WHERE opt.id=? AND opt.status IN (1,2) AND market.match_id=?
			  AND (market.phase<>'live' OR opt.odds_scaled>1000000)`,
			optionID, match.ID,
		).Scan(
			&option.ID, &option.MarketID, &option.MarketCode, &option.OptionCode, &option.Phase, &option.Name,
			&option.OddsScaled, &option.QuoteVersion, &optionStatus,
		)
		if errors.Is(err, sql.ErrNoRows) || err == nil && option.Phase != wantPhase {
			return nil, &Error{Code: 1007, Message: "盘口选项不存在"}
		}
		if err != nil {
			return nil, err
		}
		if live && !InplayOutcomePossible(option.MarketCode, option.OptionCode, match.HomeScore, match.AwayScore) {
			optionStatus = 2
		}
		if optionStatus != 1 {
			if !live {
				return nil, &Error{Code: 1007, Message: "盘口选项不存在"}
			}
			suspended = true
		}
		// An in-play price is only accepted for the exact quote the user
		// confirmed. Clients that do not send a version (older builds) can
		// never be filled at a price they have not seen.
		if (live && confirmedVersion != option.QuoteVersion) ||
			(!live && confirmedVersion > 0 && confirmedVersion != option.QuoteVersion) {
			changed = append(changed, quoteSnapshot(option, optionStatus))
		}
		option.Amount = amount
		totalBet += amount
		options = append(options, option)
	}
	if suspended {
		return nil, &Error{
			Code: errCodeQuoteSuspended, Message: "盘口暂停，请稍后重试",
			Data: map[string]any{"options": changed},
		}
	}
	if len(changed) > 0 {
		return nil, &Error{
			Code: errCodeQuoteChanged, Message: "赔率已变化，请确认新赔率",
			Data: map[string]any{"options": changed},
		}
	}
	if totalBet < match.MinBet {
		return nil, &Error{Code: 1009, Message: "下注金额低于最低限制"}
	}
	if totalBet > match.MaxBet {
		return nil, &Error{Code: 1010, Message: "下注金额超过单次限制"}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}

	unlockTrace, err := s.lockBetTrace(ctx, request.UserID, request.ClientTraceID)
	if err != nil {
		return nil, err
	}
	defer unlockTrace()
	// The first lookup is only a fast path. Recheck after taking the
	// distributed lock because another process may have completed this trace
	// while the catalog snapshot above was being validated.
	if existing, lookupErr := s.orderByTrace(
		ctx, request.UserID, request.ClientTraceID,
	); lookupErr == nil {
		return existing, nil
	} else if !errors.Is(lookupErr, sql.ErrNoRows) {
		return nil, lookupErr
	}
	orderNo, err := idgen.New()
	if err != nil {
		return nil, err
	}
	hold, err := s.wallet.PlaceHold(ctx, wallet.HoldRequest{
		UserID: request.UserID, Amount: totalBet,
		BusinessType: "sports_bet", BusinessID: request.ClientTraceID,
		ExpiresAt: match.KickoffAt.Add(7 * 24 * time.Hour), Description: "体育投注冻结",
		Metadata: map[string]any{
			"match_id": match.ID, "public_match_id": match.PublicID,
			"client_trace_id": request.ClientTraceID,
		},
		GameCode: "sports", RoundNo: match.PublicID,
	})
	if err != nil {
		return nil, err
	}
	if hold.UserID != request.UserID ||
		hold.BusinessType != "sports_bet" ||
		hold.BusinessID != request.ClientTraceID ||
		hold.Amount != totalBet ||
		hold.Status != 0 {
		// PlaceHold is idempotent and can return an older released/committed
		// hold. Such a hold no longer backs frozen funds and must never be
		// attached to a new bet order.
		return nil, &Error{Code: 1001, Message: "客户端订单号已失效，请更换后重试"}
	}
	failAfterHold := func(failure error) (map[string]any, error) {
		existing, cleanupErr := s.recoverOrderOrReleaseHold(ctx, request, hold)
		if existing != nil {
			return existing, nil
		}
		if cleanupErr != nil {
			return nil, errors.Join(failure, fmt.Errorf("recover sports bet hold: %w", cleanupErr))
		}
		return nil, failure
	}
	insertTx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return failAfterHold(err)
	}
	defer insertTx.Rollback() //nolint:errcheck
	// Keep the catalog rows stable until the order commits. The API only reads them.
	current, err := scanMatch(insertTx.QueryRowContext(ctx, `
		SELECT `+matchColumns+`
		FROM sports_matches WHERE id=? FOR SHARE`,
		match.ID,
	))
	if err != nil {
		_ = insertTx.Rollback()
		return failAfterHold(err)
	}
	currentMinBet, currentMaxBet := current.MinBet, current.MaxBet
	if live {
		if current.Status == "NS" {
			_ = insertTx.Rollback()
			return failAfterHold(&Error{Code: 1005, Message: "本场已封盘"})
		}
		if gateErr := s.liveBetGate(current, s.now()); gateErr != nil {
			_ = insertTx.Rollback()
			return failAfterHold(gateErr)
		}
	} else if current.BetStatus != 1 || current.SettleStatus != 0 || current.Status != "NS" ||
		!current.BetCloseAt.After(s.now()) || isFinishedStatus(current.Status) {
		_ = insertTx.Rollback()
		return failAfterHold(&Error{Code: 1005, Message: "本场已封盘"})
	}
	if totalBet < currentMinBet {
		_ = insertTx.Rollback()
		return failAfterHold(&Error{Code: 1009, Message: "下注金额低于最低限制"})
	}
	if totalBet > currentMaxBet {
		_ = insertTx.Rollback()
		return failAfterHold(&Error{Code: 1010, Message: "下注金额超过单次限制"})
	}
	changed = changed[:0]
	suspended = false
	for _, option := range options {
		var marketStatus, optionStatus int
		var currentOdds, currentVersion int64
		var currentPhase string
		if err = insertTx.QueryRowContext(ctx, `
			SELECT market.status,market.phase,market_option.status,
			       market_option.odds_scaled,market_option.quote_version
			FROM sports_market_options market_option
			JOIN sports_markets market ON market.id=market_option.market_id
			WHERE market_option.id=? AND market.id=? AND market.match_id=?
			FOR SHARE`,
			option.ID, option.MarketID, match.ID,
		).Scan(&marketStatus, &currentPhase, &optionStatus, &currentOdds, &currentVersion); err != nil {
			_ = insertTx.Rollback()
			if errors.Is(err, sql.ErrNoRows) {
				return failAfterHold(&Error{Code: 1007, Message: "盘口选项已失效"})
			}
			return failAfterHold(err)
		}
		if marketStatus != 1 || currentPhase != option.Phase || optionStatus == 0 || (live && currentOdds <= 1_000_000) {
			_ = insertTx.Rollback()
			return failAfterHold(&Error{Code: 1007, Message: "盘口已变化，请重新下注"})
		}
		if !live && (optionStatus != 1 || currentOdds != option.OddsScaled) {
			_ = insertTx.Rollback()
			return failAfterHold(&Error{Code: 1007, Message: "盘口已变化，请重新下注"})
		}
		if live {
			latest := option
			latest.OddsScaled, latest.QuoteVersion = currentOdds, currentVersion
			if !InplayOutcomePossible(option.MarketCode, option.OptionCode, current.HomeScore, current.AwayScore) {
				optionStatus = 2
			}
			if optionStatus != 1 {
				suspended = true
				changed = append(changed, quoteSnapshot(latest, optionStatus))
			} else if currentVersion != option.QuoteVersion || currentOdds != option.OddsScaled {
				changed = append(changed, quoteSnapshot(latest, optionStatus))
			}
		}
	}
	if suspended {
		_ = insertTx.Rollback()
		return failAfterHold(&Error{
			Code: errCodeQuoteSuspended, Message: "盘口暂停，请稍后重试",
			Data: map[string]any{"options": changed},
		})
	}
	if len(changed) > 0 {
		_ = insertTx.Rollback()
		return failAfterHold(&Error{
			Code: errCodeQuoteChanged, Message: "赔率已变化，请确认新赔率",
			Data: map[string]any{"options": changed},
		})
	}
	matchScore := ""
	var matchElapsed any
	if live {
		matchScore = strconv.Itoa(current.HomeScore) + ":" + strconv.Itoa(current.AwayScore)
		if current.LiveElapsed.Valid {
			matchElapsed = current.LiveElapsed.Int64
		}
	}
	result, err := insertTx.ExecContext(ctx, `
		INSERT INTO sports_bet_orders
			(order_no,user_id,match_id,hold_no,total_bet,status,client_trace_id)
		VALUES(?,?,?,?,?,0,?)`,
		orderNo, request.UserID, match.ID, hold.HoldNo, totalBet, request.ClientTraceID,
	)
	if err != nil {
		var mysqlErr *mysqlDriver.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			_ = insertTx.Rollback()
			return failAfterHold(err)
		}
		_ = insertTx.Rollback()
		return failAfterHold(err)
	}
	orderID, _ := result.LastInsertId()
	for _, option := range options {
		if _, err = insertTx.ExecContext(ctx, `
			INSERT INTO sports_bet_items
				(order_id,market_id,option_id,phase,bet_amount,odds_scaled,quote_version,
				 match_score,match_elapsed,payout_amount,result)
			VALUES(?,?,?,?,?,?,?,?,?,0,0)`,
			orderID, option.MarketID, option.ID, option.Phase, option.Amount,
			option.OddsScaled, option.QuoteVersion, matchScore, matchElapsed,
		); err != nil {
			_ = insertTx.Rollback()
			return failAfterHold(err)
		}
	}
	if err = insertTx.Commit(); err != nil {
		_ = insertTx.Rollback()
		return failAfterHold(err)
	}
	return s.orderByID(ctx, orderID)
}

func (s *Service) lockBetTrace(
	ctx context.Context,
	userID int64,
	traceID string,
) (func(), error) {
	select {
	case placeBetTraceLockSlots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	releaseSlot := true
	defer func() {
		if releaseSlot {
			<-placeBetTraceLockSlots
		}
	}()

	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	lockName := placeBetTraceLockName(userID, traceID)
	var acquired sql.NullInt64
	if err = conn.QueryRowContext(
		ctx,
		"SELECT GET_LOCK(?,?)",
		lockName,
		placeBetTraceLockWaitSeconds,
	).Scan(&acquired); err != nil {
		discardSQLConn(conn)
		_ = conn.Close()
		return nil, err
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		_ = conn.Close()
		return nil, &Error{Code: 1001, Message: "订单正在处理中，请稍后重试"}
	}
	releaseSlot = false
	return func() {
		defer func() {
			_ = conn.Close()
			<-placeBetTraceLockSlots
		}()
		releaseCtx, cancel := context.WithTimeout(context.Background(), placeBetCleanupTimeout)
		defer cancel()
		var released sql.NullInt64
		releaseErr := conn.QueryRowContext(
			releaseCtx,
			"SELECT RELEASE_LOCK(?)",
			lockName,
		).Scan(&released)
		if releaseErr != nil || !released.Valid || released.Int64 != 1 {
			// Never return a physical connection with an unresolved named lock
			// to database/sql where an unrelated request could inherit it.
			discardSQLConn(conn)
		}
	}, nil
}

func placeBetTraceLockName(userID int64, traceID string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(userID, 10) + "\x00" + traceID))
	return fmt.Sprintf("sports-bet:%x", sum[:24])
}

func discardSQLConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error {
		return driver.ErrBadConn
	})
}

func (s *Service) recoverOrderOrReleaseHold(
	ctx context.Context,
	request BetRequest,
	hold wallet.Hold,
) (map[string]any, error) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), placeBetCleanupTimeout)
	defer cancel()

	existing, err := s.orderByTrace(cleanupCtx, request.UserID, request.ClientTraceID)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		// If order persistence is uncertain, retain the frozen funds. Releasing
		// could refund a committed bet.
		return nil, err
	}

	var orderID, linkedUserID int64
	var linkedTraceID string
	err = s.db.QueryRowContext(cleanupCtx, `
		SELECT id,user_id,client_trace_id
		FROM sports_bet_orders WHERE hold_no=?`,
		hold.HoldNo,
	).Scan(&orderID, &linkedUserID, &linkedTraceID)
	if err == nil {
		if linkedUserID != request.UserID || linkedTraceID != request.ClientTraceID {
			return nil, wallet.ErrIdempotencyReuse
		}
		return s.orderByID(cleanupCtx, orderID)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	_, err = s.wallet.ReleaseHold(
		cleanupCtx,
		hold.HoldNo,
		"体育投注订单创建失败退回",
		map[string]any{"client_trace_id": request.ClientTraceID},
	)
	if err == nil {
		return nil, nil
	}
	// An uncertain commit may have become visible while cleanup was running.
	// Prefer recovering the accepted order over reporting a false failure.
	if existing, lookupErr := s.orderByTrace(
		cleanupCtx, request.UserID, request.ClientTraceID,
	); lookupErr == nil {
		return existing, nil
	}
	return nil, err
}

func (s *Service) Orders(
	ctx context.Context,
	userID int64,
	rawMatchID string,
	page int,
) (map[string]any, error) {
	if userID < 1 {
		return nil, &Error{Code: 700, Message: "登录已失效"}
	}
	if page < 1 {
		page = 1
	}
	where := " WHERE user_id=?"
	args := []any{userID}
	if id := strings.TrimSpace(rawMatchID); id != "" {
		if numericID, err := strconv.ParseInt(id, 10, 64); err == nil && numericID > 0 {
			where += " AND match_id=?"
			args = append(args, numericID)
		} else {
			where += " AND match_id=(SELECT id FROM sports_matches WHERE public_match_id=?)"
			args = append(args, id)
		}
	}
	query := "SELECT id FROM sports_bet_orders" + where + " ORDER BY id DESC LIMIT 20 OFFSET ?"
	rows, err := s.db.QueryContext(ctx, query, append(args, (page-1)*20)...)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, 20)
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err = rows.Close(); err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		item, itemErr := s.orderByID(ctx, id)
		if itemErr != nil {
			return nil, itemErr
		}
		items = append(items, item)
	}
	summaryQuery := `
		SELECT COUNT(*),COALESCE(SUM(total_bet),0),COALESCE(SUM(total_payout),0),
		       COALESCE(SUM(CASE WHEN status IN (1,2)
		           THEN CAST(total_payout AS DECIMAL(20,0)) - CAST(total_bet AS DECIMAL(20,0))
		           ELSE 0 END),0)
		FROM sports_bet_orders` + where
	var count int64
	var totalBet, totalPayout, profitLoss string
	if err = s.db.QueryRowContext(ctx, summaryQuery, args...).Scan(
		&count, &totalBet, &totalPayout, &profitLoss,
	); err != nil {
		return nil, err
	}
	return map[string]any{
		"list": items, "items": items, "orders": items, "page": strconv.Itoa(page),
		"total_count":  strconv.FormatInt(count, 10),
		"total_bet":    totalBet,
		"total_payout": totalPayout,
		"profit_loss":  profitLoss,
		"net_amount":   profitLoss,
	}, nil
}

type matchRecord struct {
	ID              int64
	PublicID        string
	Competition     string
	CompetitionType string
	HomeName        string
	AwayName        string
	HomeLogo        string
	AwayLogo        string
	KickoffAt       time.Time
	BetCloseAt      time.Time
	HomeScore       int
	AwayScore       int
	Status          string
	BetStatus       int
	MinBet          int64
	MaxBet          int64
	SettleStatus    int
	LivePeriod      string
	LiveElapsed     sql.NullInt64
	LiveFeedState   int
	LiveReceivedAt  sql.NullTime
	LiveQuoteAt     sql.NullTime
}

const matchColumns = `id,public_match_id,competition,competition_type,home_name,away_name,
	home_logo_url,away_logo_url,kickoff_at,bet_close_at,
	home_score,away_score,match_status,bet_status,min_bet,max_bet,settle_status,
	live_period,live_elapsed,live_feed_state,live_quote_received_at,live_quote_updated_at`

type scanner interface {
	Scan(...any) error
}

func scanMatch(row scanner) (matchRecord, error) {
	var result matchRecord
	err := row.Scan(
		&result.ID, &result.PublicID, &result.Competition, &result.CompetitionType,
		&result.HomeName, &result.AwayName, &result.HomeLogo, &result.AwayLogo,
		&result.KickoffAt, &result.BetCloseAt, &result.HomeScore, &result.AwayScore,
		&result.Status, &result.BetStatus, &result.MinBet, &result.MaxBet, &result.SettleStatus,
		&result.LivePeriod, &result.LiveElapsed, &result.LiveFeedState, &result.LiveReceivedAt, &result.LiveQuoteAt,
	)
	return result, err
}

func (s *Service) match(ctx context.Context, rawMatchID string) (matchRecord, error) {
	rawMatchID = strings.TrimSpace(rawMatchID)
	query := `
		SELECT ` + matchColumns + `
		FROM sports_matches WHERE EXISTS (
			SELECT 1
			FROM sports_markets visible_market
			JOIN sports_market_options visible_option
			  ON visible_option.market_id=visible_market.id
			 AND visible_option.status IN (1,2)
			 AND visible_option.odds_scaled>1000000
			WHERE visible_market.match_id=sports_matches.id
			  AND visible_market.status=1
		) AND `
	if numericID, err := strconv.ParseInt(rawMatchID, 10, 64); err == nil && numericID > 0 {
		return scanMatch(s.db.QueryRowContext(ctx, query+"id=?", numericID))
	}
	return scanMatch(s.db.QueryRowContext(ctx, query+"public_match_id=?", rawMatchID))
}

func matchForShare(ctx context.Context, tx *sql.Tx, rawMatchID string) (matchRecord, error) {
	rawMatchID = strings.TrimSpace(rawMatchID)
	query := `SELECT ` + matchColumns + ` FROM sports_matches WHERE `
	if numericID, err := strconv.ParseInt(rawMatchID, 10, 64); err == nil && numericID > 0 {
		return scanMatch(tx.QueryRowContext(ctx, query+"id=? FOR SHARE", numericID))
	}
	return scanMatch(tx.QueryRowContext(ctx, query+"public_match_id=? FOR SHARE", rawMatchID))
}

// liveView reports whether a match is shown with its in-play markets. Started
// matches keep showing their closed pre-match markets while in-play display
// is switched off.
func (s *Service) liveView(match matchRecord) bool {
	return s.inplay.Display && match.Status != "NS"
}

// InplayOutcomePossible rejects resolved selections even if the score feed
// advances between the latest price snapshot and order confirmation.
func InplayOutcomePossible(market, option string, home, away int) bool {
	switch market {
	case "LIVE_BOTH_TEAMS_SCORE":
		return home == 0 || away == 0
	case "LIVE_CORRECT_SCORE":
		score, ok := strings.CutPrefix(option, "CS_")
		if !ok {
			return false
		}
		h, a, ok := strings.Cut(score, "_")
		if !ok {
			return false
		}
		wantHome, homeErr := strconv.Atoi(h)
		wantAway, awayErr := strconv.Atoi(a)
		return homeErr == nil && awayErr == nil && wantHome >= home && wantAway >= away
	default:
		return true
	}
}

type marketAvailability struct {
	count           int
	hasActiveOption bool
}

func (s *Service) markets(
	ctx context.Context,
	match matchRecord,
	now time.Time,
) ([]map[string]any, marketAvailability, error) {
	var availability marketAvailability
	phase := "prematch"
	state := ""
	if s.liveView(match) {
		phase = "live"
		state = s.inplayState(match, now)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT market.id,market.market_code,market.name,market.settlement_rule,
		       opt.id,opt.option_code,opt.name,opt.odds_scaled,opt.quote_version,opt.status
		FROM sports_markets market
		JOIN sports_market_options opt ON opt.market_id=market.id AND opt.status IN (1,2)
		WHERE market.match_id=? AND market.status=1 AND market.phase=? AND (market.phase<>'live' OR opt.odds_scaled>1000000)
		ORDER BY market.sort_order DESC,market.id,opt.id`,
		match.ID, phase,
	)
	if err != nil {
		return nil, availability, err
	}
	defer rows.Close()
	items := make([]map[string]any, 0, 8)
	indexes := make(map[int64]int)
	for rows.Next() {
		var marketID, optionID, oddsScaled, quoteVersion int64
		var optionStatus int
		var marketCode, marketName, rule, optionCode, optionName string
		if err = rows.Scan(
			&marketID, &marketCode, &marketName, &rule,
			&optionID, &optionCode, &optionName, &oddsScaled, &quoteVersion, &optionStatus,
		); err != nil {
			return nil, availability, err
		}
		if phase == "prematch" && optionStatus != 1 {
			continue
		}
		if phase == "live" && !InplayOutcomePossible(marketCode, optionCode, match.HomeScore, match.AwayScore) {
			optionStatus = 2
		}
		availability.hasActiveOption = availability.hasActiveOption || optionStatus == 1
		index, exists := indexes[marketID]
		if !exists {
			index = len(items)
			indexes[marketID] = index
			items = append(items, map[string]any{
				"id": strconv.FormatInt(marketID, 10), "market_code": marketCode,
				"market_name": marketName, "market_rule": rule, "phase": phase,
				"options": []map[string]any{},
			})
		}
		options := items[index]["options"].([]map[string]any)
		items[index]["options"] = append(options, formatOption(
			optionID, optionCode, optionName, oddsScaled, quoteVersion,
			phase == "live" && (optionStatus != 1 || state != inplayOpen),
		))
	}
	availability.count = len(items)
	return items, availability, rows.Err()
}

func formatOption(
	id int64,
	code string,
	name string,
	oddsScaled int64,
	quoteVersion int64,
	suspended bool,
) map[string]any {
	odds := ""
	if oddsScaled > 1_000_000 {
		odds = formatOdds(oddsScaled)
	}
	return map[string]any{
		"id": strconv.FormatInt(id, 10), "option_code": code,
		"option_name": name, "odds": odds, "odds_scaled": oddsScaled,
		"quote_version": strconv.FormatInt(quoteVersion, 10),
		"suspended":     boolNumber(suspended),
	}
}

func quoteSnapshot(option betOption, status int) map[string]any {
	snapshot := formatOption(
		option.ID, "", option.Name, option.OddsScaled, option.QuoteVersion, status != 1,
	)
	snapshot["market_id"] = strconv.FormatInt(option.MarketID, 10)
	snapshot["market_code"] = option.MarketCode
	delete(snapshot, "option_code")
	return snapshot
}

func (s *Service) marketPreviews(
	ctx context.Context,
	records map[int64]matchRecord,
	now time.Time,
) (map[int64][]map[string]any, map[int64]marketAvailability, error) {
	previews := make(map[int64][]map[string]any, len(records))
	availability := make(map[int64]marketAvailability, len(records))
	if len(records) == 0 {
		return previews, availability, nil
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(records)), ",")
	args := make([]any, 0, len(records))
	for matchID := range records {
		args = append(args, matchID)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT market.match_id,market.phase,market.id,market.market_code,market.name,
		       market.settlement_rule,option_item.id,option_item.option_code,option_item.name,
		       option_item.odds_scaled,option_item.quote_version,option_item.status
		FROM sports_markets market
		JOIN sports_market_options option_item
		  ON option_item.market_id=market.id AND option_item.status IN (1,2)
		WHERE market.status=1 AND (market.phase<>'live' OR option_item.odds_scaled>1000000) AND market.match_id IN (`+placeholders+`)
		ORDER BY market.match_id,
		         (market.market_code IN ('MATCH_RESULT','LIVE_MATCH_RESULT')) DESC,
		         market.sort_order DESC,market.id,option_item.id`,
		args...,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	selectedMarket := make(map[int64]int64, len(records))
	countedMarkets := make(map[int64]struct{}, len(records)*4)
	for rows.Next() {
		var matchID, marketID, optionID, oddsScaled, quoteVersion int64
		var optionStatus int
		var phase, marketCode, marketName, rule, optionCode, optionName string
		if err = rows.Scan(
			&matchID, &phase, &marketID, &marketCode, &marketName, &rule,
			&optionID, &optionCode, &optionName, &oddsScaled, &quoteVersion, &optionStatus,
		); err != nil {
			return nil, nil, err
		}
		match := records[matchID]
		wantPhase, state := "prematch", ""
		if s.liveView(match) {
			wantPhase, state = "live", s.inplayState(match, now)
		}
		if phase != wantPhase || (phase == "prematch" && optionStatus != 1) {
			continue
		}
		if phase == "live" && !InplayOutcomePossible(marketCode, optionCode, match.HomeScore, match.AwayScore) {
			optionStatus = 2
		}
		summary := availability[matchID]
		summary.hasActiveOption = summary.hasActiveOption || optionStatus == 1
		if _, counted := countedMarkets[marketID]; !counted {
			countedMarkets[marketID] = struct{}{}
			summary.count++
		}
		availability[matchID] = summary
		if existing, ok := selectedMarket[matchID]; ok && existing != marketID {
			continue
		}
		if _, ok := selectedMarket[matchID]; !ok {
			selectedMarket[matchID] = marketID
			previews[matchID] = []map[string]any{{
				"id": strconv.FormatInt(marketID, 10), "market_code": marketCode,
				"market_name": marketName, "market_rule": rule, "phase": phase,
				"options": []map[string]any{},
			}}
		}
		market := previews[matchID][0]
		options := market["options"].([]map[string]any)
		if len(options) >= 3 {
			continue
		}
		market["options"] = append(options, formatOption(
			optionID, optionCode, optionName, oddsScaled, quoteVersion,
			phase == "live" && (optionStatus != 1 || state != inplayOpen),
		))
	}
	return previews, availability, rows.Err()
}

func (s *Service) orderByTrace(ctx context.Context, userID int64, traceID string) (map[string]any, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id FROM sports_bet_orders WHERE user_id=? AND client_trace_id=?`,
		userID, traceID,
	).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.orderByID(ctx, id)
}

func (s *Service) orderByID(ctx context.Context, orderID int64) (map[string]any, error) {
	var id, userID, matchID, totalBet, totalPayout int64
	var orderNo, traceID, publicMatchID, homeName, awayName string
	var status int
	var settledAt sql.NullTime
	var createdAt time.Time
	err := s.db.QueryRowContext(ctx, `
		SELECT order_row.id,order_row.order_no,order_row.client_trace_id,order_row.user_id,
		       order_row.match_id,match_row.public_match_id,match_row.home_name,match_row.away_name,
		       order_row.total_bet,order_row.total_payout,order_row.status,
		       order_row.settled_at,order_row.created_at
		FROM sports_bet_orders order_row
		JOIN sports_matches match_row ON match_row.id=order_row.match_id
		WHERE order_row.id=?`,
		orderID,
	).Scan(
		&id, &orderNo, &traceID, &userID, &matchID, &publicMatchID, &homeName, &awayName,
		&totalBet, &totalPayout, &status, &settledAt, &createdAt,
	)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT item.id,item.market_id,market.market_code,market.name,item.option_id,opt.name,
		       item.odds_scaled,item.bet_amount,item.payout_amount,item.result,
		       item.phase,item.match_score,item.match_elapsed
		FROM sports_bet_items item
		JOIN sports_markets market ON market.id=item.market_id
		JOIN sports_market_options opt ON opt.id=item.option_id
		WHERE item.order_id=? ORDER BY item.id`,
		orderID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]map[string]any, 0, 4)
	firstBetName := ""
	firstOdds := ""
	firstPhase := "prematch"
	for rows.Next() {
		var itemID, marketID, optionID, oddsScaled, amount, payout int64
		var marketCode, marketName, optionName, phase, matchScore string
		var matchElapsed sql.NullInt64
		var result int
		if err = rows.Scan(
			&itemID, &marketID, &marketCode, &marketName, &optionID, &optionName,
			&oddsScaled, &amount, &payout, &result, &phase, &matchScore, &matchElapsed,
		); err != nil {
			return nil, err
		}
		if firstBetName == "" {
			firstBetName = optionName
			firstOdds = formatOdds(oddsScaled)
			firstPhase = phase
			if phase == "live" {
				firstBetName = marketName + " " + optionName
			}
		}
		elapsedText := ""
		if matchElapsed.Valid {
			elapsedText = strconv.FormatInt(matchElapsed.Int64, 10)
		}
		items = append(items, map[string]any{
			"id":        strconv.FormatInt(itemID, 10),
			"market_id": strconv.FormatInt(marketID, 10), "market_code": marketCode,
			"market_name": marketName,
			"option_id":   strconv.FormatInt(optionID, 10), "option_name": optionName,
			"odds": formatOdds(oddsScaled), "bet_amount": strconv.FormatInt(amount, 10),
			"payout_amount": strconv.FormatInt(payout, 10), "result": strconv.Itoa(result),
			"phase": phase, "bet_score": matchScore, "bet_minute": elapsedText,
		})
	}
	netAmount := int64(0)
	if status == 1 || status == 2 {
		netAmount = totalPayout - totalBet
	}
	return map[string]any{
		"id": strconv.FormatInt(id, 10), "orderid": strconv.FormatInt(id, 10),
		"order_no": orderNo, "client_trace_id": traceID, "uid": strconv.FormatInt(userID, 10),
		"match_id": strconv.FormatInt(matchID, 10), "public_match_id": publicMatchID,
		"match_name": homeName + " VS " + awayName,
		"home_name":  homeName, "away_name": awayName,
		"bet_name": firstBetName, "odds": firstOdds, "phase": firstPhase,
		"money": strconv.FormatInt(totalBet, 10), "bet_money": strconv.FormatInt(totalBet, 10),
		"win_money":    strconv.FormatInt(totalPayout, 10),
		"total_bet":    strconv.FormatInt(totalBet, 10),
		"total_payout": strconv.FormatInt(totalPayout, 10),
		"net_amount":   strconv.FormatInt(netAmount, 10),
		"status":       strconv.Itoa(status), "status_text": orderStatusText(status),
		"addtime":     strconv.FormatInt(createdAt.Unix(), 10),
		"settle_time": nullableUnix(settledAt), "items": items,
	}, rows.Err()
}

func (s *Service) formatMatch(match matchRecord, now time.Time, markets marketAvailability) map[string]any {
	formatted := formatMatch(match, now)
	if match.LivePeriod != "" && match.Status != "NS" {
		formatted["live_period"] = match.LivePeriod
		if text := periodText(match.LivePeriod); text != "" && isLiveStatus(match.Status) {
			formatted["status_text"] = text
		}
	}
	if match.LiveElapsed.Valid && isLiveStatus(match.Status) {
		formatted["live_minute"] = strconv.FormatInt(match.LiveElapsed.Int64, 10)
	}
	if s.liveView(match) {
		state := s.inplayMarketState(match, now, markets)
		formatted["bet_open"] = boolNumber(state == inplayOpen)
		formatted["inplay_state"] = state
		formatted["inplay_state_text"] = inplayStateText(state)
		formatted["bet_status_text"] = inplayStateText(state)
	}
	return formatted
}

func formatMatch(match matchRecord, now time.Time) map[string]any {
	live := isLiveStatus(match.Status)
	started := live || strings.EqualFold(match.Status, "FT")
	homeScore := ""
	awayScore := ""
	scoreText := "VS"
	if started {
		homeScore = strconv.Itoa(match.HomeScore)
		awayScore = strconv.Itoa(match.AwayScore)
		scoreText = homeScore + " : " + awayScore
	}
	return map[string]any{
		"id":       strconv.FormatInt(match.ID, 10),
		"match_id": match.PublicID, "public_match_id": match.PublicID,
		"competition": match.Competition, "competition_type": match.CompetitionType,
		"league_name": match.Competition,
		"home_name":   match.HomeName, "away_name": match.AwayName,
		"home_team": match.HomeName, "away_team": match.AwayName,
		"home_logo": match.HomeLogo, "away_logo": match.AwayLogo,
		"home_score": homeScore, "away_score": awayScore, "score_text": scoreText,
		"match_status": match.Status, "status_text": statusText(match.Status),
		"bet_status":         strconv.Itoa(match.BetStatus),
		"bet_status_text":    betStatusText(match.BetStatus, match.BetCloseAt, now),
		"kickoff_ts":         strconv.FormatInt(match.KickoffAt.Unix(), 10),
		"kickoff_time":       strconv.FormatInt(match.KickoffAt.Unix(), 10),
		"bet_close_ts":       strconv.FormatInt(match.BetCloseAt.Unix(), 10),
		"bet_close_time":     strconv.FormatInt(match.BetCloseAt.Unix(), 10),
		"kickoff_text":       match.KickoffAt.Format("01-02 15:04"),
		"kickoff_date_text":  match.KickoffAt.Format("01-02"),
		"kickoff_clock_text": match.KickoffAt.Format("15:04"),
		"kickoff_time_text":  match.KickoffAt.Format("15:04"),
		"match_time":         match.KickoffAt.Format("2006-01-02 15:04:05"),
		"is_live":            boolNumber(live),
		"has_started":        boolNumber(started),
	}
}

func decodeInputs(raw string) ([]betInput, error) {
	decoder := json.NewDecoder(bytes.NewBufferString(strings.TrimSpace(raw)))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var inputs []betInput
	if err := decoder.Decode(&inputs); err != nil {
		return nil, err
	}
	return inputs, nil
}

func dayRange(value string, now time.Time) (time.Time, time.Time) {
	location := now.Location()
	parsed, err := time.ParseInLocation("2006-01-02", value, location)
	if err != nil {
		parsed = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	}
	return parsed, parsed.Add(24 * time.Hour)
}

func isLiveStatus(status string) bool {
	switch strings.ToUpper(status) {
	case "1H", "HT", "2H", "LIVE", "OT":
		return true
	default:
		return false
	}
}

func isFinishedStatus(status string) bool {
	switch strings.ToUpper(status) {
	case "FT", "CANCELLED", "POSTPONED":
		return true
	default:
		return false
	}
}

func statusText(status string) string {
	switch strings.ToUpper(status) {
	case "1H":
		return "上半场"
	case "HT":
		return "中场"
	case "2H":
		return "下半场"
	case "LIVE":
		return "进行中"
	case "FT":
		return "已结束"
	case "CANCELLED":
		return "已取消"
	default:
		return "未开始"
	}
}

func betStatusText(status int, closeAt, now time.Time) string {
	if status == 1 && closeAt.After(now) {
		return "可投注"
	}
	return "已封盘"
}

func formatOdds(scaled int64) string {
	whole := scaled / 1_000_000
	fraction := scaled % 1_000_000
	value := strconv.FormatInt(whole, 10) + "." + fmt.Sprintf("%06d", fraction)
	return strings.TrimRight(strings.TrimRight(value, "0"), ".")
}

func orderStatusText(status int) string {
	switch status {
	case 1:
		return "已中奖"
	case 2:
		return "未中奖"
	case 3:
		return "已退款"
	case 4:
		return "已取消"
	default:
		return "待结算"
	}
}

func nullableUnix(value sql.NullTime) string {
	if value.Valid {
		return strconv.FormatInt(value.Time.Unix(), 10)
	}
	return "0"
}

func boolNumber(value bool) string {
	if value {
		return "1"
	}
	return "0"
}

func max64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

const (
	inplayOpen        = "open"
	inplaySuspended   = "suspended"
	inplayStale       = "stale"
	inplayClosed      = "closed"
	inplayNoMarkets   = "no_markets"
	inplayDisplayOnly = "display_only"
)

// inplayState decides whether in-play quotes of a started match may be used.
// Only regular-time play (first half, half-time, second half) opens; extra
// time, penalties and finished matches stay closed even if the upstream feed
// still returns prices. A snapshot older than StaleAfter closes automatically.
func (s *Service) inplayState(match matchRecord, now time.Time) string {
	if match.SettleStatus != 0 || isFinishedStatus(match.Status) || match.Status == "NS" {
		return inplayClosed
	}
	switch match.LivePeriod {
	case "SUSP", "INT":
		return inplaySuspended
	case "1H", "HT", "2H":
	default:
		return inplayClosed
	}
	switch match.LiveFeedState {
	case 1:
	case 2, 3:
		return inplaySuspended
	default:
		return inplayClosed
	}
	// A successful poll may replay the same old upstream snapshot.
	if !match.LiveReceivedAt.Valid || now.Sub(match.LiveReceivedAt.Time) > s.inplay.StaleAfter ||
		!match.LiveQuoteAt.Valid || now.Sub(match.LiveQuoteAt.Time) > s.inplay.StaleAfter ||
		match.LiveQuoteAt.Time.After(now.Add(s.inplay.StaleAfter)) {
		return inplayStale
	}
	return inplayOpen
}

// A feed can report an open fixture even when both supported markets have
// been withdrawn. Use all visible options, including those outside the preview.
func (s *Service) inplayMarketState(match matchRecord, now time.Time, markets marketAvailability) string {
	state := s.inplayState(match, now)
	if markets.count == 0 && match.SettleStatus == 0 && isLiveStatus(match.Status) {
		return inplayNoMarkets
	}
	if state != inplayOpen {
		return state
	}
	if !markets.hasActiveOption {
		return inplaySuspended
	}
	if !s.inplay.Betting {
		return inplayDisplayOnly
	}
	return inplayOpen
}

func inplayStateText(state string) string {
	switch state {
	case inplayOpen:
		return "滚球可投注"
	case inplayNoMarkets:
		return "暂无滚球盘口"
	case inplayDisplayOnly:
		return "滚球仅展示"
	case inplaySuspended:
		return "暂停"
	case inplayStale:
		return "更新中"
	default:
		return "已封盘"
	}
}

func (s *Service) liveBetGate(match matchRecord, now time.Time) error {
	if !s.inplay.Display || !s.inplay.Betting {
		return &Error{Code: 1005, Message: "本场已封盘"}
	}
	switch s.inplayState(match, now) {
	case inplayOpen:
		return nil
	case inplaySuspended, inplayStale:
		return &Error{Code: errCodeQuoteSuspended, Message: "盘口暂停，请稍后重试"}
	default:
		return &Error{Code: 1005, Message: "本场已封盘"}
	}
}

// refreshSeconds tells visible clients how often to poll. All clients read
// the same server snapshot; this never multiplies upstream requests.
func (s *Service) refreshSeconds(tab string) int {
	if s.inplay.Display && tab == "live" {
		return 10
	}
	return 60
}

func periodText(period string) string {
	switch period {
	case "1H":
		return "上半场"
	case "HT":
		return "中场"
	case "2H":
		return "下半场"
	case "ET":
		return "加时赛"
	case "BT":
		return "加时休息"
	case "P":
		return "点球大战"
	case "SUSP", "INT":
		return "比赛中断"
	default:
		return ""
	}
}
