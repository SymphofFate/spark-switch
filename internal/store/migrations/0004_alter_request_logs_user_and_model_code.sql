-- 0004: 请求日志预留用户主键和模型代号
-- user_id 暂时没有用户表和外键，先保留为可空列，后续接入用户体系时填充。
-- 原 model 列统一改名为 model_code，与 ai_models.model_code 的命名保持一致。
ALTER TABLE request_logs
    CHANGE COLUMN model model_code VARCHAR(128) NOT NULL,
    ADD COLUMN user_id BIGINT UNSIGNED NULL AFTER id,
    ADD KEY idx_request_logs_user_id (user_id);
