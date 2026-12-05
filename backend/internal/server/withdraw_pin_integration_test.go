package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"github.com/zllyxr/live_claw/backend/internal/auth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/wallet"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestTransactionPasswordLength(t *testing.T) {
	for _, tc := range []struct {
		value string
		valid bool
	}{
		{"012345", true}, {"aB!9 界", true}, {strings.Repeat("🔐", 16), true},
		{"", false}, {"12345", false}, {strings.Repeat("字", 17), false},
		{"12345\n", false}, {"12345\r", false}, {string([]byte{1, 2, 3, 4, 5, 0xff}), false},
	} {
		if validWithdrawPIN(tc.value) != tc.valid {
			t.Errorf("wrong validation for input of %d bytes", len(tc.value))
		}
	}
	s := Server{dataKey: "compatibility-test-key"}
	if got := s.withdrawPINSecret(42, "012345"); got != "22f7212be51339a1c6db42fe88a086e029bfd0802d0cff1459e66ad96516dd00" {
		t.Fatal("legacy credential input changed")
	}
}

func TestWithdrawalPINRuntimeIntegration(t *testing.T) {
	setupDSN, runtimeDSN := os.Getenv("CLAW_TEST_MYSQL_DSN"), os.Getenv("CLAW_TEST_API_MYSQL_DSN")
	if setupDSN == "" || runtimeDSN == "" {
		t.Skip("test setup and API runtime DSNs are required")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, setupDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	runtime, err := database.Open(ctx, runtimeDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	s := &Server{db: runtime, auth: auth.New(runtime), wallet: wallet.New(runtime), dataKey: "isolated-pin-integration-fixture"}
	const password = "LocalFixturePassword17"
	const pin = "012345"
	fixture, err := idgen.New()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := adminauth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.Exec("INSERT INTO users(username,password_hash) VALUES(?,?)", fixture, encoded)
	if err != nil {
		t.Fatal(err)
	}
	uid, _ := res.LastInsertId()
	defer func() {
		for _, table := range []string{"withdraw_orders", "withdraw_accounts", "wallet_ledger_entries", "wallet_holds", "wallet_accounts", "user_sessions"} {
			_, _ = db.Exec("DELETE FROM "+table+" WHERE user_id=?", uid)
		}
		_, _ = db.Exec("DELETE FROM users WHERE id=?", uid)
	}()
	token := "withdraw-qa-" + fixture
	digest := sha256.Sum256([]byte(token))
	if _, err = db.Exec(`INSERT INTO user_sessions(id,user_id,token_hash,expires_at) VALUES(?,?,?,NOW()+INTERVAL 1 HOUR)`, fixture, uid, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO wallet_accounts(user_id,currency,available) VALUES(?,'COIN',100)", uid); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Code int
		Msg  string
		Info []map[string]any
	}
	call := func(method, service string, fields map[string]string) response {
		v := url.Values{"service": {service}, "uid": {strconv.FormatInt(uid, 10)}, "token": {token}}
		for k, x := range fields {
			v.Set(k, x)
		}
		req := httptest.NewRequest(method, "/appapi/", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if method == "GET" {
			req.URL.RawQuery = v.Encode()
		}
		w := httptest.NewRecorder()
		s.compat(w, req)
		var result struct{ Data response }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			return response{Code: -1, Msg: err.Error()}
		}
		return result.Data
	}
	expect := func(actual response, want int) response {
		t.Helper()
		if actual.Code != want {
			t.Fatalf("code %d, wanted %d: %s", actual.Code, want, actual.Msg)
		}
		return actual
	}
	post := func(service string, fields map[string]string) response { return call(http.MethodPost, service, fields) }
	if v := expect(post("User.getProfit", nil), 0).Info[0]["has_withdraw_pin"]; v != false {
		t.Fatal("unexpected initial status", v)
	}
	account := expect(post("User.setUserAccount", map[string]string{"type": "3", "account": "local-fixture-account", "name": "fixture", "account_bank": "QA"}), 0).Info[0]["id"].(string)
	order := func(secret, amount, trace string) response {
		return post("User.setCash", map[string]string{"accountid": account, "trade_pin": secret, "cashvote": amount, "client_trace_id": trace})
	}
	set := func(proofKey, proof, next string) response {
		return post("User.setWithdrawPin", map[string]string{proofKey: proof, "new_pin": next})
	}
	expect(order("", "10", fixture), 400)
	expect(order(pin, "10", fixture), 409)
	expect(call("GET", "User.setWithdrawPin", map[string]string{"new_pin": pin, "login_password": password}), 405)
	expect(set("login_password", password, "12345"), 400)
	expect(set("login_password", password, strings.Repeat("界", 17)), 400)
	expect(set("login_password", "incorrect", pin), 403)
	expect(set("login_password", password, pin), 0)
	expect(set("login_password", password, "654321"), 409)
	if v := expect(post("User.getProfit", nil), 0).Info[0]["has_withdraw_pin"]; v != true {
		t.Fatal("missing PIN status")
	}
	var hash string
	if err := db.QueryRow("SELECT withdraw_pin_hash FROM users WHERE id=?", uid).Scan(&hash); err != nil || !strings.HasPrefix(hash, "$argon2id$") || adminauth.VerifyPassword(hash, pin) {
		t.Fatal("unexpected stored credential")
	}
	for i := 1; i <= 5; i++ {
		want := 403
		if i == 5 {
			want = 429
		}
		expect(order("999999", "10", fixture), want)
	}
	expect(order(pin, "10", fixture), 429)
	if _, err = db.Exec("UPDATE users SET withdraw_pin_window_until=NOW()-INTERVAL 1 SECOND WHERE id=?", uid); err != nil {
		t.Fatal(err)
	}
	const mixed = "aB%+中!"
	expect(set("old_pin", pin, mixed), 0)
	expect(order(pin, "10", fixture), 403)
	next := strings.Repeat("🔐", 12) + " Aa!"
	expect(set("old_pin", mixed, next), 0)
	expect(order(mixed, "10", fixture), 403)
	expect(order(strings.Repeat("z", 17), "10", fixture), 400)
	expect(order(next, "101", fixture), 400)
	// Simulate an order write failure after the hold is placed within the transaction.
	trigger := "withdraw_pin_fail_" + fixture
	_, err = db.Exec("CREATE TRIGGER " + trigger + " BEFORE INSERT ON withdraw_orders FOR EACH ROW BEGIN IF NEW.user_id=" +
		strconv.FormatInt(uid, 10) + " AND NEW.client_trace_id='qa-reject-order' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture'; END IF; END")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TRIGGER IF EXISTS " + trigger)
	expect(order(next, "10", "qa-reject-order"), 500)
	results := make(chan response, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- order(next, "10", fixture) }()
	}
	first := expect(<-results, 0)
	second := expect(<-results, 0)
	for _, receipt := range []response{first, second} {
		if receipt.Info[0]["currency"] != "USD" || receipt.Info[0]["money"] != "1.00" {
			t.Fatal("incorrect withdrawal receipt", receipt.Info[0])
		}
	}
	if first.Info[0]["order_no"] != second.Info[0]["order_no"] {
		t.Fatal("retry returned another order")
	}
	expect(order(next, "11", fixture), 409)
	var payoutCurrency string
	var payoutScale, payoutMinor int
	if err := db.QueryRow("SELECT payout_currency,currency_scale,payout_amount_minor FROM withdraw_orders WHERE user_id=?", uid).Scan(&payoutCurrency, &payoutScale, &payoutMinor); err != nil || payoutCurrency != "USD" || payoutScale != 2 || payoutMinor != 100 {
		t.Fatalf("10-coin withdrawal: %s, scale %d, minor %d, err %v", payoutCurrency, payoutScale, payoutMinor, err)
	}
	expect(order(next, "922337203685477581", "qa-overflow"), 400)
	var available, frozen, orders, holds, entries int
	if err := db.QueryRow(`SELECT available,frozen,(SELECT COUNT(*) FROM withdraw_orders WHERE user_id=?),
 (SELECT COUNT(*) FROM wallet_holds WHERE user_id=?),(SELECT COUNT(*) FROM wallet_ledger_entries WHERE user_id=?)
 FROM wallet_accounts WHERE user_id=?`, uid, uid, uid, uid).Scan(&available, &frozen, &orders, &holds, &entries); err != nil {
		t.Fatal(err)
	}
	if available != 90 || frozen != 10 || orders != 1 || holds != 1 || entries != 1 {
		t.Fatalf("incorrect wallet state %d %d %d %d %d", available, frozen, orders, holds, entries)
	}
}
