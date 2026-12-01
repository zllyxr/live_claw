INSERT INTO admin_permissions (permission_key, name, module, action, description)
VALUES ('live.rooms.stripchat', '管理 Stripchat 直播来源', 'live', 'rooms.stripchat', '配合直播间查看和管理权限，可操作 Stripchat 房间')
ON DUPLICATE KEY UPDATE name=VALUES(name),description=VALUES(description);
