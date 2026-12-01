package admin

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/httpx"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/live"
	"github.com/zllyxr/live_claw/backend/internal/liveaudience"
)

var providerRoomIDPattern = regexp.MustCompile(`^[0-9A-Za-z_-]{3,128}$`)

const defaultLiveCategory = "聊天"

type liveHostProfile struct {
	ID        int64
	Username  string
	Nickname  string
	AvatarURL string
	CoverURL  string
	IsVirtual bool
}

func (host liveHostProfile) title() string {
	return host.Nickname + "的直播间"
}

func (h *Handler) listLiveRooms(w http.ResponseWriter, r *http.Request) {
	page, pageSize := pageParams(r)
	status := -1
	if rawStatus := strings.TrimSpace(r.URL.Query().Get("status")); rawStatus != "" {
		status, _ = strconv.Atoi(rawStatus)
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	like := "%" + escapeLike(keyword) + "%"
	admin, _ := adminFromRequest(r)
	allProviders := hasPermission(admin, "live.read")
	filterArguments := []any{
		allProviders, hasPermission(admin, "live.rooms.xvlive"), hasPermission(admin, "live.rooms.stripchat"),
		status, status, keyword,
		like, like, like, like, like, like, like, like, like,
	}
	const roomFilter = `
		FROM live_rooms room
		LEFT JOIN users user ON user.id=room.host_user_id
		LEFT JOIN douyin_room_profiles profile ON profile.live_room_id=room.id
		WHERE (? OR room.provider='douyin' OR (? AND room.provider='xvlive') OR (? AND room.provider='stripchat'))
		  AND (? < 0 OR room.status=?)
		  AND (?='' OR room.room_no LIKE ? OR room.title LIKE ?
		       OR CONVERT(room.provider USING utf8mb4) COLLATE utf8mb4_bin LIKE ? OR LOWER(CONVERT(room.provider_room_id USING utf8mb4)) COLLATE utf8mb4_bin LIKE LOWER(?) OR profile.nickname LIKE ?
		       OR CAST(room.host_user_id AS CHAR) LIKE ? OR user.username LIKE ?
		       OR user.nickname LIKE ? OR profile.unique_id LIKE ?)`
	var total int64
	if err := h.db.QueryRowContext(r.Context(), `
		SELECT COUNT(*)`+roomFilter,
		filterArguments...,
	).Scan(&total); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取直播间失败")
		return
	}
	rows, err := h.db.QueryContext(r.Context(), `
		SELECT room.id,room.room_no,room.host_user_id,
		       COALESCE(NULLIF(user.nickname,''),user.username),
		       COALESCE(user.username,''),COALESCE(user.is_virtual,0),
		       room.title,room.category,
		       room.provider,room.provider_room_id,room.provider_page,room.status,room.sort_order,
		       room.last_seen_at,room.created_at,
		       COALESCE(profile.nickname,''),COALESCE(profile.unique_id,''),
		       COALESCE(profile.avatar_url,''),COALESCE(profile.cover_url,''),
		       COALESCE(profile.resolution,''),COALESCE(profile.stream_format,''),
		       COALESCE(profile.verify_status,0),COALESCE(profile.last_resolve_status,0),
		       COALESCE(profile.last_resolve_error,''),profile.last_resolved_at, `+liveaudience.Counts+roomFilter+`
		ORDER BY room.sort_order DESC,room.id DESC
		LIMIT ? OFFSET ?`,
		append(filterArguments, pageSize, (page-1)*pageSize)...,
	)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取直播间失败")
		return
	}
	defer rows.Close()
	items := make([]map[string]any, 0, pageSize)
	for rows.Next() {
		var id, hostUserID int64
		var roomNo, hostName, hostUsername, title, category, provider, providerRoomID, providerPage string
		var nickname, uniqueID, avatarURL, coverURL, resolution, streamFormat, resolveError string
		var virtualViewers, realViewers int
		var hostVirtual, statusValue, sortOrder, verifyStatus, resolveStatus int
		var lastSeen, lastResolved sql.NullTime
		var createdAt time.Time
		if err = rows.Scan(
			&id, &roomNo, &hostUserID, &hostName, &hostUsername, &hostVirtual, &title, &category,
			&provider, &providerRoomID, &providerPage, &statusValue, &sortOrder,
			&lastSeen, &createdAt, &nickname, &uniqueID, &avatarURL, &coverURL,
			&resolution, &streamFormat, &verifyStatus, &resolveStatus, &resolveError, &lastResolved, &virtualViewers, &realViewers,
		); err != nil {
			httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取直播间失败")
			return
		}
		items = append(items, map[string]any{
			"id": strconv.FormatInt(id, 10), "room_no": roomNo,
			"host_user_id": strconv.FormatInt(hostUserID, 10), "host_name": hostName,
			"host_username": hostUsername, "host_is_virtual": hostVirtual == 1,
			"title": title, "category": category, "provider": provider,
			"provider_room_id": providerRoomID, "provider_page": providerPage,
			"status": statusValue, "sort_order": sortOrder, "last_seen_at": nullTime(lastSeen),
			"created_at": createdAt.Unix(), "nickname": nickname, "unique_id": uniqueID,
			"avatar_url": avatarURL, "cover_url": coverURL, "resolution": resolution,
			"stream_format": streamFormat, "verify_status": verifyStatus,
			"last_resolve_status": resolveStatus, "last_resolve_error": resolveError,
			"last_resolved_at": nullTime(lastResolved), "virtual_viewers": virtualViewers, "real_viewers": realViewers,
		})
	}
	if err = rows.Err(); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取直播间失败")
		return
	}
	var poolSize int
	if err = h.db.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM live_audience_pool").Scan(&poolSize); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "读取观众池失败")
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]any{
		"audience_pool_size": poolSize,
		"page":               page, "page_size": pageSize, "total": total,
		"has_more": int64(page)*int64(pageSize) < total,
		"items":    items, "provider": "douyin",
	})
}

