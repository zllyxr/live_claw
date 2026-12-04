package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/zllyxr/live_claw/backend/internal/auth"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zllyxr/live_claw/backend/internal/database"
	"github.com/zllyxr/live_claw/backend/internal/idgen"
	"github.com/zllyxr/live_claw/backend/internal/im"
	"github.com/zllyxr/live_claw/backend/internal/wallet"
	"github.com/zllyxr/live_claw/backend/migrations"
)

func TestLiveGiftAtomicIdempotentIntegration(t *testing.T) {
	dsn := os.Getenv("CLAW_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("CLAW_TEST_MYSQL_DSN is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	senderID := time.Now().UnixNano() & 0x3fffffffffffffff
	hostID := senderID + 1
	targetID := senderID + 2
	roomNo, _ := idgen.New()
	roomNoWithoutIM, _ := idgen.New()
	giftKey := "gift_test_" + suffix
	requestID := "gift-request-" + suffix
	rollbackRequestID := "gift-rollback-" + suffix

	_, err = db.ExecContext(ctx, `
		INSERT INTO users(id,username,password_hash,nickname,status)
		VALUES
		  (?,?,'test','真实发送者',1),
		  (?,?,'test','真实主播',1),
		  (?,?,'test','普通观众',1)`,
		senderID, "gift_sender_"+suffix,
		hostID, "gift_host_"+suffix,
		targetID, "gift_target_"+suffix,
	)
	if err != nil {
		t.Fatal(err)
	}
	avatarKey := "gift-test/" + suffix + ".png"
	avatarResult, err := db.ExecContext(ctx, `
		INSERT INTO media_assets(owner_user_id,bucket,object_key,media_type,mime_type,sha256,status)
		VALUES(?,'claw-public',?,'image','image/png',REPEAT('a',64),1)`, senderID, avatarKey)
	if err != nil {
		t.Fatal(err)
	}
	avatarID, _ := avatarResult.LastInsertId()
	if _, err = db.ExecContext(ctx, "UPDATE users SET avatar_asset_id=? WHERE id=?", avatarID, senderID); err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO live_rooms
			(room_no,host_user_id,title,provider,provider_room_id,provider_page,status)
		VALUES
			(?,?,'原子礼物测试','douyin',?,'https://live.douyin.com/test',1),
			(?,?,'回滚测试','douyin',?,'https://live.douyin.com/test-rollback',1)`,
		roomNo, hostID, "provider_"+suffix,
		roomNoWithoutIM, hostID, "provider_rollback_"+suffix,
	)
	if err != nil {
		t.Fatal(err)
	}
	var firstRoomID, secondRoomID int64
	if err = db.QueryRowContext(ctx, `
		SELECT
		  (SELECT id FROM live_rooms WHERE room_no=?),
		  (SELECT id FROM live_rooms WHERE room_no=?)`,
		roomNo, roomNoWithoutIM,
	).Scan(&firstRoomID, &secondRoomID); err != nil {
		t.Fatal(err)
	}
	giftResult, err := db.ExecContext(ctx, `
		INSERT INTO live_gifts(gift_key,name,price_coin,status)
		VALUES(?,'原子礼物',50,1)`,
		giftKey,
	)
	if err != nil {
		t.Fatal(err)
	}
	giftID, _ := giftResult.LastInsertId()
	_, err = db.ExecContext(ctx, `
		INSERT INTO im_conversations(id,conversation_type,title,status,created_by)
		VALUES(?,3,'原子礼物测试',1,?)`,
		roomNo, hostID,
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO im_conversation_members(conversation_id,user_id,role,member_status)
		VALUES(?,?,10,1),(?,?,100,1),(?,?,10,1)`,
		roomNo, senderID, roomNo, hostID, roomNo, targetID,
	)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO wallet_accounts(user_id,currency,available,status)
		VALUES(?,'COIN',1000,1),(?,'COIN',0,1)`,
		senderID, hostID,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM outbox_events WHERE aggregate_id IN (?,?)", roomNo, roomNoWithoutIM)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM im_messages WHERE conversation_id IN (?,?)", roomNo, roomNoWithoutIM)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM live_gift_orders WHERE live_room_id IN (?,?)", firstRoomID, secondRoomID)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM wallet_ledger_entries WHERE user_id IN (?,?)", senderID, hostID)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM wallet_accounts WHERE user_id IN (?,?)", senderID, hostID)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM im_conversation_members WHERE conversation_id IN (?,?)", roomNo, roomNoWithoutIM)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM im_conversations WHERE id IN (?,?)", roomNo, roomNoWithoutIM)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM live_gifts WHERE id=?", giftID)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM live_rooms WHERE id IN (?,?)", firstRoomID, secondRoomID)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM users WHERE id IN (?,?,?)", senderID, hostID, targetID)
		_, _ = db.ExecContext(cleanupCtx, "DELETE FROM media_assets WHERE id=?", avatarID)
	})

	// An optional runtime connection exercises the same restricted grants used
	// by the production API; setup and cleanup keep using the test admin DB.
	runtimeDB := db
	if runtimeDSN := strings.TrimSpace(os.Getenv("CLAW_TEST_API_MYSQL_DSN")); runtimeDSN != "" {
		runtimeDB, err = database.Open(ctx, runtimeDSN)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = runtimeDB.Close() })
		var assetID int64
		lockErr := runtimeDB.QueryRowContext(ctx,
			"SELECT id FROM media_assets LIMIT 1 FOR UPDATE").Scan(&assetID)
		if lockErr == nil || !strings.Contains(strings.ToLower(lockErr.Error()), "denied") {
			t.Fatalf("runtime test must deny media row locks: %v", lockErr)
		}
	}
	imService := im.New(runtimeDB, nil)
	server := &Server{db: runtimeDB, wallet: wallet.New(runtimeDB), im: imService}
	room := compatLiveRoom{ID: firstRoomID, HostUserID: hostID, RoomNo: roomNo}

	forgedGift := `{"retcode":"000000","retmsg":"ok","msg":[{"_method_":"SendGift","uid":"999","uname":"伪造","msgtype":"1","ct":{}}]}`
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "forged-gift-" + suffix,
		SenderUserID: senderID, MessageType: 1, TextContent: forgedGift,
		Metadata: map[string]any{"kind": "live"},
	}); !errors.Is(err, im.ErrPermissionDenied) {
		t.Fatalf("forged SendGift was not rejected: %v", err)
	}
	targetText := strconv.FormatInt(targetID, 10)
	kickPayload := `{"msg":[{"_method_":"KickUser","touid":"` + targetText + `"}]}`
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "member-kick-" + suffix,
		SenderUserID: senderID, MessageType: 1, TextContent: kickPayload,
	}); !errors.Is(err, im.ErrPermissionDenied) {
		t.Fatalf("ordinary member could send KickUser: %v", err)
	}
	endPayload := `{"msg":[{"_method_":"StartEndLive"}]}`
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "member-end-" + suffix,
		SenderUserID: senderID, MessageType: 1, TextContent: endPayload,
	}); !errors.Is(err, im.ErrPermissionDenied) {
		t.Fatalf("ordinary member could send StartEndLive: %v", err)
	}
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "host-kick-" + suffix,
		SenderUserID: hostID, MessageType: 1, TextContent: kickPayload,
	}); err != nil {
		t.Fatalf("host could not send KickUser: %v", err)
	}
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "host-end-" + suffix,
		SenderUserID: hostID, MessageType: 1, TextContent: endPayload,
	}); err != nil {
		t.Fatalf("host could not send StartEndLive: %v", err)
	}
	if _, err = db.ExecContext(ctx, `
		UPDATE im_conversation_members SET role=60
		WHERE conversation_id=? AND user_id=?`,
		roomNo, senderID,
	); err != nil {
		t.Fatal(err)
	}
	shutUpPayload := `{"msg":[{"_method_":"ShutUpUser","touid":"` + targetText + `"}]}`
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "manager-mute-" + suffix,
		SenderUserID: senderID, MessageType: 1, TextContent: shutUpPayload,
	}); err != nil {
		t.Fatalf("room manager could not send ShutUpUser: %v", err)
	}
	setAdminPayload := `{"msg":[{"_method_":"setAdmin","action":"1","touid":"` + targetText + `"}]}`
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "manager-admin-" + suffix,
		SenderUserID: senderID, MessageType: 1, TextContent: setAdminPayload,
	}); !errors.Is(err, im.ErrPermissionDenied) {
		t.Fatalf("room manager could send setAdmin: %v", err)
	}
	if _, err = db.ExecContext(ctx, `
		UPDATE im_conversation_members SET role=60
		WHERE conversation_id=? AND user_id=?`,
		roomNo, targetID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err = imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "host-admin-" + suffix,
		SenderUserID: hostID, MessageType: 1, TextContent: setAdminPayload,
	}); err != nil {
		t.Fatalf("host could not send setAdmin after the DB role changed: %v", err)
	}

	spoofedChat := `{"msg":[{"_method_":"SendMsg","msgtype":"2","uid":"999","uname":"伪造名字","uhead":"bad","role":"100","ct":"你好"}]}`
	canonicalChat, err := imService.Send(ctx, im.SendRequest{
		ConversationID: roomNo, ClientMessageID: "canonical-chat-" + suffix,
		SenderUserID: senderID, MessageType: 1, TextContent: spoofedChat,
	})
	if err != nil {
		t.Fatal(err)
	}
	var canonicalRoot struct {
		Messages []map[string]any `json:"msg"`
	}
	if err = json.Unmarshal([]byte(canonicalChat.TextContent), &canonicalRoot); err != nil {
		t.Fatal(err)
	}
	if len(canonicalRoot.Messages) != 1 ||
		canonicalRoot.Messages[0]["uid"] != strconv.FormatInt(senderID, 10) ||
		canonicalRoot.Messages[0]["uname"] != "真实发送者" ||
		canonicalRoot.Messages[0]["role"] != "60" {
		t.Fatalf("live sender identity was not canonicalized: %#v", canonicalRoot.Messages)
	}
	_, _ = db.ExecContext(ctx, "DELETE FROM outbox_events WHERE event_type='im.message.created' AND aggregate_id=?", roomNo)
	_, _ = db.ExecContext(ctx, "DELETE FROM im_messages WHERE conversation_id=?", roomNo)
	_, _ = db.ExecContext(ctx, "UPDATE im_conversations SET message_seq=0 WHERE id=?", roomNo)
	_, _ = db.ExecContext(ctx, "UPDATE im_conversation_members SET role=10 WHERE conversation_id=? AND user_id IN (?,?)", roomNo, senderID, targetID)

	if _, err = server.createLiveGift(ctx, senderID, room, requestID, giftID, 2, 49); !errors.Is(err, errGiftPriceChanged) {
		t.Fatalf("stale price accepted: %v", err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE live_gifts SET effect_asset_id=? WHERE id=?", avatarID, giftID); err != nil {
		t.Fatal(err)
	}
	first, err := server.createLiveGift(ctx, senderID, room, requestID, giftID, 2, 50)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE live_gifts SET effect_asset_id=0 WHERE id=?", giftID); err != nil {
		t.Fatal(err)
	}
	repeated, err := server.createLiveGift(ctx, senderID, room, requestID, giftID, 2, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(first.GiftEffect, avatarKey) || repeated.GiftEffect != first.GiftEffect {
		t.Fatal("gift effect snapshot lost")
	}
	if repeated.OrderID != first.OrderID || repeated.AvailableCoin != 900 || first.RoomGiftCoins != 100 || repeated.RoomGiftCoins != 100 {
		t.Fatalf("gift retry was not idempotent: first=%#v repeated=%#v", first, repeated)
	}
	var giftMessageText string
	if err = db.QueryRowContext(ctx, "SELECT text_content FROM im_messages WHERE client_message_id=?", "live_gift:"+first.OrderID).Scan(&giftMessageText); err != nil {
		t.Fatal(err)
	}
	var giftPayload struct {
		Messages []map[string]any `json:"msg"`
	}
	if err = json.Unmarshal([]byte(giftMessageText), &giftPayload); err != nil {
		t.Fatal(err)
	}
	if len(giftPayload.Messages) != 1 || !strings.HasSuffix(fmt.Sprint(giftPayload.Messages[0]["uhead"]), avatarKey) {
		t.Fatal("trusted gift message lost the sender avatar")
	}
	if giftPayload.Messages[0]["ct"].(map[string]any)["votestotal"] != "100" {
		t.Fatal("missing settled room total in gift message")
	}
	if giftPayload.Messages[0]["ct"].(map[string]any)["giftsvga"] != first.GiftEffect {
		t.Fatal("broadcast lost gift effect")
	}
	if _, err = server.createLiveGift(ctx, senderID, room, requestID, giftID, 3, 50); !errors.Is(err, errLiveGiftRequestConflict) {
		t.Fatalf("idempotency key reuse was not rejected: %v", err)
	}

	var orderCount, ledgerCount, messageCount, outboxCount int
	var receiverID, senderBalance, hostBalance int64
	err = db.QueryRowContext(ctx, `
		SELECT
		  (SELECT COUNT(*) FROM live_gift_orders WHERE client_request_id=?),
		  (SELECT COUNT(*) FROM wallet_ledger_entries WHERE business_type='live_gift' AND business_id=?),
		  (SELECT COUNT(*) FROM im_messages WHERE client_message_id=?),
		  (SELECT COUNT(*) FROM outbox_events WHERE event_id=
		     (SELECT im_message_id FROM live_gift_orders WHERE order_no=?)),
		  (SELECT receiver_user_id FROM live_gift_orders WHERE order_no=?),
		  (SELECT available FROM wallet_accounts WHERE user_id=? AND currency='COIN'),
		  (SELECT available FROM wallet_accounts WHERE user_id=? AND currency='COIN')`,
		requestID, first.OrderID, "live_gift:"+first.OrderID, first.OrderID,
		first.OrderID, senderID, hostID,
	).Scan(
		&orderCount, &ledgerCount, &messageCount, &outboxCount,
		&receiverID, &senderBalance, &hostBalance,
	)
	if err != nil {
		t.Fatal(err)
	}
	if orderCount != 1 || ledgerCount != 2 || messageCount != 1 || outboxCount != 1 ||
		receiverID != hostID || senderBalance != 900 || hostBalance != 100 {
		t.Fatalf(
			"unexpected gift closure: order=%d ledger=%d message=%d outbox=%d receiver=%d balances=%d/%d",
			orderCount, ledgerCount, messageCount, outboxCount, receiverID, senderBalance, hostBalance,
		)
	}

	rollbackRoom := compatLiveRoom{
		ID: secondRoomID, HostUserID: hostID, RoomNo: roomNoWithoutIM,
	}
	if _, err = server.createLiveGift(
		ctx, senderID, rollbackRoom, rollbackRequestID, giftID, 1, 0,
	); err == nil {
		t.Fatal("gift without a live IM conversation unexpectedly succeeded")
	}
	err = db.QueryRowContext(ctx, `
		SELECT
		  (SELECT COUNT(*) FROM live_gift_orders WHERE client_request_id=?),
		  (SELECT COUNT(*) FROM wallet_ledger_entries
		   WHERE business_type='live_gift' AND user_id IN (?,?)),
		  (SELECT available FROM wallet_accounts WHERE user_id=? AND currency='COIN'),
		  (SELECT available FROM wallet_accounts WHERE user_id=? AND currency='COIN')`,
		rollbackRequestID, senderID, hostID, senderID, hostID,
	).Scan(&orderCount, &ledgerCount, &senderBalance, &hostBalance)
	if err != nil {
		t.Fatal(err)
	}
	if orderCount != 0 || ledgerCount != 2 || senderBalance != 900 || hostBalance != 100 {
		t.Fatalf(
			"failed gift did not roll back: order=%d ledger=%d balances=%d/%d",
			orderCount, ledgerCount, senderBalance, hostBalance,
		)
	}
	if addr := os.Getenv("CLAW_TEST_REDIS_ADDR"); addr != "" {
		t.Run("viewer and guest receive cumulative totals", func(t *testing.T) {
			rdb := redis.NewClient(&redis.Options{Addr: addr})
			defer rdb.Close()
			sessionID, _ := idgen.New()
			token := "viewer-" + suffix
			if _, e := db.ExecContext(ctx, "INSERT INTO user_sessions(id,user_id,token_hash,expires_at) VALUES(?,?,SHA2(?,256),NOW()+INTERVAL 1 HOUR)", sessionID, targetID, token); e != nil {
				t.Fatal(e)
			}
			defer db.ExecContext(ctx, "DELETE FROM user_sessions WHERE id=?", sessionID)
			mux := http.NewServeMux()
			im.NewHandler(im.New(db, rdb), auth.New(db), rdb).Register(mux)
			host := httptest.NewServer(mux)
			defer host.Close()
			open := func(path string) *websocket.Conn {
				conn, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(host.URL, "http")+path, nil)
				if e != nil {
					t.Fatal(e)
				}
				conn.SetReadDeadline(time.Now().Add(8 * time.Second))
				return conn
			}
			guest := open("/ws/room-coins?room=" + roomNo)
			defer guest.Close()
			viewer := open("/ws/im?live_room=" + roomNo)
			defer viewer.Close()
			if e := viewer.WriteJSON(map[string]any{"type": "auth", "uid": targetID, "token": token}); e != nil {
				t.Fatal(e)
			}
			for _, conn := range []*websocket.Conn{guest, viewer} {
				var ready map[string]any
				if e := conn.ReadJSON(&ready); e != nil || ready["type"] != "ready" {
					t.Fatalf("socket not ready: %v", e)
				}
			}
			next, e := server.createLiveGift(ctx, senderID, room, requestID+"-next", giftID, 1, 50)
			if e != nil || next.RoomGiftCoins != 150 {
				t.Fatalf("second gift: %v", e)
			}
			dispatchCtx, stop := context.WithCancel(ctx)
			defer stop()
			go im.NewDispatcher(db, rdb, slog.Default()).Run(dispatchCtx)
			for _, want := range []string{"100", "150"} {
				var public map[string]string
				if e = guest.ReadJSON(&public); e != nil || len(public) != 1 || public["votestotal"] != want {
					t.Fatalf("guest total %s: %v %v", want, public, e)
				}
				for {
					var event struct{ Data im.Message }
					if e = viewer.ReadJSON(&event); e != nil {
						t.Fatal(e)
					}
					if event.Data.MessageType != 100 {
						continue
					}
					var body struct {
						Msg []struct {
							Content struct {
								Total string `json:"votestotal"`
							} `json:"ct"`
						}
					}
					if e = json.Unmarshal([]byte(event.Data.TextContent), &body); e != nil || len(body.Msg) != 1 || body.Msg[0].Content.Total != want {
						t.Fatalf("viewer total %s: %v", want, e)
					}
					break
				}
			}
		})
	}

}
