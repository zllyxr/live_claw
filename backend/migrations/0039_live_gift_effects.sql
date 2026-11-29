SET @gift_ddl = (SELECT IF(COUNT(*) = 0,
    'ALTER TABLE live_gifts ADD COLUMN effect_asset_id bigint unsigned NOT NULL DEFAULT 0', 'SELECT 1')
    FROM information_schema.columns WHERE table_schema = DATABASE()
    AND table_name = 'live_gifts' AND column_name = 'effect_asset_id');
PREPARE gift_stmt FROM @gift_ddl;
EXECUTE gift_stmt;
DEALLOCATE PREPARE gift_stmt;

SET @gift_ddl = (SELECT IF(COUNT(*) = 0,
    'ALTER TABLE live_gifts ADD COLUMN version bigint unsigned NOT NULL DEFAULT 1', 'SELECT 1')
    FROM information_schema.columns WHERE table_schema = DATABASE()
    AND table_name = 'live_gifts' AND column_name = 'version');
PREPARE gift_stmt FROM @gift_ddl;
EXECUTE gift_stmt;
DEALLOCATE PREPARE gift_stmt;

SET @gift_ddl = (SELECT IF(COUNT(*) = 0,
    'ALTER TABLE live_gift_orders ADD COLUMN gift_effect_url varchar(1000) NOT NULL DEFAULT ''''', 'SELECT 1')
    FROM information_schema.columns WHERE table_schema = DATABASE()
    AND table_name = 'live_gift_orders' AND column_name = 'gift_effect_url');
PREPARE gift_stmt FROM @gift_ddl;
EXECUTE gift_stmt;
DEALLOCATE PREPARE gift_stmt;
