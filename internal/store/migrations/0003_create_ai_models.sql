-- 0003: 模型路由表
-- model_code 是客户端请求体里的 model 代号，同时也作为发往上游的模型名。
-- 一个模型必须指向一个上游；upstream_id 通过外键关联 upstreams。
CREATE TABLE IF NOT EXISTS ai_models (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    model_code VARCHAR(64) NOT NULL,
    upstream_id BIGINT UNSIGNED NOT NULL,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_ai_models_model_code (model_code),
    KEY idx_ai_models_upstream_id (upstream_id),
    CONSTRAINT fk_ai_models_upstream_id FOREIGN KEY (upstream_id) REFERENCES upstreams (id)
) ENGINE=InnoDB;
