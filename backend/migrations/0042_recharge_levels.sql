CREATE TABLE IF NOT EXISTS vip_recharge_policy (
    id TINYINT UNSIGNED NOT NULL PRIMARY KEY,
    version BIGINT UNSIGNED NOT NULL DEFAULT 1,
    rules JSON NOT NULL,
    CHECK (id = 1)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT IGNORE INTO vip_recharge_policy(id,rules) VALUES (1,JSON_ARRAY());

-- Keep the existing hand-assigned VIP level separate from earned promotions.
SET @ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns
    WHERE table_schema=DATABASE() AND table_name='users' AND column_name='recharge_vip_level'),
    'SELECT 1',
    'ALTER TABLE users ADD COLUMN recharge_vip_level TINYINT UNSIGNED NOT NULL DEFAULT 0,
     ADD CONSTRAINT chk_users_recharge_vip CHECK (recharge_vip_level BETWEEN 0 AND 18)');
PREPARE recharge_vip_ddl FROM @ddl;
EXECUTE recharge_vip_ddl;
DEALLOCATE PREPARE recharge_vip_ddl;
