-- 0002: 上游 AI 服务配置
-- protocol 目前支持 openai（OpenAI Chat Completions 兼容协议），后续可扩展其他协议。
-- api_key 先以明文保存用于本地开发，生产环境应改为加密存储或由密钥管理系统注入。
CREATE TABLE IF NOT EXISTS upstreams (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    name VARCHAR(64) NOT NULL,
    protocol VARCHAR(32) NOT NULL DEFAULT 'openai',
    base_url VARCHAR(255) NOT NULL,
    api_key VARCHAR(512) NOT NULL,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    PRIMARY KEY (id),
    UNIQUE KEY uk_upstreams_name (name)
) ENGINE=InnoDB;
