-- The editorial video catalogue is independent of user-created social posts.
CREATE TABLE IF NOT EXISTS video_categories (
    id bigint unsigned NOT NULL AUTO_INCREMENT,
    name varchar(30) NOT NULL,
    sort_order int NOT NULL DEFAULT 0,
    status tinyint unsigned NOT NULL DEFAULT 1,
    version bigint unsigned NOT NULL DEFAULT 1,
    created_at datetime(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at datetime(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_video_category_name (name),
    KEY idx_video_category_order (status, sort_order DESC, id),
    CHECK (status IN (0,1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

CREATE TABLE IF NOT EXISTS catalog_videos (
    id bigint unsigned NOT NULL AUTO_INCREMENT,
    upload_key varchar(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    category_id bigint unsigned NOT NULL,
    title varchar(80) NOT NULL,
    video_asset_id bigint unsigned NOT NULL,
    cover_asset_id bigint unsigned NOT NULL,
    sort_order int NOT NULL DEFAULT 0,
    status tinyint unsigned NOT NULL DEFAULT 0 COMMENT '0 offline, 1 published',
    version bigint unsigned NOT NULL DEFAULT 1,
    created_at datetime(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at datetime(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_catalog_upload (upload_key),
    KEY idx_catalog_all (status, sort_order DESC, id DESC),
    KEY idx_catalog_category (category_id, status, sort_order DESC, id DESC),
    CONSTRAINT fk_catalog_category FOREIGN KEY (category_id) REFERENCES video_categories(id),
    CONSTRAINT fk_catalog_video FOREIGN KEY (video_asset_id) REFERENCES media_assets(id),
    CONSTRAINT fk_catalog_cover FOREIGN KEY (cover_asset_id) REFERENCES media_assets(id),
    CHECK (status IN (0,1))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci;

INSERT INTO admin_permissions (permission_key,name,module,action,description) VALUES
    ('videos.read', '查看视频', 'videos','read','查看分类、视频列表和预览'),
    ('videos.categories.write', '管理视频分类', 'videos','categories.write','包含查看权限，可新增、编辑、排序、启停及删除空分类'),
    ('videos.write', '管理视频', 'videos','write','包含查看权限，可上传视频和封面、编辑、调整分类和排序、上下架及移除视频')
ON DUPLICATE KEY UPDATE name=VALUES(name),description=VALUES(description);

INSERT IGNORE INTO admin_role_permissions (role_id,permission_id)
SELECT role.id,permission.id FROM admin_roles role
JOIN admin_permissions permission ON permission.permission_key IN ('videos.read','videos.categories.write','videos.write')
WHERE role.role_key='super_admin';
