package admin

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-sql-driver/mysql"
	"github.com/zllyxr/live_claw/backend/internal/httpx"
)

type botSettings struct {
	IntervalMinutes int   `json:"interval_minutes"`
	Version         int64 `json:"version"`
}

type botPhrase struct {
	ID      int64  `json:"id,string"`
	Body    string `json:"body"`
	Enabled bool   `json:"enabled"`
	Version int64  `json:"version"`
}

func (h *Handler) getLiveBotSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var settings botSettings
	if err := h.db.QueryRowContext(ctx, "SELECT interval_minutes,version FROM live_bot_settings WHERE id=1").Scan(&settings.IntervalMinutes, &settings.Version); err != nil {
		httpx.Error(w, httpx.RequestID(ctx), 500, 500, "读取机器人发言间隔失败")
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), settings)
}

func (h *Handler) saveLiveBotSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var input botSettings
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.IntervalMinutes < 1 || input.IntervalMinutes > 1440 || input.Version < 1 {
		httpx.Error(w, httpx.RequestID(ctx), 400, 400, "请输入 1 至 1440 的整数分钟，并提供当前配置版本")
		return
	}
	fail := func() { httpx.Error(w, httpx.RequestID(ctx), 500, 500, "保存机器人发言间隔失败") }
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback()
	var before botSettings
	if err = tx.QueryRowContext(ctx, "SELECT interval_minutes,version FROM live_bot_settings WHERE id=1 FOR UPDATE").Scan(&before.IntervalMinutes, &before.Version); err != nil {
		fail()
		return
	}
	if input.Version != before.Version {
		httpx.Error(w, httpx.RequestID(ctx), 409, 409, "发言间隔已被修改，请刷新后重试")
		return
	}
	input.Version++
	if _, err = tx.ExecContext(ctx, "UPDATE live_bot_settings SET interval_minutes=?, version=? WHERE id=1", input.IntervalMinutes, input.Version); err != nil {
		fail()
		return
	}
	if err = auditAdmin(ctx, tx, r, "live.bot.settings.update", "live_bot_settings", 1, before, input); err != nil {
		fail()
		return
	}
	if err = tx.Commit(); err != nil {
		fail()
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), input)
}

func (h *Handler) listLiveBotPhrases(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	params := r.URL.Query()
	page, size := pageParams(r)
	where := " WHERE body LIKE ?"
	args := []any{"%" + escapeLike(strings.TrimSpace(params.Get("q"))) + "%"}
	if enabled := params.Get("enabled"); enabled != "" {
		if enabled != "0" && enabled != "1" {
			httpx.Error(w, httpx.RequestID(ctx), 400, 400, "无效的话术状态")
			return
		}
		where += " AND enabled=?"
		args = append(args, enabled == "1")
	}
	fail := func() { httpx.Error(w, httpx.RequestID(ctx), 500, 500, "读取话术模板失败") }
	var total int64
	if err := h.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM live_bot_phrases"+where, args...).Scan(&total); err != nil {
		fail()
		return
	}
	rows, err := h.db.QueryContext(ctx, "SELECT id,body,enabled,version FROM live_bot_phrases"+where+" ORDER BY id DESC LIMIT ? OFFSET ?", append(args, size, (page-1)*size)...)
	if err != nil {
		fail()
		return
	}
	defer rows.Close()
	items := make([]botPhrase, 0, size)
	for rows.Next() {
		var p botPhrase
		if err = rows.Scan(&p.ID, &p.Body, &p.Enabled, &p.Version); err != nil {
			fail()
			return
		}
		items = append(items, p)
	}
	if rows.Err() != nil {
		fail()
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), map[string]any{"items": items, "page": page, "page_size": size, "total": total, "has_more": int64(page*size) < total})
}

func (h *Handler) saveLiveBotPhrase(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var input struct {
		Body    string `json:"body"`
		Enabled *bool  `json:"enabled"`
		Version int64  `json:"version"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Body = strings.TrimSpace(input.Body)
	if input.Body == "" || utf8.RuneCountInString(input.Body) > 120 || input.Enabled == nil {
		httpx.Error(w, httpx.RequestID(ctx), 400, 400, "请填写 1 至 120 个字的话术，并选择状态")
		return
	}
	phrase := botPhrase{Body: input.Body, Enabled: *input.Enabled, Version: 1}
	creating := r.PathValue("id") == ""
	if !creating {
		id, err := positivePathID(r)
		if err != nil || input.Version < 1 {
			httpx.Error(w, httpx.RequestID(ctx), 400, 400, "无效的话术编号或版本")
			return
		}
		phrase.ID = id
	}
	fail := func() { httpx.Error(w, httpx.RequestID(ctx), 500, 500, "保存话术模板失败") }
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback()
	var before *botPhrase
	if creating {
		var result sql.Result
		result, err = tx.ExecContext(ctx, "INSERT INTO live_bot_phrases(body,enabled) VALUES(?,?)", phrase.Body, phrase.Enabled)
		if err == nil {
			phrase.ID, err = result.LastInsertId()
		}
	} else {
		old := botPhrase{ID: phrase.ID}
		err = tx.QueryRowContext(ctx, "SELECT body,enabled,version FROM live_bot_phrases WHERE id=? FOR UPDATE", phrase.ID).Scan(&old.Body, &old.Enabled, &old.Version)
		if errors.Is(err, sql.ErrNoRows) {
			httpx.Error(w, httpx.RequestID(ctx), 404, 404, "话术不存在")
			return
		}
		if err != nil {
			fail()
			return
		}
		if input.Version != old.Version {
			httpx.Error(w, httpx.RequestID(ctx), 409, 409, "话术已被修改，请刷新后重试")
			return
		}
		before = &old
		phrase.Version = old.Version + 1
		_, err = tx.ExecContext(ctx, "UPDATE live_bot_phrases SET body=?,enabled=?,version=? WHERE id=?", phrase.Body, phrase.Enabled, phrase.Version, phrase.ID)
	}
	var dup *mysql.MySQLError
	if errors.As(err, &dup) && dup.Number == 1062 {
		httpx.Error(w, httpx.RequestID(ctx), 409, 409, "这条话术已存在")
		return
	}
	if err != nil {
		fail()
		return
	}
	if err = auditAdmin(ctx, tx, r, "live.bot.phrase.save", "live_bot_phrase", strconv.FormatInt(phrase.ID, 10), before, phrase); err != nil {
		fail()
		return
	}
	if err = tx.Commit(); err != nil {
		fail()
		return
	}
	httpx.OK(w, httpx.RequestID(ctx), phrase)
}
