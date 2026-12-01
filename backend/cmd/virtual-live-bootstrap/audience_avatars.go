package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"

	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
	"github.com/zllyxr/live_claw/backend/internal/storage"
)

func importAudienceAvatars(ctx context.Context, db *sql.DB, objects *storage.Service, paths []string, replace bool, logger *slog.Logger) error {
	seen := make(map[string]int64, len(paths))
	for _, path := range paths {
		item, err := loadAvatar(path, "", liveaudience.AvatarPrefix)
		if err != nil {
			return fmt.Errorf("read audience photo %s: %w", filepath.Base(path), err)
		}
		if _, ok := seen[item.sha256]; ok {
			continue
		}
		id, err := ensureAvatarAsset(ctx, db, objects, &item)
		if err != nil {
			return fmt.Errorf("store audience photo %s: %w", filepath.Base(path), err)
		}
		seen[item.sha256] = id
	}
	var updated int64
	var err error
	if replace {
		ids := make([]int64, 0, len(seen))
		for _, id := range seen {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		updated, err = replaceAudiencePhotos(ctx, db, ids)
	} else {
		updated, err = liveaudience.AssignMissingAvatars(ctx, db)
	}
	if err != nil {
		return err
	}
	logger.Info("audience photos ready", "photos", len(seen), "assigned", updated)
	return nil
}

// Assign only after every file is available. Repeating the same import preserves each seat's photo.
func replaceAudiencePhotos(ctx context.Context, db *sql.DB, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, fmt.Errorf("no audience photos supplied")
	}
	// Expand the catalogue by seat so MySQL can use both primary keys during the update.
	bySeat := make([]int64, liveaudience.PoolSize)
	for i := range bySeat {
		bySeat[i] = ids[i%len(ids)]
	}
	catalogue, err := json.Marshal(bySeat)
	if err != nil {
		return 0, err
	}
	result, err := db.ExecContext(ctx, `UPDATE JSON_TABLE(?, '$[*]' COLUMNS(seat FOR ORDINALITY, id BIGINT PATH '$')) photo
		STRAIGHT_JOIN live_audience_pool p ON p.seat=photo.seat
		STRAIGHT_JOIN users u ON u.id=p.user_id
		SET u.avatar_asset_id=photo.id
		WHERE u.is_virtual=1 AND u.avatar_asset_id<>photo.id`, string(catalogue))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
