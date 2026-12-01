// Package livebot schedules live chat for the audience accounts assigned to each broadcast.
package livebot

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/zllyxr/live_claw/backend/internal/im"
)

// The marker and the broadcast are atomic even when multiple IM processes handle the same tick.
const publishOnce = `
local last = redis.call('GET',KEYS[3])
if last then
  local wait = tonumber(last) + tonumber(ARGV[4]) - tonumber(ARGV[3])
  if wait > 0 then
    if wait < 60 then return wait end
    return 0
  end
elseif ARGV[5] ~= '1' then
  return 0
end
if redis.call('HSETNX',KEYS[1],ARGV[1],1)==0 then return 0 end
redis.call('EXPIRE',KEYS[1],125)
redis.call('SET',KEYS[3],ARGV[3],'EX',86460)
redis.call('PUBLISH',KEYS[2],ARGV[2])
return 0`

type Bot struct {
	db              *sql.DB
	cache           *redis.Client
	phrases         []string
	refreshAt       time.Time
	intervalMinutes int64
	retrySlots      map[int64]int64 // Unix second to a bitmask of seat slots delayed by a previous stall.
	decks           map[string][]int
	minute          int64
}

func New(db *sql.DB, cache *redis.Client) *Bot {
	return &Bot{db: db, cache: cache, retrySlots: make(map[int64]int64)}
}

