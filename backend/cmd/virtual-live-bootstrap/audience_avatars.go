package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
	"github.com/zllyxr/live_claw/backend/internal/storage"
)

func importAudienceAvatars(ctx context.Context, db *sql.DB, objects *storage.Service, paths []string, logger *slog.Logger) error {
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		item, err := loadAvatar(path, "", liveaudience.AvatarPrefix)
		if err != nil {
			return fmt.Errorf("read audience photo %s: %w", filepath.Base(path), err)
		}
		if _, ok := seen[item.sha256]; ok {
			continue
		}
		if _, err = ensureAvatarAsset(ctx, db, objects, &item); err != nil {
			return fmt.Errorf("store audience photo %s: %w", filepath.Base(path), err)
		}
		seen[item.sha256] = struct{}{}
	}
	updated, err := liveaudience.AssignMissingAvatars(ctx, db)
	if err != nil {
		return err
	}
	logger.Info("audience photos ready", "photos", len(seen), "assigned", updated)
	return nil
}
