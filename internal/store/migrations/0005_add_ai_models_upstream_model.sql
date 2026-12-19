-- 0005: 模型别名与上游模型名映射
-- model_code 是客户端请求和日志使用的模型代号；upstream_model 是实际发给上游的模型名。
-- 先增加带空字符串默认值的列，随后由 0006 为已有模型回填为 model_code。
ALTER TABLE ai_models
    ADD COLUMN upstream_model VARCHAR(128) NOT NULL DEFAULT '' AFTER model_code;
