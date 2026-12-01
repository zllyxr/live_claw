CREATE TABLE IF NOT EXISTS live_bot_settings (
    id TINYINT UNSIGNED NOT NULL PRIMARY KEY,
    interval_minutes SMALLINT UNSIGNED NOT NULL DEFAULT 1,
    version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    CHECK (id = 1 AND interval_minutes BETWEEN 1 AND 1440)
) ENGINE=InnoDB;

INSERT INTO live_bot_settings (id) VALUES (1)
ON DUPLICATE KEY UPDATE id = 1;

SET @ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'live_bot_phrases' AND column_name = 'version'),
    'SELECT 1', 'ALTER TABLE live_bot_phrases ADD COLUMN version BIGINT UNSIGNED NOT NULL DEFAULT 1');
PREPARE stmt FROM @ddl;
EXECUTE stmt;
DEALLOCATE PREPARE stmt;
