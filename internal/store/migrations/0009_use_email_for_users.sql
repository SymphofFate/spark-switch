-- 0009: 用户主账号登录标识由 username 改为 email
-- email 唯一、保存前统一转成小写；已有的 username 值会保留为 email 值。
-- 当前用户体系尚未发布，本地测试库 users 为空；新库会按 0007 -> 0009 的顺序完成转换。
ALTER TABLE users
    CHANGE COLUMN username email VARCHAR(254) NOT NULL,
    RENAME INDEX uk_users_username TO uk_users_email;
