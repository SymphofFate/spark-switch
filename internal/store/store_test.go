package store

import (
	"context"
	"strings"
	"testing"
)

func TestParseMigrationVersion(t *testing.T) {
	cases := []struct {
		name    string
		want    uint64
		wantErr bool
	}{
		{name: "0001_create_request_logs.sql", want: 1},
		{name: "20261218_add_index.sql", want: 20261218},
		{name: "create_request_logs.sql", wantErr: true},
		{name: "_create_request_logs.sql", wantErr: true},
		{name: "abc_create_request_logs.sql", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMigrationVersion(tc.name)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseMigrationVersion(%q) 期望返回错误，实际返回 %d", tc.name, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMigrationVersion(%q) 返回错误: %v", tc.name, err)
			}
			if got != tc.want {
				t.Fatalf("parseMigrationVersion(%q) = %d，期望 %d", tc.name, got, tc.want)
			}
		})
	}
}

func TestEmbeddedMigrationCreatesRequestLogs(t *testing.T) {
	content, err := migrationFS.ReadFile("migrations/0001_create_request_logs.sql")
	if err != nil {
		t.Fatalf("读取内嵌迁移失败: %v", err)
	}
	sql := string(content)
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS request_logs",
		"request_id",
		"prompt_tokens",
		"completion_tokens",
		"total_tokens",
		"created_at",
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("迁移 SQL 缺少 %q", want)
		}
	}
}

func TestEmbeddedAIConfigMigrations(t *testing.T) {
	checks := map[string][]string{
		"migrations/0002_create_upstreams.sql": {
			"CREATE TABLE IF NOT EXISTS upstreams",
			"protocol",
			"base_url",
			"api_key",
		},
		"migrations/0003_create_ai_models.sql": {
			"CREATE TABLE IF NOT EXISTS ai_models",
			"model_code",
			"upstream_id",
			"FOREIGN KEY",
		},
		"migrations/0004_alter_request_logs_user_and_model_code.sql": {
			"ALTER TABLE request_logs",
			"CHANGE COLUMN model model_code",
			"ADD COLUMN user_id",
		},
		"migrations/0005_add_ai_models_upstream_model.sql": {
			"ALTER TABLE ai_models",
			"ADD COLUMN upstream_model",
		},
		"migrations/0006_backfill_ai_models_upstream_model.sql": {
			"UPDATE ai_models",
			"SET upstream_model = model_code",
		},
		"migrations/0007_create_users.sql": {
			"CREATE TABLE IF NOT EXISTS users",
			"username",
			"password_hash",
			"display_name",
			"role",
			"enabled",
			"UNIQUE KEY uk_users_username",
		},
		"migrations/0008_add_request_logs_user_fk.sql": {
			"ALTER TABLE request_logs",
			"FOREIGN KEY",
			"REFERENCES users",
			"ON DELETE SET NULL",
		},
		"migrations/0009_use_email_for_users.sql": {
			"ALTER TABLE users",
			"CHANGE COLUMN username email",
			"RENAME INDEX uk_users_username TO uk_users_email",
		},
	}

	for path, wants := range checks {
		content, err := migrationFS.ReadFile(path)
		if err != nil {
			t.Fatalf("读取内嵌迁移 %s 失败: %v", path, err)
		}
		sql := string(content)
		for _, want := range wants {
			if !strings.Contains(sql, want) {
				t.Fatalf("%s 缺少 %q", path, want)
			}
		}
	}
}

func TestNormalizeModelUpstreamName(t *testing.T) {
	// 旧版本服务或手工 SQL 写入的模型可能没有 upstream_model，此时回退为 model_code。
	got := normalizeModelUpstreamName(AIModel{ModelCode: "deepseek-flash"})
	if got.UpstreamModel != "deepseek-flash" {
		t.Fatalf("空 upstream_model 回退结果 = %q，期望 deepseek-flash", got.UpstreamModel)
	}

	got = normalizeModelUpstreamName(AIModel{ModelCode: "promo", UpstreamModel: "gpt-4o-mini"})
	if got.UpstreamModel != "gpt-4o-mini" {
		t.Fatalf("已有 upstream_model 被改写为 %q", got.UpstreamModel)
	}
}

func TestOpenMySQLRejectsEmptyDSN(t *testing.T) {
	if _, err := OpenMySQL(context.Background(), ""); err == nil {
		t.Fatal("空 DSN 期望返回错误")
	}
}

func TestInsertRequestLogRequiresStore(t *testing.T) {
	var s *MySQLStore
	if err := s.InsertRequestLog(context.Background(), RequestLog{}); err == nil {
		t.Fatal("nil store 期望返回错误")
	}
}
