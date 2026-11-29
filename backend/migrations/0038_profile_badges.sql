CREATE TABLE IF NOT EXISTS profile_badge_icons (
    slot tinyint unsigned NOT NULL PRIMARY KEY COMMENT '1-18 VIP, 19 official verification',
    object_key varchar(500) NOT NULL DEFAULT '',
    version int unsigned NOT NULL DEFAULT 0,
    CHECK (slot BETWEEN 1 AND 19)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT IGNORE INTO profile_badge_icons (slot) VALUES
    (1),(2),(3),(4),(5),(6),(7),(8),(9),(10),(11),(12),(13),(14),(15),(16),(17),(18),(19);

-- Both columns are added atomically. A retry after a lost migration receipt is safe.
SET @ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns
    WHERE table_schema=DATABASE() AND table_name='users' AND column_name='vip_level'),
    'SELECT 1',
    'ALTER TABLE users ADD COLUMN vip_level TINYINT UNSIGNED NOT NULL DEFAULT 0,
     ADD COLUMN official_verified BOOLEAN NOT NULL DEFAULT FALSE,
     ADD CONSTRAINT chk_users_vip_level CHECK (vip_level BETWEEN 0 AND 18),
     ADD CONSTRAINT chk_users_official_verified CHECK (official_verified IN (0,1))');
PREPARE profile_badge_ddl FROM @ddl;
EXECUTE profile_badge_ddl;
DEALLOCATE PREPARE profile_badge_ddl;
