ALTER TABLE withdraw_orders
    ADD COLUMN client_trace_id varchar(100) CHARACTER SET ascii COLLATE ascii_bin NULL,
    ADD UNIQUE KEY uk_withdraw_user_trace (user_id, client_trace_id);
