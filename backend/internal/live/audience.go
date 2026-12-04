package live

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
)

const touchViewerSQL = `INSERT INTO live_viewer_presence(room_id,user_id,seen_at)
 SELECT room_id,?,CURRENT_TIMESTAMP(3) FROM live_audience_sessions WHERE room_id=?
 ON DUPLICATE KEY UPDATE seen_at=CURRENT_TIMESTAMP(3)`

// GiftCoinTotal includes settled gifts for this room, including gifts from before
// live totals were added to the WebSocket payload.
func GiftCoinTotal(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, roomID int64) (int64, error) {
	var total int64
	err := q.QueryRowContext(ctx, `SELECT COALESCE(SUM(total_coin),0) FROM live_gift_orders
        WHERE live_room_id=? AND ledger_entry_no IS NOT NULL`, roomID).Scan(&total)
	return total, err
}

func (s *Service) audience(ctx context.Context, room Room) (map[string]any, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.user_id,v.synthetic,COALESCE(NULLIF(u.nickname,''),u.username),
 COALESCE(CONCAT('/',a.bucket,'/',a.object_key),'')
 FROM (SELECT user_id,0 AS synthetic FROM live_viewer_presence WHERE room_id=? AND user_id<>? AND `+liveaudience.Recent+`
 UNION ALL SELECT user_id,1 FROM live_audience_pool WHERE room_id=?) v
 JOIN users u ON u.id=v.user_id AND u.status=1
 LEFT JOIN media_assets a ON a.id=u.avatar_asset_id AND a.status=1
 ORDER BY v.synthetic,v.user_id`, room.ID, room.HostUserID, room.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []map[string]any{formatRoomUser(room)}
	virtualCount := 0
	for rows.Next() {
		var id int64
		var virtual bool
		var name, avatar string
		if err = rows.Scan(&id, &virtual, &name, &avatar); err != nil {
			return nil, err
		}
		uid := strconv.FormatInt(id, 10)
		users = append(users, map[string]any{"id": uid, "uid": uid, "user_nicename": name, "user_nickname": name, "avatar": avatar, "avatar_thumb": avatar, "is_virtual": virtual})
		if virtual {
			virtualCount++
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	total, err := GiftCoinTotal(ctx, s.db, room.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"userlist": users, "nums": strconv.Itoa(len(users)), "real_count": len(users) - virtualCount - 1, "virtual_count": virtualCount, "votestotal": strconv.FormatInt(total, 10)}, nil
}
