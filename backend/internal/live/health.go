package live

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/home"
	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
)

const confirmationDelay = 15 * time.Second
const awaitingConfirmation = "服务器拉流失败，等待复核"

// Record only an observation of the same online room and profile that we probed.
func (s *Service) recordProbe(ctx context.Context, room Room, source Source, probeErr error) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var previous int
	var previousReason string
	var afterApproval bool
	var elapsedMicros int64
	err = tx.QueryRowContext(ctx, `
		SELECT p.last_resolve_status,p.last_resolve_error,
          (p.verified_at IS NULL OR p.last_resolved_at >= p.verified_at) IS TRUE,COALESCE(TIMESTAMPDIFF(MICROSECOND,p.last_resolved_at,CURRENT_TIMESTAMP(3)),-1)
		FROM live_rooms r JOIN douyin_room_profiles p ON p.live_room_id=r.id
		WHERE r.id=? AND r.host_user_id=? AND r.provider=? AND r.provider_room_id=? AND r.status=1
		  AND r.updated_at=? AND p.updated_at=? AND p.verify_status=1 AND p.last_resolve_status=?
		FOR UPDATE`, room.ID, room.HostUserID, room.Provider, room.ProviderRoomID, room.updatedAt, room.profileUpdatedAt, room.resolveStatus).Scan(&previous, &previousReason, &afterApproval, &elapsedMicros)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	confirming := previous == 2 && previousReason == awaitingConfirmation && afterApproval
	offline := probeErr != nil && confirming && elapsedMicros >= confirmationDelay.Microseconds()
	if probeErr == nil {
		_, err = tx.ExecContext(ctx, `UPDATE douyin_room_profiles SET resolution=?,stream_format=?,last_resolve_status=1,
			last_resolve_error='',last_resolved_at=CURRENT_TIMESTAMP(3) WHERE live_room_id=?`, source.Resolution, source.Format, room.ID)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE live_rooms SET last_seen_at=CURRENT_TIMESTAMP(3) WHERE id=?`, room.ID)
		}
	} else {
		if confirming && elapsedMicros >= 0 && !offline {
			// Keep the time of the first failure despite concurrent viewers retrying.
			return true, nil
		}
		reason := awaitingConfirmation
		if offline {
			reason = "连续拉流失败，已自动下线"
		}
		_, err = tx.ExecContext(ctx, `UPDATE douyin_room_profiles SET last_resolve_status=2,last_resolve_error=?,
			last_resolved_at=CURRENT_TIMESTAMP(3) WHERE live_room_id=?`, reason, room.ID)
		if err == nil && offline {
			_, err = tx.ExecContext(ctx, `UPDATE live_rooms SET status=0 WHERE id=?`, room.ID)
			if err == nil {
				err = liveaudience.SyncRoom(ctx, tx, room.ID, false)
			}
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE im_conversations SET status=0 WHERE id=? AND conversation_type=3`, room.RoomNo)
			}
		}
	}
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	if offline {
		if s.redis != nil {
			_ = s.redis.Del(ctx, sourceCacheKey(room), home.LiveRoomCacheKey, home.LiveRoomCacheKey+":stale").Err()
		}
		slog.Info("live room automatically offline", "room_id", room.ID)
		return true, ErrRoomNotFound
	}
	return true, nil
}

// Monitor rechecks approved online sources even when there are no viewers.
func (s *Service) Monitor(ctx context.Context, logger *slog.Logger) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var nextAudienceCheck time.Time
	for ctx.Err() == nil {
		if !time.Now().Before(nextAudienceCheck) {
			if err := liveaudience.Reconcile(ctx, s.db); err != nil && ctx.Err() == nil {
				logger.Error("refresh live audience", "error", err)
			}
			nextAudienceCheck = time.Now().Add(30 * time.Second)
		}
		if err := s.checkDueRooms(ctx, logger); err != nil && ctx.Err() == nil {
			logger.Error("select live sources for verification", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) checkDueRooms(ctx context.Context, logger *slog.Logger) error {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.host_user_id,r.room_no FROM live_rooms r
		JOIN douyin_room_profiles p ON p.live_room_id=r.id AND p.verify_status=1
		JOIN users u ON u.id=r.host_user_id AND u.status=1
		WHERE r.provider IN ('douyin','xvlive','stripchat') AND r.status=1 AND (p.last_resolved_at IS NULL
		  OR p.last_resolved_at<=CURRENT_TIMESTAMP(3) - INTERVAL 60 SECOND
		  OR (p.last_resolve_status=2 AND p.last_resolved_at<=TIMESTAMPADD(MICROSECOND,-?,CURRENT_TIMESTAMP(3))))
		ORDER BY p.last_resolved_at,r.id LIMIT 12`, confirmationDelay.Microseconds())
	if err != nil {
		return err
	}
	type target struct {
		host   int64
		roomNo string
	}
	var due []target
	defer rows.Close()
	for rows.Next() {
		var item target
		if err = rows.Scan(&item.host, &item.roomNo); err != nil {
			return err
		}
		due = append(due, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	var workers sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, item := range due {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			_, err := s.Resolve(ctx, item.host, item.roomNo, true)
			if err != nil && ctx.Err() == nil && !errors.Is(err, ErrSourceUnavailable) && !errors.Is(err, ErrRoomNotFound) {
				logger.Error("verify live room", "error", err)
			}
		}()
	}
	workers.Wait()
	return ctx.Err()
}
