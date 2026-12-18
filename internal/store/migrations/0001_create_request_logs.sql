-- 0001: 请求日志与 token 用量表
-- 只记录请求元信息和 token 数量，不保存请求/响应正文、提示词或任何密钥。
CREATE TABLE IF NOT EXISTS request_logs (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    request_id CHAR(32) NOT NULL,
    model VARCHAR(128) NOT NULL,
    status_code SMALLINT UNSIGNED NOT NULL,
    duration_ms BIGINT UNSIGNED NOT NULL,
    usage_found TINYINT(1) NOT NULL DEFAULT 0,
    prompt_tokens INT UNSIGNED NOT NULL DEFAULT 0,
    completion_tokens INT UNSIGNED NOT NULL DEFAULT 0,
    total_tokens INT UNSIGNED NOT NULL DEFAULT 0,
    cached_tokens INT UNSIGNED NOT NULL DEFAULT 0,
    reasoning_tokens INT UNSIGNED NOT NULL DEFAULT 0,
    created_at DATETIME(3) NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uk_request_logs_request_id (request_id),
    KEY idx_request_logs_created_at (created_at),
    KEY idx_request_logs_model_created_at (model, created_at)
) ENGINE=InnoDB;
