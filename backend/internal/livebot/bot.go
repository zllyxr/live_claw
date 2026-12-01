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
	"strings"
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
    -- Retry a late send on this same schedule. After a speed/roster change
    -- keep the new room phase instead of inheriting the old burst of sends.
    if tonumber(redis.call('GET',KEYS[4])) == tonumber(ARGV[5]) - tonumber(ARGV[4]) then return wait end
    return 0
  end
end
if redis.call('HSETNX',KEYS[1],ARGV[1],1)==0 then return 0 end
redis.call('EXPIRE',KEYS[1],125)
redis.call('SET',KEYS[3],ARGV[3],'EX',86460)
redis.call('SET',KEYS[4],ARGV[5],'EX',86460)
redis.call('PUBLISH',KEYS[2],ARGV[2])
return 0`

type Bot struct {
	db              *sql.DB
	cache           *redis.Client
	phrases         []string
	refreshAt       time.Time
	intervalMinutes int64
	retries         map[int64]delayedSend // Only accounts whose previous publication arrived late.
	decks           map[string][]int
	minute          int64
}

type delayedSend struct {
	room               string
	scheduled, retryAt int64
}

func New(db *sql.DB, cache *redis.Client) *Bot {
	return &Bot{db: db, cache: cache, retries: make(map[int64]delayedSend)}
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
	if b.intervalMinutes != interval {
		clear(b.retries)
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
	period := b.intervalMinutes * 60
	endSlot := now.Unix() % period
	startSlot := endSlot - now.Unix()%60 + start
	args := []any{period, startSlot, endSlot}
	retryFilter := ""
	for uid, retry := range b.retries {
		if retry.retryAt <= now.Unix() {
			args = append(args, uid)
		}
	}
	if len(args) > 3 {
		retryFilter = " OR s.user_id IN (?" + strings.Repeat(",?", len(args)-4) + ")"
	}
	// Rank the assigned accounts within each broadcast. Their positions span the
	// entire configured interval even when the room was already online at a speed change.
	rows, err := b.db.QueryContext(ctx, `
WITH roster AS (
    SELECT r.room_no,r.id AS room_id,p.user_id,
           ROW_NUMBER() OVER (PARTITION BY r.id ORDER BY p.seat) - 1 AS room_position,
           COUNT(*) OVER (PARTITION BY r.id) AS room_size
    FROM live_audience_pool p JOIN live_rooms r ON r.id=p.room_id AND r.status=1
    JOIN users u ON u.id=p.user_id AND u.status=1 AND u.is_virtual=1 AND u.id<>r.host_user_id
), slots AS (
    SELECT room_no,room_id,user_id,(room_position * ?) DIV room_size AS slot FROM roster
)
SELECT s.slot,s.room_no,u.id,COALESCE(NULLIF(u.nickname,''),u.username),
       COALESCE(CONCAT('/',a.bucket,'/',a.object_key),'')
FROM slots s JOIN users u ON u.id=s.user_id
LEFT JOIN media_assets a ON a.id=u.avatar_asset_id AND a.status=1
LEFT JOIN im_conversation_members m ON m.conversation_id=s.room_no AND m.user_id=u.id
LEFT JOIN im_groups g ON g.conversation_id=s.room_no
WHERE (s.slot BETWEEN ? AND ?`+retryFilter+`)
  AND (m.user_id IS NULL OR (m.member_status=1 AND (m.mute_until IS NULL OR m.mute_until<=NOW(3))))
  AND COALESCE(g.all_muted,0)=0
  AND NOT COALESCE((SELECT action_type='mute' AND (expires_at IS NULL OR expires_at>NOW(3))
      FROM live_moderation_actions WHERE live_room_id=s.room_id AND target_user_id=u.id
      AND action_type IN ('mute','unmute') ORDER BY id DESC LIMIT 1),0)
  AND NOT COALESCE((SELECT action_type IN ('kick','ban') AND (expires_at IS NULL OR expires_at>NOW(3))
      FROM live_moderation_actions WHERE live_room_id=s.room_id AND target_user_id=u.id
      AND action_type IN ('kick','ban','unban') ORDER BY id DESC LIMIT 1),0)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	pipe := b.cache.Pipeline()
	type pendingSlot struct {
		uid       int64
		room      string
		scheduled int64
		result    *redis.Cmd
	}
	var checks []pendingSlot
	key := "livebot:sent:" + strconv.FormatInt(minute, 10)
	for rows.Next() {
		var room, name, avatar string
		var slot, uid int64
		if err = rows.Scan(&slot, &room, &uid, &name, &avatar); err != nil {
			return err
		}
		scheduled := now.Unix() - endSlot + slot
		if slot < startSlot || slot > endSlot {
			retry := b.retries[uid]
			if retry.room != room || retry.scheduled%period != slot || now.Unix()-retry.scheduled >= period {
				continue
			}
			scheduled = retry.scheduled
		}
		body, err := chat(room, uid, name, avatar, b.phrase(room), now)
		if err != nil {
			return err
		}
		suffix := strconv.FormatInt(uid, 10)
		keys := []string{key, im.LiveRoomChannel(room), "livebot:last:" + suffix, "livebot:scheduled:" + suffix}
		result := pipe.Eval(ctx, publishOnce, keys, uid, body, now.Unix(), period, scheduled)
		checks = append(checks, pendingSlot{uid, room, scheduled, result})
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if pipe.Len() > 0 {
		if _, err = pipe.Exec(ctx); err != nil {
			return err
		}
	}
	for uid, retry := range b.retries {
		if retry.retryAt <= now.Unix() {
			delete(b.retries, uid)
		}
	}
	for _, check := range checks {
		wait, err := check.result.Int64()
		if err != nil {
			return err
		}
		if wait > 0 {
			b.retries[check.uid] = delayedSend{room: check.room, scheduled: check.scheduled, retryAt: now.Unix() + wait}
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
