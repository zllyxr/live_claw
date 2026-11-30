package userlevel

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestRuleValidation(t *testing.T) {
	for _, p := range []Policy{
		{Version: 1}, {Version: 0, Rules: []Rule{}},
		{Version: 1, Rules: []Rule{{Level: 0, Coins: 9}}},
		{Version: 1, Rules: []Rule{{Level: 19, Coins: 9}}},
		{Version: 1, Rules: []Rule{{Level: 2, Coins: 0}}},
		{Version: 1, Rules: []Rule{{Level: 2, Coins: 9}, {Level: 2, Coins: 10}}},
		{Version: 1, Rules: []Rule{{Level: 2, Coins: 7}, {Level: 3, Coins: 7}}},
	} {
		if p.Validate() == nil {
			t.Errorf("accepted invalid rules %+v", p)
		}
	}
}

func TestPaidOrdersPromoteVIP(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("CLAW_TEST_MYSQL_DSN is not configured")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = ReadForEdit(ctx, tx); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) sql.Result {
		t.Helper()
		result, e := tx.ExecContext(ctx, query, args...)
		if e != nil {
			t.Fatal(e)
		}
		return result
	}
	newID := func() string {
		v, e := idgen.New()
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	user, err := exec("INSERT INTO users(username,password_hash,vip_level) VALUES(?,'fixture',8)", newID()).LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	order := func(status int, fiat string, minor, coins int) {
		exec(`INSERT INTO recharge_orders(order_no,user_id,product_id,channel_id,fiat_currency,currency_scale,amount_minor,coin_amount,bonus_coin,status)
			VALUES(?,?,1,1,?,2,?,?,1000000,?)`, newID(), user, fiat, minor, coins, status)
	}
	check := func(wantEarned, wantManual, wantEffective int) {
		t.Helper()
		var earned, manual, effective int
		err := tx.QueryRowContext(ctx, `SELECT recharge_vip_level,vip_level,GREATEST(recharge_vip_level,vip_level) FROM users WHERE id=?`, user).Scan(&earned, &manual, &effective)
		if err != nil || earned != wantEarned || manual != wantManual || effective != wantEffective {
			t.Fatalf("VIP earned/manual/effective = %d/%d/%d, want %d/%d/%d: %v", earned, manual, effective, wantEarned, wantManual, wantEffective, err)
		}
	}
	save := func(rules ...Rule) {
		t.Helper()
		p, e := ReadForEdit(ctx, tx)
		if e != nil {
			t.Fatal(e)
		}
		p.Version++
		p.Rules = append([]Rule{}, rules...)
		if e = p.Validate(); e != nil {
			t.Fatal(e)
		}
		if e = p.Apply(ctx, tx); e != nil {
			t.Fatal(e)
		}
	}
	promote := func() {
		t.Helper()
		if e := PromotePaid(ctx, tx, user); e != nil {
			t.Fatal(e)
		}
	}
	save()
	for _, status := range []int{0, 1, 3, 4, 5} {
		order(status, "USD", 9999, 9999)
	}
	order(2, "CNY", 1000, 40)
	order(2, "USD", 149, 60)
	check(0, 8, 8)
	save(Rule{Level: 1, Coins: 10}, Rule{Level: 5, Coins: 100}, Rule{Level: 18, Coins: 101})
	check(5, 8, 8)
	promote()
	promote()
	check(5, 8, 8)
	exec("UPDATE users SET vip_level=2 WHERE id=?", user)
	check(5, 2, 5)
	order(2, "USD", 1, 1)
	promote()
	check(18, 2, 18)
	save(Rule{Level: 18, Coins: 10000})
	check(18, 2, 18)
	save()
	check(18, 2, 18)
}