func (h *Handler) listLiveHosts(w http.ResponseWriter, r *http.Request) {
	page, pageSize := pageParams(r)
	keyword := strings.TrimSpace(r.URL.Query().Get("q"))
	like := "%" + escapeLike(keyword) + "%"
	keywordID, _ := strconv.ParseInt(keyword, 10, 64)
	queryArguments := []any{keyword, like, like, keywordID, keywordID}

	var total int64
	if err := h.db.QueryRowContext(r.Context(), `
		SELECT COUNT(*)
		FROM users app_user
		WHERE app_user.status=1 AND NOT EXISTS(SELECT 1 FROM live_audience_pool a WHERE a.user_id=app_user.id)
		  AND (?='' OR app_user.username LIKE ? OR app_user.nickname LIKE ?
		       OR (? > 0 AND app_user.id=?))`,
		queryArguments...,
	).Scan(&total); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}

	rows, err := h.db.QueryContext(r.Context(), `
		SELECT app_user.id,app_user.username,
		       COALESCE(NULLIF(app_user.nickname,''),app_user.username),app_user.is_virtual,
		       COALESCE(avatar.bucket,''),COALESCE(avatar.object_key,''),
		       COALESCE(background.bucket,''),COALESCE(background.object_key,'')
		FROM users app_user
		LEFT JOIN media_assets avatar
		  ON avatar.id=app_user.avatar_asset_id AND avatar.status=1
		LEFT JOIN media_assets background
		  ON background.id=app_user.background_asset_id AND background.status=1
		WHERE app_user.status=1 AND NOT EXISTS(SELECT 1 FROM live_audience_pool a WHERE a.user_id=app_user.id)
		  AND (?='' OR app_user.username LIKE ? OR app_user.nickname LIKE ?
		       OR (? > 0 AND app_user.id=?))
		ORDER BY app_user.is_virtual DESC,app_user.created_at DESC,app_user.id DESC
		LIMIT ? OFFSET ?`,
		append(queryArguments, pageSize, (page-1)*pageSize)...,
	)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}
	defer rows.Close()

	items := make([]map[string]any, 0, pageSize)
	for rows.Next() {
		var host liveHostProfile
		var virtual int
		var avatarBucket, avatarKey, backgroundBucket, backgroundKey string
		if err = rows.Scan(
			&host.ID, &host.Username, &host.Nickname, &virtual,
			&avatarBucket, &avatarKey, &backgroundBucket, &backgroundKey,
		); err != nil {
			httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
			return
		}
		host.IsVirtual = virtual == 1
		host.AvatarURL = h.mediaAssetURL(avatarBucket, avatarKey)
		host.CoverURL = h.mediaAssetURL(backgroundBucket, backgroundKey)
		if host.CoverURL == "" {
			host.CoverURL = host.AvatarURL
		}
		items = append(items, map[string]any{
			"id": strconv.FormatInt(host.ID, 10), "username": host.Username,
			"nickname": host.Nickname, "avatar_url": host.AvatarURL,
			"cover_url": host.CoverURL, "title": host.title(), "is_virtual": host.IsVirtual,
		})
	}
	if err = rows.Err(); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]any{
		"page": page, "page_size": pageSize, "total": total,
		"has_more": int64(page*pageSize) < total, "items": items,
	})
}

