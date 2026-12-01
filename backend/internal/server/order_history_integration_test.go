package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/auth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/lottery"
	"github.com/zllyxr/live_claw/backend/internal/sports"
	"github.com/zllyxr/live_claw/backend/internal/wallet"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestOrderHistoryWithSettledLoss(t *testing.T) {
	ctx := context.Background()
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires a MySQL fixture")
	}
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	api := db
	if dsn := os.Getenv("CLAW_TEST_API_MYSQL_DSN"); dsn != "" {
		api, err = database.Open(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { api.Close() })
	}
	wallets := wallet.New(api)
	s := Server{auth: auth.New(api, auth.Options{}), lottery: lottery.New(api, wallets, ""), sports: sports.New(api, wallets), logger: slog.Default()}
	key := func() string {
		t.Helper()
		k, err := idgen.New()
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	insert := func(table, columns string, args ...any) int64 {
		t.Helper()
		q := "INSERT INTO " + table + columns
		r, err := db.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, err := r.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM "+table+" WHERE id=?", id); err != nil {
				t.Error(err)
			}
		})
		return id
	}
	uid := insert("users", "(username,password_hash) VALUES(?,'!')", key())
	token, sessionID := key(), key()
	hash := sha256.Sum256([]byte(token))
	if _, err := db.Exec("INSERT INTO user_sessions(id,user_id,token_hash,expires_at) VALUES(?,?,?,NOW()+INTERVAL 1 HOUR)", sessionID, uid, hex.EncodeToString(hash[:])); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM user_sessions WHERE id=?", sessionID); err != nil {
			t.Error(err)
		}
	})
	gameCode, matchCode := strings.ToUpper(key()), key()
	category := insert("lottery_categories", "(category_key,name) VALUES(?,'fixture')", key())
	game := insert("lottery_games", "(category_id,game_code,name,issue_interval_seconds,config) VALUES(?,?,'fixture',60,JSON_OBJECT())", category, gameCode)
	issue := insert("lottery_issues", "(game_id,issue_no,sale_open_at,sale_close_at,draw_at) VALUES(?,?,NOW(),NOW(),NOW())", game, key())
	match := insert("sports_matches", "(public_match_id,source,source_match_id,home_name,away_name,kickoff_at,bet_close_at) VALUES(?,'manual_admin',?,'home','away',NOW(),NOW())", matchCode, key())
	call := func(service, page string, filters url.Values, wantLength int, count, bet, payout, net string) {
		t.Helper()
		q := url.Values{"service": {service}, "language": {"zh-cn"}, "uid": {strconv.FormatInt(uid, 10)}, "token": {token}, "p": {page}, "game_id": {""}, "game_code": {""}}
		for k, v := range filters {
			q[k] = v
		}
		r := httptest.NewRequest("POST", "/appapi/", strings.NewReader(q.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.compat(w, r)
		var body struct {
			Data struct {
				Code int
				Info []struct {
					List   []json.RawMessage
					Count  string `json:"total_count"`
					Bet    string `json:"total_bet"`
					Payout string `json:"total_payout"`
					Profit string `json:"profit_loss"`
					Net    string `json:"net_amount"`
				}
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Data.Code != 0 || len(body.Data.Info) != 1 {
			t.Fatalf("%s page %s: %s", service, page, w.Body.String())
		}
		v := body.Data.Info[0]
		if v.List == nil || len(v.List) != wantLength || v.Count != count || v.Bet != bet || v.Payout != payout || v.Profit != net || v.Net != net {
			t.Fatalf("incorrect %s summary or page: got rows=%d count=%s bet=%s payout=%s profit=%s net=%s", service, len(v.List), v.Count, v.Bet, v.Payout, v.Profit, v.Net)
		}
	}
	call("LotteryGame.orderList", "1", nil, 0, "0", "0", "0", "0")
	for _, row := range []struct{ bet, payout, status int }{{100, 0, 2}, {100, 150, 1}, {60, 0, 0}, {40, 40, 3}} {
		insert("lottery_bet_orders", "(order_no,user_id,game_id,issue_id,hold_no,client_trace_id,total_bet,total_payout,status) VALUES(?,?,?,?,?,?,?,?,?)", key(), uid, game, issue, key(), key(), row.bet, row.payout, row.status)
		insert("sports_bet_orders", "(order_no,user_id,match_id,hold_no,client_trace_id,total_bet,total_payout,status) VALUES(?,?,?,?,?,?,?,?)", key(), uid, match, key(), key(), row.bet, row.payout, row.status)
	}
	for _, service := range []string{"LotteryGame.orderList", "SportsBet.orderList", "SportsBet.recordList"} {
		call(service, "1", nil, 4, "4", "300", "190", "-50")
		call(service, "2", nil, 0, "4", "300", "190", "-50")
	}
	call("LotteryGame.orderList", "1", url.Values{"game_id": {strconv.FormatInt(game, 10)}}, 4, "4", "300", "190", "-50")
	call("LotteryGame.orderList", "1", url.Values{"game_code": {gameCode}}, 4, "4", "300", "190", "-50")
	call("SportsBet.orderList", "1", url.Values{"match_id": {matchCode}}, 4, "4", "300", "190", "-50")
	otherCode, otherMatchCode := key(), key()
	otherGame := insert("lottery_games", "(category_id,game_code,name,issue_interval_seconds,config) VALUES(?,?,'second',60,JSON_OBJECT())", category, otherCode)
	otherMatch := insert("sports_matches", "(public_match_id,source,source_match_id,home_name,away_name,kickoff_at,bet_close_at) VALUES(?,'manual_admin',?,'third','fourth',NOW(),NOW())", otherMatchCode, key())
	for _, filter := range []url.Values{
		{"game_code": {otherCode}}, {"game_id": {strconv.FormatInt(otherGame, 10)}}, {"game_code": {key()}},
	} {
		call("LotteryGame.orderList", "1", filter, 0, "0", "0", "0", "0")
	}
	for _, id := range []string{otherMatchCode, strconv.FormatInt(otherMatch, 10), key()} {
		call("SportsBet.orderList", "1", url.Values{"match_id": {id}}, 0, "0", "0", "0", "0")
	}
	call("LotteryGame.orderList", "1", url.Values{"game_code": {strings.ToLower(gameCode)}}, 4, "4", "300", "190", "-50")
	// Every individual amount fits int64, but the lifetime totals can exceed it.
	insert("lottery_bet_orders", "(order_no,user_id,game_id,issue_id,hold_no,client_trace_id,total_bet,status) VALUES(?,?,?,?,?,?,?,2)", key(), uid, game, issue, key(), key(), int64(1<<63-1))
	call("LotteryGame.orderList", "1", nil, 5, "5", "9223372036854776107", "190", "-9223372036854775857")
	otherIssue := insert("lottery_issues", "(game_id,issue_no,sale_open_at,sale_close_at,draw_at) VALUES(?,?,NOW(),NOW(),NOW())", otherGame, key())
	insert("lottery_bet_orders", "(order_no,user_id,game_id,issue_id,hold_no,client_trace_id,total_bet,status) VALUES(?,?,?,?,?,?,25,2)", key(), uid, otherGame, otherIssue, key(), key())
	insert("sports_bet_orders", "(order_no,user_id,match_id,hold_no,client_trace_id,total_bet,status) VALUES(?,?,?,?,?,25,2)", key(), uid, otherMatch, key(), key())
	call("LotteryGame.orderList", "1", url.Values{"game_code": {strings.ToLower(gameCode)}}, 5, "5", "9223372036854776107", "190", "-9223372036854775857")
	call("LotteryGame.orderList", "1", url.Values{"game_code": {otherCode}}, 1, "1", "25", "0", "-25")
	call("SportsBet.orderList", "1", url.Values{"match_id": {otherMatchCode}}, 1, "1", "25", "0", "-25")
}
