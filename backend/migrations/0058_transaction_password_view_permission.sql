INSERT INTO admin_permissions (permission_key,name,module,action,description)
VALUES ('users.transaction_password.read','查看用户交易密码','users','read','重新验证当前管理员密码后查看单个用户交易密码，并记录审计')
ON DUPLICATE KEY UPDATE name=VALUES(name),description=VALUES(description);

INSERT IGNORE INTO admin_role_permissions (role_id,permission_id)
SELECT role.id,permission.id FROM admin_roles role
JOIN admin_permissions permission ON permission.permission_key='users.transaction_password.read'
WHERE role.role_key='super_admin';
