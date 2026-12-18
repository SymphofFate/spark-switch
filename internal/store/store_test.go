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
