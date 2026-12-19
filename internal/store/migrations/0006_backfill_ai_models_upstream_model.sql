-- 0006: 兼容已有数据，默认把 model_code 作为上游模型名，保持原有行为
UPDATE ai_models
SET upstream_model = model_code
WHERE upstream_model = '';
