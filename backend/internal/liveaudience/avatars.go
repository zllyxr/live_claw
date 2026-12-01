package liveaudience

import (
	"context"
	"database/sql"

	"github.com/zllyxr/live_claw/backend/internal/storage"
)

const AvatarPrefix = "audience/avatars/"

// Pool seats are issued in random runs at room opening, so adjacent seats use
// different photos. Preserve the photo when an account moves between rooms.
func AssignMissingAvatars(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}) (int64, error) {
	result, err := db.ExecContext(ctx, `WITH photos AS (
  SELECT id,ROW_NUMBER() OVER (ORDER BY object_key) AS seq,COUNT(*) OVER () AS total
  FROM media_assets WHERE bucket=? AND owner_user_id=0 AND status=1 AND media_type='image' AND object_key LIKE ?
 )
 UPDATE users u JOIN live_audience_pool p ON p.user_id=u.id
 JOIN photos ON photos.seq=1+MOD(p.seat-1,photos.total)
 SET u.avatar_asset_id=photos.id
 WHERE u.is_virtual=1 AND u.avatar_asset_id=0`, storage.PublicBucket, AvatarPrefix+"%")
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
