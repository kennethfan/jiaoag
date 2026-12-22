package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTeamDirValidation(t *testing.T) {
	base := func(dir string) *Config {
		c := &Config{Server: Server{Listen: "127.0.0.1:8787", Token: "t"}, Team: Team{Dir: dir}}
		c.applyDefaults()
		return withProvider(c)
	}

	// 未配置：合法，Dir 保持空。
	if err := base("").ValidateServer(); err != nil {
		t.Fatalf("未配置 team.dir 应通过校验：%v", err)
	}

	// 目录不存在：校验失败并指出 team.dir。
	err := base(filepath.Join(t.TempDir(), "missing")).ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "team.dir") {
		t.Fatalf("不存在的 team.dir 应报错，实际 %v", err)
	}

	// 指向文件而不是目录：报错。
	file := filepath.Join(t.TempDir(), "file.txt")
	if werr := os.WriteFile(file, []byte("x"), 0o644); werr != nil {
		t.Fatal(werr)
	}
	err = base(file).ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("文件当作 team.dir 应报错，实际 %v", err)
	}

	// 合法目录：通过并把 ~ 展开写回。
	home := t.TempDir()
	setHome(t, home)
	teamDir := filepath.Join(home, "team")
	if merr := os.MkdirAll(teamDir, 0o755); merr != nil {
		t.Fatal(merr)
	}
	cfg := base("~/team")
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("合法的 team.dir 应通过：%v", err)
	}
	if cfg.Team.Dir != teamDir {
		t.Fatalf("team.dir 应展开 ~ 并写回，实际 %q，期望 %q", cfg.Team.Dir, teamDir)
	}
}
