-- Before the first chain transfer BEpusdt may send its own trade ID as
-- block_transaction_id. Repair derived references only for orders that have
-- signed non-payment evidence and no successful callback or wallet credit.
START TRANSACTION;

CREATE TEMPORARY TABLE bepusdt_placeholder_orders (
    id BIGINT UNSIGNED PRIMARY KEY
);

INSERT INTO bepusdt_placeholder_orders (id)
SELECT r.id
FROM recharge_orders r
JOIN payment_channels c ON c.id = r.channel_id AND c.provider = 'bepusdt'
WHERE r.status IN (0,1,3,4,6) AND r.paid_at IS NULL
  AND r.provider_order_no <> '' AND BINARY r.block_transaction_id = BINARY r.provider_order_no
  AND EXISTS (
      SELECT 1 FROM payment_callback_events e
      WHERE e.channel_id = r.channel_id AND e.order_no = r.order_no
        AND e.signature_valid = 1 AND e.process_status = 1 AND e.provider_status IN (1,3,6)
        AND BINARY e.provider_order_no = BINARY r.provider_order_no
        AND BINARY e.block_transaction_id = BINARY r.provider_order_no
  )
  AND NOT EXISTS (
      SELECT 1 FROM payment_callback_events e
      WHERE e.channel_id = r.channel_id AND e.order_no = r.order_no AND e.provider_status = 2
  )
  AND NOT EXISTS (
      SELECT 1 FROM wallet_ledger_entries l
      WHERE l.business_type = 'recharge' AND l.business_id = r.order_no
  )
FOR UPDATE OF r;

DELETE b FROM payment_callback_block_bindings b
JOIN recharge_orders r ON r.channel_id = b.channel_id AND r.order_no = b.order_no
JOIN bepusdt_placeholder_orders p ON p.id = r.id
WHERE BINARY b.provider_order_no = BINARY r.provider_order_no
  AND BINARY b.block_transaction_id = BINARY r.provider_order_no;

UPDATE recharge_orders r
JOIN bepusdt_placeholder_orders p ON p.id = r.id
SET r.block_transaction_id = '';

DROP TEMPORARY TABLE bepusdt_placeholder_orders;
COMMIT;
