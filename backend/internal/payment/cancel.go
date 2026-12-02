package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/zllyxr/live_claw/backend/internal/paymentconfig"
)

// CancelRecharge requires the order owner's ID on both portals. The admin caller
// records its audit in the same transaction as the local status change.
func (s *Service) CancelRecharge(ctx context.Context, userID int64, orderNo, reason string, audit func(*sql.Tx, int64, int) error) error {
	if userID < 1 || len(orderNo) != 26 || strings.TrimSpace(reason) == "" || len([]rune(reason)) > 500 {
		return ErrInvalidRequest
	}
	var trace sql.NullString
	var provider string
	err := s.db.QueryRowContext(ctx, `
    SELECT r.client_trace_id,c.provider FROM recharge_orders r
    JOIN payment_channels c ON c.id=r.channel_id
    WHERE r.user_id=? AND r.order_no=?`, userID, orderNo).Scan(&trace, &provider)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOrderNotFound
	}
	if err != nil {
		return err
	}
	// Creation contacts the gateway before it saves the trade ID. Wait for that
	// operation, including retries of the original client trace, to finish.
	if provider == "bepusdt" && trace.String != "" {
		unlock, err := s.lockCreateTrace(ctx, userID, trace.String)
		if err != nil {
			return err
		}
		defer unlock()
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id, channelID int64
	var status int
	var trade sql.NullString
	var block, checkout string
	var snapshot []byte
	var expired bool
	err = tx.QueryRowContext(ctx, `
    SELECT id,channel_id,status,provider_order_no,block_transaction_id,payment_url,
           provider_config_ciphertext,COALESCE(expires_at<=CURRENT_TIMESTAMP(3),FALSE)
    FROM recharge_orders WHERE user_id=? AND order_no=? FOR UPDATE`, userID, orderNo).
		Scan(&id, &channelID, &status, &trade, &block, &checkout, &snapshot, &expired)
	if err != nil {
		return err
	}
	if status == OrderStatusCancelled {
		return nil
	}
	if (status != OrderStatusCreated && status != OrderStatusPaying) || block != "" {
		return ErrNotCancellable
	}
	switch provider {
	case "manual_bank":
		var proof bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM payment_bank_proofs WHERE recharge_order_id=?)", id).Scan(&proof); err != nil {
			return err
		}
		if proof || expired {
			return ErrNotCancellable
		}
		if _, err = tx.ExecContext(ctx, "UPDATE payment_bank_order_details SET close_reason=? WHERE recharge_order_id=?", reason, id); err != nil {
			return err
		}
	case "bepusdt":
		if trade.String == "" {
			if checkout != "" {
				return ErrProvider
			}
			// An unpublished checkout has no client-facing payment instructions.
			break
		}
		var current []byte
		if err = tx.QueryRowContext(ctx, "SELECT config_ciphertext FROM payment_channels WHERE id=?", channelID).Scan(&current); err != nil {
			return err
		}
		config, currentErr := s.cipher.Decrypt(USDTChannelKey, current)
		if len(snapshot) > 0 {
			original, err := s.cipher.Decrypt(providerSnapshotScope(orderNo), snapshot)
			if err != nil {
				return ErrChannelNotReady
			}
			if currentErr == nil && original.APIBaseURL == config.APIBaseURL {
				original.APIToken = config.APIToken
			}
			config = original
		} else if currentErr != nil {
			return ErrChannelNotReady
		}
		if err = s.client.cancelTransaction(ctx, config, orderNo, trade.String); err != nil {
			return err
		}

	default:
		// Legacy local orders have no external checkout to close.
		if trade.String != "" || checkout != "" {
			return ErrNotCancellable
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE recharge_orders SET status=?,closed_at=CURRENT_TIMESTAMP(3),failure_reason=?,payment_url='' WHERE id=?`, OrderStatusCancelled, reason, id); err != nil {
		return err
	}
	if audit != nil {
		if err = audit(tx, id, status); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (c *bepusdtClient) cancelTransaction(ctx context.Context, config paymentconfig.ChannelConfig, orderNo, tradeID string) error {
	raw, requestErr := c.request(ctx, config, "/api/v1/order/cancel-transaction", map[string]any{"trade_id": tradeID}, true)
	var result struct {
		StatusCode int `json:"status_code"`
		Data       struct {
			TradeID string `json:"trade_id"`
		} `json:"data"`
	}
	if requestErr == nil && json.Unmarshal(raw, &result) == nil && result.StatusCode == http.StatusOK && result.Data.TradeID == tradeID {
		return nil
	}
	// A lost acknowledgement or a rolled-back local transaction can leave the
	// gateway already cancelled. Only accept that state for this exact order.
	raw, err := c.request(ctx, config, "/api/v1/pay/info", map[string]any{"trade_id": tradeID}, false)
	if err != nil {
		return err
	}
	var info struct {
		StatusCode int `json:"status_code"`
		Data       struct {
			TradeID string      `json:"trade_id"`
			OrderID string      `json:"order_id"`
			Status  json.Number `json:"status"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &info) != nil || info.StatusCode != http.StatusOK || info.Data.TradeID != tradeID || info.Data.OrderID != orderNo {
		return ErrProvider
	}
	switch info.Data.Status.String() {
	case "4":
		return nil
	case "2", "3", "5", "6":
		return ErrNotCancellable
	default:
		return ErrProvider
	}
}
