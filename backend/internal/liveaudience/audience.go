// Package liveaudience assigns virtual viewers to broadcasts without opening media or IM connections.
package liveaudience

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strings"
)

const PoolSize = 10000

const (
	minViewers = 50
	maxViewers = 200
)

// The player refreshes the roster every 30 seconds.
const Recent = "seen_at > CURRENT_TIMESTAMP(3) - INTERVAL 100 SECOND"

// The enclosing query aliases the host room as room. Keep counts consistent with the roster.
const Counts = `(SELECT COUNT(*) FROM live_audience_pool a JOIN users u ON u.id=a.user_id AND u.status=1 WHERE a.room_id=room.id),
 (SELECT COUNT(*) FROM live_viewer_presence p JOIN users u ON u.id=p.user_id AND u.status=1
 WHERE p.room_id=room.id AND p.user_id<>room.host_user_id AND p.` + Recent + ")"

// SyncRoom runs in the transaction that locked or created the room.
func SyncRoom(ctx context.Context, tx *sql.Tx, id int64, online bool) error {
	if !online {
		_, err := tx.ExecContext(ctx, "DELETE FROM live_audience_sessions WHERE room_id=?", id)
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO live_audience_sessions(room_id,target) VALUES(?,?)
 ON DUPLICATE KEY UPDATE target=live_audience_sessions.target`, id, minViewers+rand.IntN(maxViewers-minViewers+1)); err != nil {
		return err
	}
	var needed int
	if err := tx.QueryRowContext(ctx, `SELECT CAST(target AS SIGNED)-(SELECT COUNT(*) FROM live_audience_pool WHERE room_id=?)
 FROM live_audience_sessions WHERE room_id=?`, id, id).Scan(&needed); err != nil {
		return err
	}
	if needed < 0 {
		_, err := tx.ExecContext(ctx, `UPDATE live_audience_pool SET room_id=NULL
 WHERE room_id=? ORDER BY seat DESC LIMIT ?`, id, -needed)
		return err
	}
	if needed == 0 {
		return nil
	}
	// Seats are shuffled when seeded. Scan from a random point and wrap at the end.
	pivot := 1 + rand.IntN(PoolSize)
	for _, span := range [][2]int{{pivot, PoolSize}, {1, pivot - 1}} {
		rows, err := tx.QueryContext(ctx, `SELECT seat FROM live_audience_pool
   WHERE room_id IS NULL AND seat BETWEEN ? AND ? ORDER BY seat LIMIT ? FOR UPDATE SKIP LOCKED`, span[0], span[1], needed)
		if err != nil {
			return err
		}
		args := []any{id}
		for rows.Next() {
			var seat int
			if err = rows.Scan(&seat); err != nil {
				rows.Close()
				return err
			}
			args = append(args, seat)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		n := len(args) - 1
		if n > 0 {
			placeholders := strings.TrimSuffix(strings.Repeat("?,", n), ",")
			if _, err = tx.ExecContext(ctx, "UPDATE live_audience_pool SET room_id=? WHERE room_id IS NULL AND seat IN ("+placeholders+")", args...); err != nil {
				return err
			}
			needed -= n
		}
		if needed == 0 {
			break
		}
	}
	return nil
}

// Reconcile also fills broadcasts that were open before the pool existed,
// or that could only obtain part of their target while all other seats were occupied.
func Reconcile(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `SELECT r.id FROM live_rooms r LEFT JOIN live_audience_sessions s ON s.room_id=r.id
 WHERE (r.status<>1 AND s.room_id IS NOT NULL) OR (r.status=1 AND (s.room_id IS NULL OR
 (SELECT COUNT(*) FROM live_audience_pool p WHERE p.room_id=r.id)>s.target OR
 (EXISTS(SELECT 1 FROM live_audience_pool WHERE room_id IS NULL) AND
 (SELECT COUNT(*) FROM live_audience_pool p WHERE p.room_id=r.id)<s.target))) ORDER BY r.id`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = syncCurrentRoom(ctx, db, id); err != nil {
			return fmt.Errorf("sync live audience for room %d: %w", id, err)
		}
	}
	return nil
}

func syncCurrentRoom(ctx context.Context, db *sql.DB, id int64) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status int
	if err = tx.QueryRowContext(ctx, "SELECT status FROM live_rooms WHERE id=? FOR UPDATE", id).Scan(&status); err == sql.ErrNoRows {
		return nil
	} else if err != nil {
		return err
	}
	if err = SyncRoom(ctx, tx, id, status == 1); err != nil {
		return err
	}
	return tx.Commit()
}
