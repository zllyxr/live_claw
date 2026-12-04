-- In-play (滚球) quotes for API-Football fixtures already in the catalog.
-- Pre-match and in-play markets share the market tables and are separated by
-- phase. Option status 2 is a visible but temporarily suspended quote.
-- quote_version changes whenever a client-visible price or status changes;
-- an in-play bet must name the version it confirmed.
-- regular_*_score is the authoritative 90-minute result used for settlement;
-- result_status 2 keeps a finished fixture pending manual review when that
-- result is not available (for example after extra time without fulltime data).

ALTER TABLE sports_matches
    ADD COLUMN live_period varchar(10) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT ''
        COMMENT 'upstream period: 1H, HT, 2H, ET, BT, P, SUSP, INT, FT' AFTER match_status,
    ADD COLUMN live_elapsed smallint unsigned NULL AFTER live_period,
    ADD COLUMN live_feed_state tinyint unsigned NOT NULL DEFAULT 0
        COMMENT '0 absent, 1 open, 2 blocked, 3 stopped, 4 finished' AFTER live_elapsed,
    ADD COLUMN live_quote_updated_at datetime(3) NULL COMMENT 'upstream odds update time' AFTER live_feed_state,
    ADD COLUMN live_quote_received_at datetime(3) NULL COMMENT 'last complete snapshot containing this fixture' AFTER live_quote_updated_at,
    ADD COLUMN regular_home_score smallint NULL AFTER away_score,
    ADD COLUMN regular_away_score smallint NULL AFTER regular_home_score,
    ADD COLUMN result_status tinyint unsigned NOT NULL DEFAULT 0
        COMMENT '0 pending, 1 confirmed, 2 manual review' AFTER regular_away_score,
    ADD KEY idx_sports_live_feed (live_feed_state, settle_status);

ALTER TABLE sports_markets
    ADD COLUMN phase varchar(10) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'prematch' AFTER match_id,
    ADD COLUMN source_bet_id int unsigned NULL AFTER settlement_rule,
    ADD CONSTRAINT chk_sports_markets_phase CHECK (phase IN ('prematch','live'));

ALTER TABLE sports_market_options
    ADD COLUMN quote_version bigint unsigned NOT NULL DEFAULT 1 AFTER odds_scaled;

ALTER TABLE sports_bet_items
    ADD COLUMN phase varchar(10) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT 'prematch' AFTER option_id,
    ADD COLUMN quote_version bigint unsigned NOT NULL DEFAULT 0 AFTER odds_scaled,
    ADD COLUMN match_score varchar(12) NOT NULL DEFAULT '' COMMENT 'score when the bet was accepted' AFTER quote_version,
    ADD COLUMN match_elapsed smallint unsigned NULL AFTER match_score;

-- Matches already finalized by the scheduler before this migration were settled
-- from the final total score; record that result as confirmed.
UPDATE sports_matches
SET result_status=1
WHERE settle_status<>0 AND match_status='FT';