func (h *Handler) createLiveRoom(w http.ResponseWriter, r *http.Request) {
	var request struct {
		SaveIfOffline  bool   `json:"save_if_offline"`
		Publish        bool   `json:"publish"`
		DirectHLS      string `json:"direct_hls_url"`
		Provider       string `json:"provider"`
		HostUserID     string `json:"host_user_id"`
		ProviderRoomID string `json:"provider_room_id"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	hostUserID, err := positiveDecimalID(request.HostUserID)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "主播用户编号无效")
		return
	}
	provider := request.Provider
	if provider == "" {
		provider = live.Douyin
	}
	if !canManageLiveProvider(r, provider) {
		httpx.Error(w, httpx.RequestID(r.Context()), 403, 403, "无权管理该直播来源")
		return
	}
	canonicalPage, providerRoomID, err := normalizeProviderRoom(provider, request.ProviderRoomID)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, invalidProviderRoom(provider))
		return
	}
	host, err := h.enabledLiveHost(r.Context(), hostUserID)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "主播用户不存在或已停用")
		return
	}
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}
	directHLS := strings.TrimSpace(request.DirectHLS)
	if provider != live.Stripchat && directHLS != "" {
		httpx.Error(w, httpx.RequestID(r.Context()), 400, 400, "该来源不接受直拉地址")
		return
	}
	var exists bool
	if err = h.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM live_rooms WHERE provider=? AND provider_room_id=?)", provider, providerRoomID).Scan(&exists); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "查询来源房间失败")
		return
	}
	if exists {
		httpx.Error(w, httpx.RequestID(r.Context()), 409, 409, "该来源房间已添加，可在直播间列表搜索房间号或用户名后编辑上线")
		return
	}
	// A source listing can be saved before its direct stream is supplied.
	status, probe := 0, "pending"
	var verifiedAt, probedAt *time.Time
	var probeStatus int
	var probeMessage string
	var verifierID int64
	var source live.Source
	if provider != live.Stripchat || directHLS != "" || request.Publish {
		source, err = h.probeRoom(r.Context(), provider, providerRoomID, directHLS)
		now := time.Now().UTC()
		probedAt = &now
		if err != nil {
			if !request.SaveIfOffline || directHLS != "" || !errors.Is(err, live.ErrSourceUnavailable) {
				h.writeLiveProbeError(w, r, err)
				return
			}
			probeStatus, probe, probeMessage = 2, "failed", "未检测到可播放的公开直播流，开播后可在编辑中上线"
		} else {
			verifiedAt, verifierID = &now, adminID(r)
			status, probeStatus, probe = 1, 1, "passed"
		}
	}
	roomNo, err := idgen.New()
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "创建直播间失败")
		return
	}
	tx, err := h.db.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "创建直播间失败")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	host, err = h.enabledLiveHostWith(r.Context(), tx, hostUserID, true)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "主播用户不存在或已停用")
		return
	}
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}
	if status == 1 {
		hasOnlineRoom, err := liveHostHasOnlineRoom(r.Context(), tx, host.ID, 0)
		if err != nil {
			httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "检查主播直播状态失败")
			return
		}
		if hasOnlineRoom {
			httpx.Error(w, httpx.RequestID(r.Context()), http.StatusConflict, 409, "该主播已有在线直播间")
			return
		}
	}
	result, err := tx.ExecContext(r.Context(), `
		INSERT INTO live_rooms
			(room_no,host_user_id,title,category,provider,provider_room_id,provider_page,
			 status,sort_order,last_seen_at,direct_hls_url)
		VALUES(?,?,?,?,?,?,?,?,0,?,NULLIF(?,''))`,
		roomNo, host.ID, host.title(), defaultLiveCategory, provider,
		providerRoomID, canonicalPage, status, verifiedAt, directHLS,
	)
	if err != nil {
		var duplicate *mysqlDriver.MySQLError
		if errors.As(err, &duplicate) && duplicate.Number == 1062 {
			httpx.Error(w, httpx.RequestID(r.Context()), 409, 409, "该来源房间已添加，请在列表中编辑")
		} else {
			slog.Error("insert live room", "provider", provider, "error", err)
			httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "创建直播间失败")
		}
		return
	}
	liveRoomID, _ := result.LastInsertId()
	if status == 1 {
		if err = liveaudience.SyncRoom(r.Context(), tx, liveRoomID, true); err != nil {
			httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "分配直播间观众失败")
			return
		}
	}
	if _, err = tx.ExecContext(r.Context(), `
		INSERT INTO douyin_room_profiles
			(live_room_id,nickname,unique_id,avatar_url,cover_url,resolution,stream_format,
			 verify_status,verified_by,verified_at,last_resolve_status,last_resolve_error,last_resolved_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		liveRoomID, host.Nickname, host.Username, host.AvatarURL, host.CoverURL,
		source.Resolution, source.Format, status, verifierID, verifiedAt, probeStatus, probeMessage, probedAt,
	); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "创建直播间失败")
		return
	}
	if err = auditAdmin(
		r.Context(), tx, r, "live.room.create", "live_room", liveRoomID,
		nil, map[string]any{
			"provider": provider, "provider_room_id": providerRoomID,
			"host_user_id": host.ID, "title": host.title(), "probe": probe,
		},
	); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "记录直播审计失败")
		return
	}
	if err = tx.Commit(); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "创建直播间失败")
		return
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]any{
		"id": strconv.FormatInt(liveRoomID, 10), "room_no": roomNo,
		"host_user_id": strconv.FormatInt(host.ID, 10), "provider": provider,
		"provider_room_id": providerRoomID, "provider_page": canonicalPage,
		"title": host.title(), "nickname": host.Nickname,
		"avatar_url": host.AvatarURL, "cover_url": host.CoverURL,
		"resolution": source.Resolution, "stream_format": source.Format,
		"verify_status": status, "status": status, "last_resolve_error": probeMessage,
	})
}

