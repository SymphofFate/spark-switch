-- 0008: 请求日志关联用户
-- request_logs.user_id 现在对应 users.id；删除用户时保留历史日志，并把 user_id 置为 NULL。
ALTER TABLE request_logs
    ADD CONSTRAINT fk_request_logs_user_id FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE SET NULL;
