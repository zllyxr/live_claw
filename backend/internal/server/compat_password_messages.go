package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
)

// The original Chinese messages are also the fallback for clients that omit language.
var passwordTranslations = map[string]struct{ en, ja, ko, vi string }{
	"密码至少需要 12 个字符":   {"Password must be at least 12 characters long.", "パスワードは12文字以上で入力してください。", "비밀번호는 12자 이상이어야 합니다.", "Mật khẩu phải có ít nhất 12 ký tự."},
	"密码不能超过 128 个字符":  {"Password must be no more than 128 characters long.", "パスワードは128文字以内で入力してください。", "비밀번호는 128자 이하여야 합니다.", "Mật khẩu không được vượt quá 128 ký tự."},
	"密码包含无效字符":        {"The password contains invalid characters.", "パスワードに無効な文字が含まれています。", "비밀번호에 유효하지 않은 문자가 있습니다.", "Mật khẩu chứa ký tự không hợp lệ."},
	"暂时无法设置密码":        {"Unable to set the password right now.", "現在パスワードを設定できません。", "지금은 비밀번호를 설정할 수 없습니다.", "Hiện chưa thể đặt mật khẩu."},
	"两次密码不一致":         {"Passwords do not match.", "入力したパスワードが一致しません。", "입력한 비밀번호가 일치하지 않습니다.", "Hai mật khẩu không khớp."},
	"原密码错误":           {"The current password is incorrect.", "現在のパスワードが正しくありません。", "현재 비밀번호가 올바르지 않습니다.", "Mật khẩu hiện tại không đúng."},
	"注册资料不完整或两次密码不一致": {"Complete all registration fields and make sure the passwords match.", "登録情報をすべて入力し、パスワードが一致しているか確認してください。", "가입 정보를 모두 입력하고 비밀번호가 일치하는지 확인해 주세요.", "Vui lòng điền đầy đủ thông tin đăng ký và kiểm tra hai mật khẩu có khớp nhau hay không."},
	"验证码错误或已过期":       {"The verification code is incorrect or has expired.", "認証コードが正しくないか、有効期限が切れています。", "인증 코드가 올바르지 않거나 만료되었습니다.", "Mã xác minh không đúng hoặc đã hết hạn."},
	"手机号或邮箱已注册":       {"This phone number or email address is already registered.", "この電話番号またはメールアドレスはすでに登録されています。", "이미 등록된 전화번호 또는 이메일 주소입니다.", "Số điện thoại hoặc địa chỉ email này đã được đăng ký."},
	"注册暂不可用":          {"Registration is temporarily unavailable.", "現在登録できません。", "지금은 가입할 수 없습니다.", "Hiện chưa thể đăng ký."},
	"初始化用户钱包失败":       {"Unable to set up your wallet.", "ウォレットを作成できませんでした。", "지갑을 생성할 수 없습니다.", "Không thể tạo ví của bạn."},
	"注册成功，请重新登录":      {"Registration successful. Please sign in again.", "登録が完了しました。再度ログインしてください。", "가입이 완료되었습니다. 다시 로그인해 주세요.", "Đăng ký thành công. Vui lòng đăng nhập lại."},
	"读取用户资料失败":        {"Unable to load your profile.", "プロフィールを読み込めませんでした。", "프로필을 불러올 수 없습니다.", "Không thể tải hồ sơ của bạn."},
	"注册成功":            {"Registration successful.", "登録が完了しました。", "가입이 완료되었습니다.", "Đăng ký thành công."},
	"重置密码失败":          {"Unable to reset the password.", "パスワードをリセットできませんでした。", "비밀번호를 재설정할 수 없습니다.", "Không thể đặt lại mật khẩu."},
	"未找到匹配的账号":        {"No matching account was found.", "一致するアカウントが見つかりません。", "일치하는 계정을 찾을 수 없습니다.", "Không tìm thấy tài khoản phù hợp."},
	"密码已重置":           {"Your password has been reset.", "パスワードをリセットしました。", "비밀번호가 재설정되었습니다.", "Mật khẩu đã được đặt lại."},
	"修改密码失败":          {"Unable to change the password.", "パスワードを変更できませんでした。", "비밀번호를 변경할 수 없습니다.", "Không thể thay đổi mật khẩu."},
	"密码已修改":           {"Your password has been changed.", "パスワードを変更しました。", "비밀번호가 변경되었습니다.", "Mật khẩu đã được thay đổi."},
}

func writePasswordReply(w http.ResponseWriter, r *http.Request, code int, message string, data any) {
	language := strings.ToLower(strings.TrimSpace(r.FormValue("language")))
	if i := strings.IndexAny(language, "-_"); i >= 0 {
		language = language[:i]
	}
	if tr, ok := passwordTranslations[message]; ok {
		switch language {
		case "en":
			message = tr.en
		case "ja":
			message = tr.ja
		case "ko":
			message = tr.ko
		case "vi":
			message = tr.vi
		}
	}
	writeCompat(w, code, message, data)
}

func writePasswordHashError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, adminauth.ErrPasswordTooShort):
		writePasswordReply(w, r, 400, "密码至少需要 12 个字符", nil)
	case errors.Is(err, adminauth.ErrPasswordTooLong):
		writePasswordReply(w, r, 400, "密码不能超过 128 个字符", nil)
	case errors.Is(err, adminauth.ErrPasswordEncoding):
		writePasswordReply(w, r, 400, "密码包含无效字符", nil)
	default:
		writePasswordReply(w, r, 500, "暂时无法设置密码", nil)
	}
}
