package admin

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"github.com/zllyxr/live_claw/backend/internal/httpx"
)

func (h *Handler) revealUserTransactionPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	userID, ok := parseAdminUserID(w, r)
	if !ok {
		return
	}
	var request struct {
		AdminPassword string `json:"admin_password"`
	}
	if !decodeLimitedJSON(w, r, &request, 2048) {
		return
	}
	if request.AdminPassword == "" || len(request.AdminPassword) > 512 {
		httpx.Error(w, httpx.RequestID(r.Context()), 400, 400, "请输入当前管理员密码")
		return
	}
	adminUser, ok := adminFromRequest(r)
	if !ok {
		httpx.Error(w, httpx.RequestID(r.Context()), 401, 401, "请重新登录")
		return
	}
	fail := func() { httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "查看交易密码失败") }
	tx, err := h.db.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback() //nolint:errcheck
	// Serialize reauthentication attempts across sessions and server instances.
	// Verify inside this transaction so a concurrent password reset cannot race it.
	var hash string
	var status int
	err = tx.QueryRowContext(r.Context(), "SELECT password_hash,status FROM admin_users WHERE id=? FOR UPDATE", adminUser.ID).Scan(&hash, &status)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != 1) {
		httpx.Error(w, httpx.RequestID(r.Context()), 401, 401, "请重新登录")
		return
	}
	if err != nil {
		fail()
		return
	}
	var failures int
	err = tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM audit_logs
 WHERE actor_type=1 AND actor_id=? AND action='user.transaction_password.reauth_failed'
 AND created_at>CURRENT_TIMESTAMP(3)-INTERVAL 15 MINUTE`, adminUser.ID).Scan(&failures)
	if err != nil {
		fail()
		return
	}
	limited := func() {
		w.Header().Set("Retry-After", "900")
		httpx.Error(w, httpx.RequestID(r.Context()), 429, 429, "管理员密码尝试过多，请15分钟后再试")
	}
	if failures >= 5 {
		limited()
		return
	}
	valid := adminauth.VerifyPassword(hash, request.AdminPassword)
	request.AdminPassword = ""
	if !valid {
		if err = auditAdmin(r.Context(), tx, r, "user.transaction_password.reauth_failed", "user", userID, nil, nil); err != nil {
			fail()
			return
		}
		if err = tx.Commit(); err != nil {
			fail()
			return
		}
		if failures+1 >= 5 {
			limited()
		} else {
			httpx.Error(w, httpx.RequestID(r.Context()), 403, 403, "当前管理员密码错误")
		}
		return
	}
	var password sql.NullString
	var legacy bool
	err = tx.QueryRowContext(r.Context(), "SELECT withdraw_password,withdraw_pin_hash IS NOT NULL FROM users WHERE id=?", userID).Scan(&password, &legacy)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, httpx.RequestID(r.Context()), 404, 404, "用户不存在")
		return
	}
	if err != nil {
		fail()
		return
	}
	if !password.Valid {
		message := "用户尚未设置交易密码"
		if legacy {
			message = "旧交易密码尚未迁移，需用户成功验证或修改后才能查看"
		}
		httpx.Error(w, httpx.RequestID(r.Context()), 409, 409, message)
		return
	}
	// Never include either password in the audit event. Fail closed if it cannot be saved.
	if err = auditAdmin(r.Context(), tx, r, "user.transaction_password.reveal", "user", userID, nil, map[string]bool{"revealed": true}); err != nil {
		fail()
		return
	}
	if err = tx.Commit(); err != nil {
		fail()
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]string{"user_id": apiDecimalID(userID), "password": password.String})
}
