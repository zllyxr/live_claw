INSERT INTO admin_permissions (permission_key, name, module, action, description)
VALUES
    ('live.rooms.read', '查看抖音直播间', 'live', 'rooms.read', '查看全站抖音直播间及拉流状态'),
    ('live.rooms.write', '管理抖音直播间', 'live', 'rooms.write', '选择主播、新增、编辑、上线或停用全站抖音直播间')
ON DUPLICATE KEY UPDATE
    name = VALUES(name), module = VALUES(module), action = VALUES(action), description = VALUES(description);
