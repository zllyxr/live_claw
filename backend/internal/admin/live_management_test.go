package admin

import (
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"github.com/zllyxr/live_claw/backend/internal/live"
)

func TestNormalizeDouyinPage(t *testing.T) {
	page, roomID, err := normalizeDouyinPage("https://www.douyin.com/live/123456789?from=web")
	if err != nil {
		t.Fatalf("normalize douyin page: %v", err)
	}
	if page != "https://live.douyin.com/123456789" || roomID != "123456789" {
		t.Fatalf("unexpected page normalization: %s %s", page, roomID)
	}
}

func TestNormalizeDouyinPageRejectsOtherProviders(t *testing.T) {
	for _, raw := range []string{
		"https://www.huya.com/123456",
		"https://live.douyin.com.evil.example/123456",
		"http://live.douyin.com/123456",
	} {
		if _, _, err := normalizeDouyinPage(raw); err == nil {
			t.Fatalf("expected provider URL to be rejected: %s", raw)
		}
	}
}

func TestNormalizeDouyinRoomID(t *testing.T) {
	page, roomID, err := normalizeDouyinRoomID(" 826694648629 ")
	if err != nil {
		t.Fatalf("normalize douyin room id: %v", err)
	}
	if roomID != "826694648629" || page != "https://live.douyin.com/826694648629" {
		t.Fatalf("unexpected normalized room: %q %q", page, roomID)
	}
	for _, raw := range []string{"", "12", "https://live.douyin.com/123", "123/456"} {
		if _, _, err = normalizeDouyinRoomID(raw); err == nil {
			t.Fatalf("expected room id to be rejected: %q", raw)
		}
	}
}

func TestPositiveDecimalID(t *testing.T) {
	id, err := positiveDecimalID("1785252579710207004")
	if err != nil || id != 1785252579710207004 {
		t.Fatalf("parse decimal id: %d %v", id, err)
	}
	for _, raw := range []string{"", "0", "-1", "01", "1785252579710207004.0"} {
		if _, err = positiveDecimalID(raw); err == nil {
			t.Fatalf("expected decimal id to be rejected: %q", raw)
		}
	}
}

func TestAdminMediaAssetURL(t *testing.T) {
	handler := &Handler{mediaBaseURL: "/media"}
	if actual := handler.mediaAssetURL("claw-public", "users/1/avatar name.webp"); actual != "/media/claw-public/users/1/avatar%20name.webp" {
		t.Fatalf("unexpected media URL: %q", actual)
	}
}

func TestLiveRoomPermissions(t *testing.T) {
	for _, tc := range []struct {
		grant, requested string
		want             bool
	}{
		{"live.read", "live.rooms.read", true},
		{"live.write", "live.rooms.write", true},
		{"live.rooms.read", "live.rooms.read", true},
		{"live.rooms.write", "live.rooms.write", true},
		{"live.rooms.read", "live.rooms.write", false},
		{"live.rooms.write", "live.write", false},
		{"live.rooms.read", "live.read", false},
		{"live.rooms.write", "wallet.adjust", false},
		{"", "live.rooms.read", false},
	} {
		admin := adminauth.Admin{Permissions: []string{tc.grant}}
		if got := hasPermission(admin, tc.requested); got != tc.want {
			t.Errorf("grant %q checking %q = %v, want %v", tc.grant, tc.requested, got, tc.want)
		}
	}
}

func TestStripchatRoomKeepsDisplayCaseAndDeduplicatesUsernames(t *testing.T) {
	page, key, err := normalizeProviderRoom(live.Stripchat, " Test_Room-10 ")
	if err != nil || page != "https://zh.stripchat.com/Test_Room-10" || key != "test_room-10" {
		t.Fatalf("unexpected source %q %q %v", page, key, err)
	}
	for _, input := range []string{"", "../room", "https://other.test/room", "room?test", "room/name"} {
		if _, _, err := normalizeProviderRoom(live.Stripchat, input); err == nil {
			t.Errorf("accepted invalid Stripchat username %q", input)
		}
	}
}

func TestProviderRoomLinks(t *testing.T) {
	for _, tc := range []struct{ provider, input, id string }{
		{live.Douyin, "https://live.douyin.com/12345?from=web", "12345"},
		{live.Douyin, "https://www.douyin.com/live/12345/", "12345"},
		{live.XVLive, "https://www.xvlivecams.com/Example_Star/?source=home", "example_star"},
		{live.XVLive, "Example_Star", "example_star"},
		{live.Stripchat, "https://zh.stripchat.com/Example_Star/?source=home", "example_star"},
		{live.Stripchat, "https://stripchat.com/Example_Star", "example_star"},
		{live.Stripchat, "https://www.stripchat.com/multiple/segments", ""},
		{live.Stripchat, "https://example.org/Example_Star", ""},
		{live.XVLive, "https://xvlivecams.com.evil.example/Room", ""},
		{live.XVLive, "https://www.xvlivecams.com/search/room", ""},
		{live.XVLive, "https://www.xvlivecams.com:8080/room", ""},
		{live.Douyin, "https://www.douyin.com/video/12345", ""},
		{live.Douyin, "https://live.douyin.com:8000/12345", ""},
	} {
		_, id, err := normalizeProviderRoom(tc.provider, tc.input)
		if id != tc.id || (err != nil) != (tc.id == "") {
			t.Errorf("%s: got %q, %v", tc.input, id, err)
		}
	}
}
