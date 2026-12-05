package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
)

func validWithdrawPIN(password string) bool {
	if len(password) < 6 || len(password) > 16*utf8.UTFMax || !utf8.ValidString(password) || strings.ContainsAny(password, "\r\n") {
		return false
	}
	length := utf8.RuneCountInString(password)
	return length >= 6 && length <= 16
}

// Preserve the keyed input format so existing six-digit credentials still verify.
func (s *Server) withdrawPINSecret(userID int64, pin string) string {
	mac := hmac.New(sha256.New, []byte(s.dataKey))
	fmt.Fprintf(mac, "withdraw-pin:v1:%d:%s", userID, pin)
	return hex.EncodeToString(mac.Sum(nil))
}

func withdrawPost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeCompat(w, 405, "请使用 POST 提交", nil)
		return false
	}
	return true
}

type withdrawPINState struct {
	hash, loginHash, loginAlgorithm string
	password                        sql.NullString
	failures                        int
}

func (s *Server) lockWithdrawPIN(w http.ResponseWriter, r *http.Request, userID int64) (*sql.Tx, withdrawPINState, bool) {
	var p withdrawPINState
	if len(strings.TrimSpace(s.dataKey)) < 16 {
		writeCompat(w, 500, "交易密码服务未配置", nil)
		return nil, p, false
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err == nil {
		err = tx.QueryRowContext(r.Context(), `SELECT COALESCE(withdraw_pin_hash,''),withdraw_password,password_hash,password_algo,
   IF(withdraw_pin_window_until>CURRENT_TIMESTAMP(3),withdraw_pin_failures,0)
   FROM users WHERE id=? AND status=1 FOR UPDATE`, userID).Scan(&p.hash, &p.password, &p.loginHash, &p.loginAlgorithm, &p.failures)
	}
	if err != nil {
		if tx != nil {
			_ = tx.Rollback()
		}
		writeCompat(w, 500, "读取交易密码状态失败", nil)
		return nil, p, false
	}
	if p.failures >= 5 {
		_ = tx.Rollback()
		writeCompat(w, 429, "尝试次数过多，请15分钟后再试", nil)
		return nil, p, false
	}
	return tx, p, true
}

func recordWithdrawPINFailure(w http.ResponseWriter, r *http.Request, tx *sql.Tx, userID int64, failures int, message string) {
	// Start a new window after expiry. The fifth failure starts a full 15-minute cooldown.
	_, err := tx.ExecContext(r.Context(), `UPDATE users SET withdraw_pin_failures=?,
  withdraw_pin_window_until=IF(? IN (1,5),CURRENT_TIMESTAMP(3)+INTERVAL 15 MINUTE,withdraw_pin_window_until) WHERE id=?`, failures+1, failures+1, userID)
	if err != nil || tx.Commit() != nil {
		writeCompat(w, 500, "校验交易密码失败", nil)
		return
	}
	if failures+1 >= 5 {
		writeCompat(w, 429, "尝试次数过多，请15分钟后再试", nil)
		return
	}
	writeCompat(w, 403, message, nil)
}

func (s *Server) checkWithdrawPIN(w http.ResponseWriter, r *http.Request, tx *sql.Tx, p withdrawPINState, userID int64, pin string) bool {
	if !p.password.Valid && p.hash == "" {
		writeCompat(w, 409, "请先设置交易密码", nil)
		return false
	}
	valid := false
	if p.password.Valid {
		valid = hmac.Equal([]byte(p.password.String), []byte(pin))
	} else {
		valid = adminauth.VerifyPassword(p.hash, s.withdrawPINSecret(userID, pin))
	}
	if !valid {
		recordWithdrawPINFailure(w, r, tx, userID, p.failures, "交易密码错误")
		return false
	}
	// Migrate only verified legacy credentials, within the caller's transaction.
	// Failed operations roll back the migration along with their other changes.
	if !p.password.Valid || p.hash != "" || p.failures > 0 {
		if _, err := tx.ExecContext(r.Context(), `UPDATE users SET withdraw_password=?,withdraw_pin_hash=NULL,
  withdraw_pin_failures=0,withdraw_pin_window_until=NULL WHERE id=?`, pin, userID); err != nil {
			writeCompat(w, 500, "校验交易密码失败", nil)
			return false
		}
	}
	return true
}

func (s *Server) compatSetWithdrawPIN(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireCompatUser(w, r)
	if !ok || !withdrawPost(w, r) {
		return
	}
	next := r.PostFormValue("new_pin")
	if !validWithdrawPIN(next) {
		writeCompat(w, 400, "交易密码长度须为 6–16 个字符", nil)
		return
	}
	tx, p, ok := s.lockWithdrawPIN(w, r, userID)
	if !ok {
		return
	}
	defer tx.Rollback()
	if !p.password.Valid && p.hash == "" {
		pass := r.PostFormValue("login_password")
		if pass == "" || len(pass) > 512 {
			writeCompat(w, 400, "请输入登录密码", nil)
			return
		}
		if !s.auth.VerifyPassword(p.loginAlgorithm, p.loginHash, pass) {
			recordWithdrawPINFailure(w, r, tx, userID, p.failures, "登录密码错误")
			return
		}
	} else {
		old := r.PostFormValue("old_pin")
		if !validWithdrawPIN(old) {
			writeCompat(w, 409, "请先输入原交易密码", nil)
			return
		}
		if !s.checkWithdrawPIN(w, r, tx, p, userID, old) {
			return
		}
	}
	_, err := tx.ExecContext(r.Context(), `UPDATE users SET withdraw_password=?,withdraw_pin_hash=NULL,
  withdraw_pin_failures=0,withdraw_pin_window_until=NULL WHERE id=?`, next, userID)
	if err != nil || tx.Commit() != nil {
		writeCompat(w, 500, "保存交易密码失败", nil)
		return
	}
	writeCompat(w, 0, "交易密码已保存", nil)
}
