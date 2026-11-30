package admin

import (
	"database/sql"
	"net/http"

	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/internal/userlevel"
)

func (h *Handler) listRechargeLevels(w http.ResponseWriter, r *http.Request) {
	policy, err := userlevel.Read(r.Context(), h.db)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "读取等级规则失败")
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), policy)
}

func (h *Handler) saveRechargeLevels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(code int, msg string) { httpx.Error(w, httpx.RequestID(ctx), code, code, msg) }
	var policy userlevel.Policy
	if !decodeJSON(w, r, &policy) {
		return
	}
	if err := policy.Validate(); err != nil {
		fail(400, err.Error())
		return
	}
	tx, err := h.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		fail(500, "保存等级规则失败")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	before, err := userlevel.ReadForEdit(ctx, tx)
	if err != nil {
		fail(500, "读取等级规则失败")
		return
	}
	if before.Version != policy.Version {
		fail(409, "等级规则已被其他管理员修改，请刷新后重试")
		return
	}
	policy.Version++
	if err = policy.Apply(ctx, tx); err != nil {
		fail(500, "应用充值等级规则失败")
		return
	}
	if err = auditAdmin(ctx, tx, r, "user_level.rules.update", "vip_recharge_policy", 1, before, policy); err != nil {
		fail(500, "记录等级审计失败")
		return
	}
	if err = tx.Commit(); err != nil {
		fail(500, "提交等级规则失败，请刷新核对")
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), policy)
}
