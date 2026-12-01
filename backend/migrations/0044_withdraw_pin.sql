ALTER TABLE users
    ADD COLUMN withdraw_pin_hash varchar(255) CHARACTER SET ascii COLLATE ascii_bin NULL,
    ADD COLUMN withdraw_pin_failures tinyint unsigned NOT NULL DEFAULT 0,
    ADD COLUMN withdraw_pin_window_until datetime(3) NULL;
