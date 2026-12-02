INSERT INTO admin_permissions (permission_key, name, module, action, description)
VALUES
    ('live.bot.read', '查看直播机器人', 'live', 'bot.read', '查看全局发言间隔，搜索和查看话术模板'),
    ('live.bot.settings.write', '调整机器人发言间隔', 'live', 'bot.settings.write', '包含查看权限，可调整所有直播间每个账号的发言间隔'),
    ('live.bot.phrases.write', '编辑机器人话术', 'live', 'bot.phrases.write', '包含查看权限，可新增、编辑、启用和停用话术模板')
ON DUPLICATE KEY UPDATE name=VALUES(name), description=VALUES(description);

-- Preserve existing bot access when replacing the shared live permissions.
INSERT IGNORE INTO admin_role_permissions (role_id, permission_id)
SELECT existing.role_id, bot.id
FROM admin_role_permissions existing
JOIN admin_permissions legacy ON legacy.id = existing.permission_id
JOIN admin_permissions bot ON
    (legacy.permission_key = 'live.read' AND bot.permission_key = 'live.bot.read')
    OR (legacy.permission_key = 'live.write' AND bot.permission_key IN ('live.bot.settings.write', 'live.bot.phrases.write'));