func (h *Handler) updateLiveRoom(w http.ResponseWriter, r *http.Request) {
	roomID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || roomID < 1 {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "直播间编号无效")
		return
	}
	var request struct {
		DirectHLS      string `json:"direct_hls_url"`
		Provider       string `json:"provider"`
		HostUserID     string `json:"host_user_id"`
		ProviderRoomID string `json:"provider_room_id"`
		Status         int    `json:"status"`
		SortOrder      int    `json:"sort_order"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	requestedHostUserID, err := positiveDecimalID(request.HostUserID)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "主播用户编号无效")
		return
	}
	if request.Status < 0 || request.Status > 2 {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "直播间参数无效")
		return
	}
	var hostUserID int64
	var roomNo, provider, beforeProviderRoomID, beforeDirectHLS string
	var beforeStatus, beforeVerifyStatus int
	if err = h.db.QueryRowContext(r.Context(), `
		SELECT room.room_no,room.host_user_id,room.provider,room.provider_room_id,room.status,
		       COALESCE(profile.verify_status,0),COALESCE(room.direct_hls_url,'')
		FROM live_rooms room
		LEFT JOIN douyin_room_profiles profile ON profile.live_room_id=room.id
		WHERE room.id=?`,
		roomID,
	).Scan(
		&roomNo, &hostUserID, &provider, &beforeProviderRoomID, &beforeStatus, &beforeVerifyStatus, &beforeDirectHLS,
	); errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusNotFound, 404, "直播间不存在")
		return
	} else if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "更新直播间失败")
		return
	}
	if !canManageLiveProvider(r, provider) {
		httpx.Error(w, httpx.RequestID(r.Context()), 403, 403, "无权管理该直播来源")
		return
	}
	if request.Provider != "" && request.Provider != provider {
		httpx.Error(w, httpx.RequestID(r.Context()), 400, 400, "已有房间不能更改直播来源")
		return
	}
	canonicalPage, providerRoomID, err := normalizeProviderRoom(provider, request.ProviderRoomID)
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 400, 400, invalidProviderRoom(provider))
		return
	}
	host, err := h.enabledLiveHost(r.Context(), requestedHostUserID)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "主播用户不存在或已停用")
		return
	}
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}
	sourceChanged := providerRoomID != beforeProviderRoomID
	needsProbe := request.Status == 1
	directHLS := strings.TrimSpace(request.DirectHLS)
	if provider == live.Stripchat {
		if directHLS == "" && providerRoomID == beforeProviderRoomID {
			directHLS = beforeDirectHLS
		}
		needsProbe = request.Status == 1 || directHLS != "" && (requestedHostUserID != hostUserID || sourceChanged || beforeVerifyStatus != 1 || directHLS != beforeDirectHLS) ||
			beforeVerifyStatus == 1 && providerRoomID != beforeProviderRoomID
	} else if directHLS != "" {
		httpx.Error(w, httpx.RequestID(r.Context()), 400, 400, "该来源不接受直拉地址")
		return
	}
	var source live.Source
	if needsProbe {
		source, err = h.probeRoom(r.Context(), provider, providerRoomID, directHLS)
		if err != nil {
			h.writeLiveProbeError(w, r, err)
			return
		}
	}

	tx, err := h.db.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "更新直播间失败")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	host, err = h.enabledLiveHostWith(r.Context(), tx, requestedHostUserID, true)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadRequest, 400, "主播用户不存在或已停用")
		return
	}
	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "读取主播失败")
		return
	}
	var lockedHostUserID int64
	var lockedRoomNo, lockedProvider, lockedProviderRoomID, lockedHLS string
	var lockedStatus int
	if err = tx.QueryRowContext(r.Context(), `
		SELECT room_no,host_user_id,provider,provider_room_id,status,COALESCE(direct_hls_url,'')
		FROM live_rooms WHERE id=? FOR UPDATE`,
		roomID,
	).Scan(
		&lockedRoomNo, &lockedHostUserID, &lockedProvider, &lockedProviderRoomID, &lockedStatus, &lockedHLS,
	); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusConflict, 409, "直播间已被其他管理员修改，请刷新后重试")
		return
	}
	if lockedRoomNo != roomNo || lockedHostUserID != hostUserID || lockedProvider != provider ||
		lockedProviderRoomID != beforeProviderRoomID || lockedStatus != beforeStatus || lockedHLS != beforeDirectHLS {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusConflict, 409, "直播间已被其他管理员修改，请刷新后重试")
		return
	}
	if request.Status == 1 {
		hasOnlineRoom, conflictErr := liveHostHasOnlineRoom(r.Context(), tx, host.ID, roomID)
		if conflictErr != nil {
			httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "检查主播直播状态失败")
			return
		}
		if hasOnlineRoom {
			httpx.Error(w, httpx.RequestID(r.Context()), http.StatusConflict, 409, "该主播已有其他在线直播间")
			return
		}
	}
	if _, err = tx.ExecContext(r.Context(), `
		UPDATE live_rooms
		SET host_user_id=?,title=?,category=?,provider_room_id=?,provider_page=?,status=?,sort_order=?,
		    direct_hls_url=NULLIF(?,''),last_seen_at=IF(?=1,CURRENT_TIMESTAMP(3),last_seen_at)
		WHERE id=?`,
		host.ID, host.title(), defaultLiveCategory, providerRoomID, canonicalPage,
		request.Status, request.SortOrder, directHLS, request.Status, roomID,
	); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusConflict, 409, "直播间已存在或参数冲突")
		return
	}
	if err = liveaudience.SyncRoom(r.Context(), tx, roomID, request.Status == 1); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), 500, 500, "更新直播间观众失败")
		return
	}
	if err = syncLiveConversationOwner(
		r.Context(), tx, roomID, roomNo, host.ID, host.title(), request.Status,
	); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "同步直播聊天主播失败")
		return
	}
	if needsProbe {
		_, err = tx.ExecContext(r.Context(), `
			INSERT INTO douyin_room_profiles
				(live_room_id,nickname,unique_id,avatar_url,cover_url,resolution,stream_format,
				 verify_status,verified_by,verified_at,last_resolve_status,last_resolve_error,last_resolved_at)
			VALUES(?,?,?,?,?,?,?,1,?,CURRENT_TIMESTAMP(3),1,'',CURRENT_TIMESTAMP(3))
			ON DUPLICATE KEY UPDATE
				nickname=VALUES(nickname),unique_id=VALUES(unique_id),
				avatar_url=VALUES(avatar_url),cover_url=VALUES(cover_url),
				resolution=VALUES(resolution),stream_format=VALUES(stream_format),
				verify_status=1,verified_by=VALUES(verified_by),verified_at=CURRENT_TIMESTAMP(3),
				last_resolve_status=1,last_resolve_error='',last_resolved_at=CURRENT_TIMESTAMP(3)`,
			roomID, host.Nickname, host.Username, host.AvatarURL, host.CoverURL,
			source.Resolution, source.Format, adminID(r),
		)
	} else {
		_, err = tx.ExecContext(r.Context(), `
			INSERT INTO douyin_room_profiles
				(live_room_id,nickname,unique_id,avatar_url,cover_url)
			VALUES(?,?,?,?,?)
			ON DUPLICATE KEY UPDATE
				nickname=VALUES(nickname),unique_id=VALUES(unique_id),
				avatar_url=VALUES(avatar_url),cover_url=VALUES(cover_url)`,
			roomID, host.Nickname, host.Username, host.AvatarURL, host.CoverURL,
		)
	}
	if err == nil && !needsProbe && sourceChanged {
		// Verification belongs to the old upstream room. Keep an edited offline source pending.
		_, err = tx.ExecContext(r.Context(), `UPDATE douyin_room_profiles SET verify_status=0,verified_by=0,
			verified_at=NULL,last_resolve_status=0,last_resolve_error='',last_resolved_at=NULL,
			resolution='',stream_format='' WHERE live_room_id=?`, roomID)
	}

	if err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "更新直播间失败")
		return
	}
	if err = auditAdmin(
		r.Context(), tx, r, "live.room.update", "live_room", roomID,
		map[string]any{
			"status": beforeStatus, "provider": provider, "provider_room_id": beforeProviderRoomID,
			"host_user_id": hostUserID,
		},
		map[string]any{
			"status": request.Status, "provider": provider, "provider_room_id": providerRoomID,
			"host_user_id": host.ID, "title": host.title(), "probe": needsProbe,
		},
	); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "记录直播审计失败")
		return
	}
	if err = tx.Commit(); err != nil {
		httpx.Error(w, httpx.RequestID(r.Context()), http.StatusInternalServerError, 500, "更新直播间失败")
		return
	}
	verifyStatus := beforeVerifyStatus
	if needsProbe {
		verifyStatus = 1
	}
	httpx.OK(w, httpx.RequestID(r.Context()), map[string]any{
		"provider": provider, "id": strconv.FormatInt(roomID, 10), "host_user_id": strconv.FormatInt(host.ID, 10),
		"provider_room_id": providerRoomID, "provider_page": canonicalPage,
		"title": host.title(), "nickname": host.Nickname,
		"avatar_url": host.AvatarURL, "cover_url": host.CoverURL,
		"status": request.Status, "verify_status": verifyStatus,
	})
}

type liveHostQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (h *Handler) enabledLiveHost(ctx context.Context, userID int64) (liveHostProfile, error) {
	return h.enabledLiveHostWith(ctx, h.db, userID, false)
}

func (h *Handler) enabledLiveHostWith(
	ctx context.Context,
	queryer liveHostQueryer,
	userID int64,
	lock bool,
) (liveHostProfile, error) {
	var host liveHostProfile
	var virtual int
	var avatarBucket, avatarKey, backgroundBucket, backgroundKey string
	query := `
		SELECT app_user.id,app_user.username,
		       COALESCE(NULLIF(app_user.nickname,''),app_user.username),app_user.is_virtual,
		       COALESCE(avatar.bucket,''),COALESCE(avatar.object_key,''),
		       COALESCE(background.bucket,''),COALESCE(background.object_key,'')
		FROM users app_user
		LEFT JOIN media_assets avatar
		  ON avatar.id=app_user.avatar_asset_id AND avatar.status=1
		LEFT JOIN media_assets background
		  ON background.id=app_user.background_asset_id AND background.status=1
		WHERE app_user.id=? AND app_user.status=1 AND NOT EXISTS(SELECT 1 FROM live_audience_pool a WHERE a.user_id=app_user.id)`
	if lock {
		query += " FOR UPDATE"
	}
	err := queryer.QueryRowContext(ctx, query,
		userID,
	).Scan(
		&host.ID, &host.Username, &host.Nickname, &virtual,
		&avatarBucket, &avatarKey, &backgroundBucket, &backgroundKey,
	)
	if err != nil {
		return liveHostProfile{}, err
	}
	host.IsVirtual = virtual == 1
	host.AvatarURL = h.mediaAssetURL(avatarBucket, avatarKey)
	host.CoverURL = h.mediaAssetURL(backgroundBucket, backgroundKey)
	if host.CoverURL == "" {
		host.CoverURL = host.AvatarURL
	}
	return host, nil
}

func liveHostHasOnlineRoom(
	ctx context.Context,
	tx *sql.Tx,
	hostUserID int64,
	excludeRoomID int64,
) (bool, error) {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM live_rooms
			WHERE host_user_id=? AND status=1 AND (?=0 OR id<>?)
		)`,
		hostUserID, excludeRoomID, excludeRoomID,
	).Scan(&exists)
	return exists == 1, err
}

