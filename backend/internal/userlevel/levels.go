// Package userlevel awards VIP levels from the base coins on paid recharge orders.
package userlevel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
)

type Rule struct {
	Level int   `json:"level"`
	Coins int64 `json:"coins,string"`
}

type Policy struct {
	Version int64  `json:"version"`
	Rules   []Rule `json:"rules"`
}

func (p Policy) Validate() error {
	if p.Version < 1 || p.Rules == nil || len(p.Rules) > 18 {
		return errors.New("VIP 等级配置无效")
	}
	sort.Slice(p.Rules, func(i, j int) bool { return p.Rules[i].Level < p.Rules[j].Level })
	var last Rule
	for _, r := range p.Rules {
		if r.Level <= last.Level || r.Level > 18 {
			return errors.New("目标 VIP 须在 1 至 18 之间且不能重复")
		}
		if r.Coins <= last.Coins {
			return errors.New("星币门槛须大于零，并随 VIP 等级严格递增")
		}
		last = r
	}
	return nil
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const selectPolicy = "SELECT version,rules FROM vip_recharge_policy WHERE id=1"

func readPolicy(row *sql.Row) (Policy, error) {
	var p Policy
	var raw []byte
	if err := row.Scan(&p.Version, &raw); err != nil {
		return p, err
	}
	if err := json.Unmarshal(raw, &p.Rules); err != nil {
		return p, err
	}
	return p, p.Validate()
}

func Read(ctx context.Context, db querier) (Policy, error) {
	return readPolicy(db.QueryRowContext(ctx, selectPolicy))
}

func ReadForEdit(ctx context.Context, tx *sql.Tx) (Policy, error) {
	return readPolicy(tx.QueryRowContext(ctx, selectPolicy+" FOR UPDATE"))
}

// Apply updates the locked policy and promotes existing members in the same
// transaction. Removing rules or raising thresholds preserves earned levels.
func (p Policy) Apply(ctx context.Context, tx *sql.Tx) error {
	raw, err := json.Marshal(p.Rules)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE vip_recharge_policy SET version=?,rules=? WHERE id=1", p.Version, raw); err != nil {
		return err
	}
	if len(p.Rules) == 0 {
		return nil
	}
	var cursor int64
	for {
		rows, err := tx.QueryContext(ctx, `SELECT user_id,LEAST(SUM(coin_amount),9223372036854775807)
			FROM recharge_orders WHERE status=2 AND user_id>? GROUP BY user_id
			HAVING SUM(coin_amount)>=? ORDER BY user_id LIMIT 256`, cursor, p.Rules[0].Coins)
		if err != nil {
			return err
		}
		type paidTotal struct{ userID, coins int64 }
		var page []paidTotal
		for rows.Next() {
			var t paidTotal
			if err = rows.Scan(&t.userID, &t.coins); err != nil {
				rows.Close()
				return err
			}
			page = append(page, t)
		}
		rows.Close()
		if err = rows.Err(); err != nil {
			return err
		}
		for _, t := range page {
			if err = p.promote(ctx, tx, t.userID, t.coins); err != nil {
				return err
			}
			cursor = t.userID
		}
		if len(page) < 256 {
			return nil
		}
	}
}

func (p Policy) promote(ctx context.Context, tx *sql.Tx, userID, coins int64) error {
	i := sort.Search(len(p.Rules), func(i int) bool { return p.Rules[i].Coins > coins })
	if i == 0 {
		return nil
	}
	level := p.Rules[i-1].Level
	_, err := tx.ExecContext(ctx, "UPDATE users SET recharge_vip_level=? WHERE id=? AND recharge_vip_level<?", level, userID, level)
	return err
}

// Call after marking the order paid in its READ COMMITTED wallet transaction.
// The wallet lock serializes concurrent payments for this member. The shared
// policy lock lets a concurrent edit see the payment or the payment see the edit.
func PromotePaid(ctx context.Context, tx *sql.Tx, userID int64) error {
	p, err := readPolicy(tx.QueryRowContext(ctx, selectPolicy+" FOR SHARE"))
	if err != nil || len(p.Rules) == 0 {
		return err
	}
	var coins int64
	err = tx.QueryRowContext(ctx, `SELECT LEAST(COALESCE(SUM(coin_amount),0),9223372036854775807)
		FROM recharge_orders WHERE status=2 AND user_id=?`, userID).Scan(&coins)
	if err != nil {
		return err
	}
	return p.promote(ctx, tx, userID, coins)
}
