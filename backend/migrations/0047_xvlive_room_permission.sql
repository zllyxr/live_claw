INSERT INTO admin_permissions (permission_key, name, module, action, description)
VALUES ('live.rooms.xvlive', '扩展直播间来源至 XV Live', 'live', 'rooms.xvlive', '配合直播间查看和管理权限，可操作 XV Live 房间')
ON DUPLICATE KEY UPDATE name=VALUES(name),description=VALUES(description);