func (b *Bot) Run(ctx context.Context, logger *slog.Logger) {
	last := time.Now().Unix() - 1
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		now := time.Now()
		sec := now.Unix()
		if sec > last {
			// Recover short stalls within the current minute. A restart never replays an offline interval.
			start := max(last+1, sec-sec%60)
			if err := b.tick(ctx, now, start%60); err != nil {
				if ctx.Err() == nil {
					logger.Error("live chat bot tick", "error", err)
				}
			} else {
				last = sec
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (b *Bot) reload(ctx context.Context, now time.Time) error {
	var interval int64
	if err := b.db.QueryRowContext(ctx, "SELECT interval_minutes FROM live_bot_settings WHERE id=1").Scan(&interval); err != nil {
		return err
	}
	rows, err := b.db.QueryContext(ctx, "SELECT body FROM live_bot_phrases WHERE enabled=1 ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	var phrases []string
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			return err
		}
		phrases = append(phrases, body)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if !slices.Equal(phrases, b.phrases) {
		b.phrases = phrases
		b.decks = nil
	}
	b.intervalMinutes = interval
	b.refreshAt = now.Add(5 * time.Second)
	return nil
}

func (b *Bot) phrase(room string) string {
	deck := b.decks[room]
	if len(deck) == 0 {
		deck = rand.Perm(len(b.phrases))
	}
	i := deck[len(deck)-1]
	b.decks[room] = deck[:len(deck)-1]
	return b.phrases[i]
}

func (b *Bot) tick(ctx context.Context, now time.Time, start int64) error {
	if !now.Before(b.refreshAt) {
		if err := b.reload(ctx, now); err != nil {
			return err
		}
	}
	if len(b.phrases) == 0 {
		return nil
	}
	minute := now.Unix() / 60
	if b.decks == nil || minute != b.minute {
		b.decks = make(map[string][]int)
		b.minute = minute
	}
	// A late publication can move an account's next due time past its regular
	// slot. Recheck that slot at the actual deadline, with fresh room membership.
	var retryMask int64
	for due, slots := range b.retrySlots {
		if due <= now.Unix() {
			retryMask |= slots
		}
	}
	// Membership moderation is recorded for ordinary chat participants. Room moderation
	// is also checked because assigned audience accounts do not log in or join IM groups.
	rows, err := b.db.QueryContext(ctx, `
SELECT p.seat,r.room_no,u.id,COALESCE(NULLIF(u.nickname,''),u.username),
       COALESCE(CONCAT('/',a.bucket,'/',a.object_key),'')
FROM live_rooms r
JOIN live_audience_pool p ON p.room_id=r.id
JOIN users u ON u.id=p.user_id AND u.status=1 AND u.is_virtual=1 AND u.id<>r.host_user_id
LEFT JOIN media_assets a ON a.id=u.avatar_asset_id AND a.status=1
LEFT JOIN im_conversation_members m ON m.conversation_id=r.room_no AND m.user_id=u.id
LEFT JOIN im_groups g ON g.conversation_id=r.room_no
WHERE r.status=1 AND (MOD(p.seat-1,60) BETWEEN ? AND ? OR (? & (1 << MOD(p.seat-1,60))) <> 0)
  AND (m.user_id IS NULL OR (m.member_status=1 AND (m.mute_until IS NULL OR m.mute_until<=NOW(3))))
  AND COALESCE(g.all_muted,0)=0
  AND NOT COALESCE((SELECT action_type='mute' AND (expires_at IS NULL OR expires_at>NOW(3))
      FROM live_moderation_actions WHERE live_room_id=r.id AND target_user_id=u.id
      AND action_type IN ('mute','unmute') ORDER BY id DESC LIMIT 1),0)
  AND NOT COALESCE((SELECT action_type IN ('kick','ban') AND (expires_at IS NULL OR expires_at>NOW(3))
      FROM live_moderation_actions WHERE live_room_id=r.id AND target_user_id=u.id
      AND action_type IN ('kick','ban','unban') ORDER BY id DESC LIMIT 1),0)`, start, now.Unix()%60, retryMask)
	if err != nil {
		return err
	}
	defer rows.Close()
	pipe := b.cache.Pipeline()
	type pendingSlot struct {
		slot   int64
		result *redis.Cmd
	}
	var checks []pendingSlot
	key := "livebot:sent:" + strconv.FormatInt(minute, 10)
	for rows.Next() {
		var room, name, avatar string
		var seat, uid int64
		if err = rows.Scan(&seat, &room, &uid, &name, &avatar); err != nil {
			return err
		}
		body, err := chat(room, uid, name, avatar, b.phrase(room), now)
		if err != nil {
			return err
		}
		// Keep each account's second within the minute across speed changes. New
		// accounts spread their first messages over the configured interval.
		firstDue := minute%b.intervalMinutes == ((seat-1)/60)%b.intervalMinutes
		lastKey := "livebot:last:" + strconv.FormatInt(uid, 10)
		result := pipe.Eval(ctx, publishOnce, []string{key, im.LiveRoomChannel(room), lastKey},
			uid, body, now.Unix(), b.intervalMinutes*60, firstDue)
		checks = append(checks, pendingSlot{(seat - 1) % 60, result})
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if pipe.Len() > 0 {
		if _, err = pipe.Exec(ctx); err != nil {
			return err
		}
	}
	for due := range b.retrySlots {
		if due <= now.Unix() {
			delete(b.retrySlots, due)
		}
	}
	for _, check := range checks {
		wait, err := check.result.Int64()
		if err != nil {
			return err
		}
		if wait > 0 {
			b.retrySlots[now.Unix()+wait] |= 1 << check.slot
		}
	}
	return nil
}

func chat(room string, uid int64, name, avatar, phrase string, now time.Time) ([]byte, error) {
	id := fmt.Sprintf("livebot-%d-%d", uid, now.Unix()/60)
	content, err := json.Marshal(map[string]any{"retcode": "000000", "retmsg": "ok", "msg": []any{map[string]string{
		"_method_": "SendMsg", "action": "0", "msgtype": "2", "ct": phrase, "uid": strconv.FormatInt(uid, 10),
		"uname": name, "uhead": avatar, "role": "10", "usertype": "30", "isAnchor": "0",
	}}})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"type": "message", "data": im.Message{
		ID: id, ClientMessageID: id, ConversationID: room, SenderUserID: uid, SenderName: name, SenderAvatar: avatar,
		MessageType: 1, TextContent: string(content), CreatedAt: now.UnixMilli(), Metadata: map[string]any{"kind": "live_bot"},
	}})
}
