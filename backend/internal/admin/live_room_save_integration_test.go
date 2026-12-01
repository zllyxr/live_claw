package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/zllyxr/live_claw/backend/internal/adminauth"
	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/live"
)

type roomSaveProbe struct {
	available bool
	calls     int
}

func (p *roomSaveProbe) Probe(_ context.Context, provider, id string) (live.Source, error) {
	p.calls++
	if !p.available {
		return live.Source{}, live.ErrSourceUnavailable
	}
	return live.Source{Provider: provider, RoomID: id, Resolution: "1280x720", Format: "hls", Delivery: "direct"}, nil
}
func (p *roomSaveProbe) ProbeStripchat(ctx context.Context, id, address string) (live.Source, error) {
	return p.Probe(ctx, live.Stripchat, id)
}

// Run against an empty migrated database created for this test.
func TestSaveLiveRoomFromBothConsoles(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_LIVE_SAVE_DSN")
	if dsn == "" {
		t.Skip("requires disposable room-save fixture")
	}
	ctx := context.Background()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM users").Scan(&n); err != nil || n != 0 {
		t.Fatal("fixture must be empty")
	}
	if _, err = db.Exec("INSERT INTO users(id,username,password_hash,nickname) VALUES (1,'host','!','测试主播'),(2,'second','!','第二位主播')"); err != nil {
		t.Fatal(err)
	}
	probe := &roomSaveProbe{}
	h := &Handler{db: db, liveProbe: probe}
	owner := adminauth.Admin{ID: 1, Permissions: []string{"live.read", "live.write"}}
	operator := adminauth.Admin{ID: 2, Permissions: []string{"live.rooms.read", "live.rooms.write", "live.rooms.xvlive"}}
	douyinOnly := adminauth.Admin{ID: 3, Permissions: []string{"live.rooms.read", "live.rooms.write"}}
	save := func(admin adminauth.Admin, roomID string, body map[string]any, want int) map[string]any {
		t.Helper()
		wire := make(map[string]any)
		for key, value := range body {
			if (roomID != "" && key == "save_if_offline") || (roomID == "" && key == "status") {
				continue
			}
			wire[key] = value
		}
		payload, _ := json.Marshal(wire)
		r := httptest.NewRequest("POST", "/admin/api/live/rooms", bytes.NewReader(payload))
		r = r.WithContext(withAdmin(r, admin))
		w := httptest.NewRecorder()
		if roomID == "" {
			h.createLiveRoom(w, r)
		} else {
			r.SetPathValue("id", roomID)
			h.updateLiveRoom(w, r)
		}
		if w.Code != want {
			t.Fatalf("save %s: status %d, want %d: %s", roomID, w.Code, want, w.Body.String())
		}
		var j struct{ Data map[string]any }
		if err := json.Unmarshal(w.Body.Bytes(), &j); err != nil {
			t.Fatal(err)
		}
		return j.Data
	}
	input := map[string]any{"host_user_id": "1", "provider": "douyin", "provider_room_id": "https://live.douyin.com/12345"}
	save(owner, "", input, 422)
	input["save_if_offline"] = true
	d := save(owner, "", input, 200)
	if d["status"] != float64(0) || d["last_resolve_error"] == "" {
		t.Fatal(d)
	}
	id := d["id"].(string)
	save(operator, "", input, 409)
	before := probe.calls
	input["provider_room_id"] = "https://www.douyin.com/live/34567"
	input["status"] = 0
	save(operator, id, input, 200)
	if probe.calls != before {
		t.Fatal("offline edit should not depend on probe")
	}
	input["status"] = 1
	save(operator, id, input, 422)
	probe.available = true
	save(operator, id, input, 200)
	input["provider"] = "xvlive"
	input["provider_room_id"] = "https://www.xvlivecams.com/Test_Star/"
	save(douyinOnly, "", input, 403)
	save(operator, "", input, 409)
	input["host_user_id"] = "2"
	x := save(operator, "", input, 200)
	if x["status"] != float64(1) || x["provider_room_id"] != "test_star" {
		t.Fatal(x)
	}
	probe.available = false
	input["status"] = 0
	save(operator, x["id"].(string), input, 200)
	input["provider_room_id"] = "https://xvlivecams.com/Next_Star"
	x = save(owner, "", input, 200)
	if x["status"] != float64(0) {
		t.Fatal(x)
	}
	input["provider"] = "stripchat"
	input["provider_room_id"] = "Example"
	save(operator, "", input, 403)
	stripOperator := adminauth.Admin{ID: 4, Permissions: []string{"live.rooms.read", "live.rooms.write", "live.rooms.stripchat"}}
	input["provider_room_id"] = "https://zh.stripchat.com/Example_Star/"
	input["publish"] = true
	input["direct_hls_url"] = "https://cdn.example.test/live.m3u8"
	save(stripOperator, "", input, 422)
	input["direct_hls_url"] = ""
	sc := save(stripOperator, "", input, 200)
	if sc["status"] != float64(0) || sc["provider_room_id"] != "example_star" || sc["last_resolve_error"] == "" {
		t.Fatal(sc)
	}
	input["provider_room_id"] = "Example_Star"
	save(stripOperator, "", input, 409)
	delete(input, "publish")
	input["status"] = 0
	save(operator, sc["id"].(string), input, 403)
	save(stripOperator, sc["id"].(string), input, 200)
	input["status"] = 1
	save(stripOperator, sc["id"].(string), input, 422)
	probe.available = true
	save(stripOperator, sc["id"].(string), input, 200)
	for _, tc := range []struct {
		admin   adminauth.Admin
		keyword string
		total   int
	}{{owner, "主播", 4}, {operator, "主播", 3}, {douyinOnly, "主播", 1}, {stripOperator, "主播", 2}, {stripOperator, "Example_Star", 1}} {
		r := httptest.NewRequest("GET", "/admin/api/live/rooms?q="+tc.keyword, nil)
		r = r.WithContext(withAdmin(r, tc.admin))
		w := httptest.NewRecorder()
		h.listLiveRooms(w, r)
		var result struct{ Data struct{ Total int } }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Data.Total != tc.total {
			t.Fatalf("room list %v: %d %s", tc.admin.Permissions, w.Code, w.Body.String())
		}
	}
}
