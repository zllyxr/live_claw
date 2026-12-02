package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/paymentconfig"
	"github.com/zllyxr/live_claw/backend/internal/wallet"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestCancelRechargeIntegration(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable MySQL")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	const masterKey = "cancel-test-integration-master-key"
	const token = "cancel-test-gateway-token"
	fixture := preparePaymentFixture(t, ctx, db, masterKey)
	runtimeDB := db
	if restricted := os.Getenv("CLAW_TEST_API_MYSQL_DSN"); restricted != "" {
		runtimeDB, err = database.Open(ctx, restricted)
		if err != nil {
			t.Fatal(err)
		}
		defer runtimeDB.Close()
	}
	var gatewayStatus atomic.Int32
	var orderID string
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var fields map[string]any
		if json.NewDecoder(r.Body).Decode(&fields) != nil || fields["trade_id"] != "trade-"+orderID {
			http.Error(w, "bad fields", 400)
			return
		}
		switch r.URL.Path {
		case "/api/v1/order/cancel-transaction":
			if _, _, e := verifyFields(fields, token); e != nil {
				http.Error(w, "bad signature", 403)
				return
			}
			if !gatewayStatus.CompareAndSwap(1, 4) {
				http.Error(w, "order not waiting", 409)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "data": fields})
		case "/api/v1/pay/info":
			json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "data": map[string]any{"order_id": orderID, "trade_id": fields["trade_id"], "status": gatewayStatus.Load()}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gateway.Close()
	cfg := paymentconfig.ChannelConfig{APIBaseURL: gateway.URL, PublicBaseURL: "https://payments.example.com", APIToken: token, TradeType: "usdt.trc20", Fiat: "CNY", TimeoutSeconds: 1200}
	fixture.configureChannel(t, ctx, db, cfg)
	svc, err := New(runtimeDB, wallet.New(runtimeDB), masterKey, "https://app.example.com", Options{HTTPClient: gateway.Client()})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, e := db.ExecContext(ctx, q, args...)
		if e != nil {
			t.Fatal(e)
		}
		id, _ := res.LastInsertId()
		return id
	}
	seed := func(channel string, status int) (int64, string) {
		t.Helper()
		no, e := idgen.New()
		if e != nil {
			t.Fatal(e)
		}
		var snap []byte
		var trade any
		if channel == USDTChannelKey {
			snap, e = svc.cipher.Encrypt(providerSnapshotScope(no), cfg)
			if e != nil {
				t.Fatal(e)
			}
			trade = "trade-" + no
		}
		id := exec(`INSERT INTO recharge_orders(order_no,user_id,product_id,channel_id,client_trace_id,fiat_currency,currency_scale,amount_minor,coin_amount,status,provider_config_ciphertext,provider_config_key_version,product_name_snapshot,provider_order_no)
 SELECT ?,?,?,id,?,'CNY',2,2888,88,?,?,1,'test',? FROM payment_channels WHERE channel_key=?`, no, fixture.userID, fixture.productID, "trace-"+no, status, snap, trade, channel)
		if channel == "bank" {
			exec("INSERT INTO payment_bank_order_details(recharge_order_id) VALUES(?)", id)
			t.Cleanup(func() { db.Exec("DELETE FROM payment_bank_order_details WHERE recharge_order_id=?", id) })
		}
		return id, no
	}
	_, orderID = seed("usdt", 1)
	cancel := func(uid int64, no string) error { return svc.CancelRecharge(ctx, uid, no, "fixture cancellation", nil) }
	if e := cancel(fixture.otherUserID, orderID); !errors.Is(e, ErrOrderNotFound) {
		t.Fatalf("ownership: %v", e)
	}
	for _, remote := range []int32{2, 5, 6, 3, 1} {
		gatewayStatus.Store(remote)
		if remote != 1 {
			if e := cancel(fixture.userID, orderID); !errors.Is(e, ErrNotCancellable) {
				t.Fatalf("gateway status %d: %v", remote, e)
			}
			continue
		}
		failAudit := errors.New("simulated audit write failure")
		e := svc.CancelRecharge(ctx, fixture.userID, orderID, "operator cancellation", func(*sql.Tx, int64, int) error { return failAudit })
		if !errors.Is(e, failAudit) {
			t.Fatal(e)
		}
	}
	pending, e := svc.OrderStatus(ctx, fixture.userID, orderID)
	if e != nil || pending.Status != 1 {
		t.Fatalf("local rollback: %v %d", e, pending.Status)
	}
	results := make(chan error, 4)
	for i := 0; i < cap(results); i++ {
		go func() { results <- cancel(fixture.userID, orderID) }()
	}
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	cancelled, e := svc.OrderStatus(ctx, fixture.userID, orderID)
	if e != nil || cancelled.Status != OrderStatusCancelled || cancelled.ClosedAt == nil {
		t.Fatalf("unexpected closed order: %v", e)
	}
	var count int
	if e = db.QueryRow("SELECT COUNT(*) FROM wallet_ledger_entries WHERE business_id=?", orderID).Scan(&count); e != nil || count != 0 {
		t.Fatal("cancellation wrote a wallet entry", e)
	}
	paid := signedCallback(t, token, map[string]any{"trade_id": "trade-" + orderID, "order_id": orderID, "amount": json.Number("28.88"), "actual_amount": "4.25", "token": "addr", "block_transaction_id": "block-" + orderID, "status": 2})
	for i := 0; i < 2; i++ {
		if _, e = svc.HandleBEpusdtCallback(ctx, paid); e != nil {
			t.Fatal(e)
		}
	}
	assertPaidOnce(t, ctx, db, fixture.userID, orderID, 88)
	if e = cancel(fixture.userID, orderID); !errors.Is(e, ErrNotCancellable) {
		t.Fatal("paid order", e)
	}
	for _, status := range []int{0, 1} {
		_, no := seed("bank", status)
		if e = cancel(fixture.userID, no); e != nil {
			t.Fatal(e)
		}
	}
	id, no := seed("bank", 1)
	exec("INSERT INTO payment_bank_proofs(recharge_order_id,user_id,asset_id) VALUES(?,?,1)", id, fixture.userID)
	defer db.Exec("DELETE FROM payment_bank_proofs WHERE recharge_order_id=?", id)
	if e = cancel(fixture.userID, no); !errors.Is(e, ErrNotCancellable) {
		t.Fatal("bank proof", e)
	}
}
