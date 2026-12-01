package admin

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
)

func (h *Handler) generateLiveAudience(w http.ResponseWriter, r *http.Request) {
	if err := h.ensureLiveAudience(r); err != nil {
		slog.Error("initialize live audience", "error", err)
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "生成观众账号失败")
		return
	}
	if err := liveaudience.Reconcile(r.Context(), h.db); err != nil {
		slog.Error("allocate live audience", "error", err)
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "观众池已生成，房间分配将自动重试")
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]any{"pool_size": liveaudience.PoolSize})
}

func (h *Handler) ensureLiveAudience(r *http.Request) error {
	ctx := r.Context()
	tx, err := h.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize this one-time operation across all admin instances.
	var permission string
	if err = tx.QueryRowContext(ctx, "SELECT permission_key FROM admin_permissions WHERE permission_key='live.write' FOR UPDATE").Scan(&permission); err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM live_audience_pool").Scan(&count); err != nil {
		return err
	}
	if count != 0 && count != liveaudience.PoolSize {
		return errors.New("unexpected partial live audience pool")
	}
	names, err := liveaudience.Nicknames()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(names)
	if err != nil {
		return err
	}
	const catalogue = `JSON_TABLE(?, '$[*]' COLUMNS(n FOR ORDINALITY, nickname VARCHAR(100) PATH '$')) names`
	if count == liveaudience.PoolSize {
		// Match the original generator exactly so a staff-edited nickname survives retries.
		result, err := tx.ExecContext(ctx, `UPDATE `+catalogue+`
			JOIN users u ON u.country_code='86' AND u.username=CONCAT('live_viewer_',LPAD(names.n,5,'0'))
			JOIN live_audience_pool p ON p.user_id=u.id
			SET u.nickname=names.nickname
			WHERE u.is_virtual=1 AND BINARY u.nickname=CONCAT(
				ELT(1+MOD(names.n-1,12),'云帆','山月','星河','海盐','青禾','松风','晨露','落霞','晴川','流萤','初雪','溪石'),LPAD(names.n,5,'0'))`, string(encoded))
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed > 0 {
			if err := auditAdmin(ctx, tx, r, "live.audience.rename", "live_audience_pool", 1, nil, map[string]int64{"renamed": changed}); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	// An unparseable password marker makes these display-only identities inaccessible to login.
	_, err = tx.ExecContext(ctx, `INSERT INTO users(country_code,username,password_hash,nickname,is_virtual)
		SELECT '86',CONCAT('live_viewer_',LPAD(names.n,5,'0')),'!live-audience',names.nickname,1 FROM `+catalogue, string(encoded))
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO live_audience_pool(seat,user_id)
 SELECT ROW_NUMBER() OVER (ORDER BY RAND(),id),id FROM users
 WHERE country_code='86' AND username REGEXP '^live_viewer_[0-9]{5}$' AND password_hash='!live-audience' AND is_virtual=1`)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != liveaudience.PoolSize {
		return fmt.Errorf("unexpected audience size %d", n)
	}
	if _, err = liveaudience.AssignMissingAvatars(ctx, tx); err != nil {
		return err
	}
	if err = auditAdmin(ctx, tx, r, "live.audience.generate", "live_audience_pool", 1, nil, map[string]int{"created": liveaudience.PoolSize}); err != nil {
		return err
	}
	return tx.Commit()
}