func syncLiveConversationOwner(
	ctx context.Context,
	tx *sql.Tx,
	liveRoomID int64,
	conversationID string,
	hostUserID int64,
	title string,
	roomStatus int,
) error {
	conversationStatus := 0
	if roomStatus == 1 {
		conversationStatus = 1
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE im_conversations
		SET created_by=?,title=?,status=?
		WHERE id=? AND conversation_type=3`,
		hostUserID, title, conversationStatus, conversationID,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE im_conversation_members member
		LEFT JOIN live_room_managers manager
		  ON manager.live_room_id=? AND manager.user_id=member.user_id
		SET member.role=IF(manager.user_id IS NULL,10,60)
		WHERE member.conversation_id=? AND member.user_id<>? AND member.role=100`,
		liveRoomID, conversationID, hostUserID,
	); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO im_conversation_members
			(conversation_id,user_id,role,member_status,mute_until,left_at)
		SELECT conversation.id,?,100,1,NULL,NULL
		FROM im_conversations conversation
		WHERE conversation.id=? AND conversation.conversation_type=3
		ON DUPLICATE KEY UPDATE
			role=100,member_status=1,mute_until=NULL,left_at=NULL`,
		hostUserID, conversationID,
	)
	return err
}

func (h *Handler) mediaAssetURL(bucket, objectKey string) string {
	bucket = strings.Trim(bucket, "/")
	objectKey = strings.Trim(objectKey, "/")
	if bucket == "" || objectKey == "" {
		return ""
	}
	segments := strings.Split(objectKey, "/")
	for index := range segments {
		segments[index] = url.PathEscape(segments[index])
	}
	escapedBucket := url.PathEscape(bucket)
	base := h.mediaBaseURL
	if base == "" {
		return "/" + escapedBucket + "/" + strings.Join(segments, "/")
	}
	if strings.HasSuffix(base, "/"+escapedBucket) {
		return base + "/" + strings.Join(segments, "/")
	}
	return base + "/" + escapedBucket + "/" + strings.Join(segments, "/")
}

func canManageLiveProvider(r *http.Request, provider string) bool {
	admin, _ := adminFromRequest(r)
	switch provider {
	case live.Douyin:
		return true // Both consoles enforce room-write permission before calling this handler.
	case live.XVLive:
		return hasPermission(admin, "live.write") || hasPermission(admin, "live.rooms.xvlive")
	case live.Stripchat:
		return hasPermission(admin, "live.write") || hasPermission(admin, "live.rooms.stripchat")
	default:
		return false
	}
}

func invalidProviderRoom(provider string) string {
	switch provider {
	case live.Douyin:
		return "请输入抖音直播间号或展开后的直播间网址，例如 https://live.douyin.com/123456"
	case live.XVLive:
		return "请输入 XV 主播用户名或房间网址，例如 https://www.xvlivecams.com/username/"
	case live.Stripchat:
		return "请输入 Stripchat 主播用户名或房间链接"
	default:
		return "直播房间标识无效"
	}
}

func normalizeProviderRoom(provider, raw string) (string, string, error) {
	switch provider {
	case live.Douyin:
		if strings.Contains(raw, "://") {
			return normalizeDouyinPage(raw)
		}
		return normalizeDouyinRoomID(raw)
	case live.XVLive:
		if strings.Contains(raw, "://") {
			u, err := url.Parse(strings.TrimSpace(raw))
			if err != nil || u.Scheme != "https" || u.User != nil || (strings.ToLower(u.Host) != "www.xvlivecams.com" && strings.ToLower(u.Host) != "xvlivecams.com") {
				return "", "", errors.New("invalid XV Live room URL")
			}
			raw = strings.TrimSuffix(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
		}
		return live.XVRoom(raw)
	case live.Stripchat:
		name := strings.TrimSpace(raw)
		if strings.Contains(name, "://") {
			u, err := url.Parse(name)
			if err != nil || u.Scheme != "https" || u.User != nil {
				return "", "", errors.New("invalid Stripchat room URL")
			}
			host := strings.ToLower(u.Host)
			if host != "stripchat.com" && !strings.HasSuffix(host, ".stripchat.com") {
				return "", "", errors.New("invalid Stripchat room host")
			}
			name = strings.TrimSuffix(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
		}
		if !providerRoomIDPattern.MatchString(name) {
			return "", "", errors.New("invalid Stripchat username")
		}
		return "https://zh.stripchat.com/" + name, strings.ToLower(name), nil
	default:
		return "", "", errors.New("unknown live provider")
	}
}

func (h *Handler) probeRoom(ctx context.Context, provider, providerRoomID, directHLS string) (live.Source, error) {
	if h.liveProbe == nil {
		return live.Source{}, errors.New("live probe is not configured")
	}
	if provider == live.Stripchat {
		return h.liveProbe.ProbeStripchat(ctx, providerRoomID, directHLS)
	}
	return h.liveProbe.Probe(ctx, provider, providerRoomID)
}

func (h *Handler) writeLiveProbeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, live.ErrSourceUnavailable) {
		httpx.Error(
			w, httpx.RequestID(r.Context()), http.StatusUnprocessableEntity, 422,
			"房间当前没有可用的公开直播流，请确认开播后重试",
		)
		return
	}
	httpx.Error(w, httpx.RequestID(r.Context()), http.StatusBadGateway, 502, "直播流探测失败，请稍后重试")
}

func positiveDecimalID(raw string) (int64, error) {
	value := strings.TrimSpace(raw)
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != value {
		return 0, errors.New("invalid decimal id")
	}
	return id, nil
}

func normalizeDouyinRoomID(raw string) (string, string, error) {
	roomID := strings.TrimSpace(raw)
	if !providerRoomIDPattern.MatchString(roomID) {
		return "", "", errors.New("invalid douyin room id")
	}
	return "https://live.douyin.com/" + url.PathEscape(roomID), roomID, nil
}

func normalizeDouyinPage(raw string) (string, string, error) {
	value := strings.TrimSpace(raw)
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return "", "", errors.New("invalid douyin URL")
	}
	path := strings.TrimSuffix(strings.TrimPrefix(parsed.EscapedPath(), "/"), "/")
	switch strings.ToLower(parsed.Host) {
	case "live.douyin.com":
	case "www.douyin.com", "douyin.com":
		var ok bool
		path, ok = strings.CutPrefix(path, "live/")
		if !ok {
			return "", "", errors.New("missing douyin live path")
		}
	default:
		return "", "", errors.New("invalid douyin host")
	}
	return normalizeDouyinRoomID(path)
}

func adminID(r *http.Request) int64 {
	adminUser, _ := adminFromRequest(r)
	return adminUser.ID
}
