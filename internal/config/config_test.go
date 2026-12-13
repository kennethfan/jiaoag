package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// setHome 把用户主目录指到临时目录，让 ~ 展开可断言。
//
// Windows 上 os.UserHomeDir 读的是 USERPROFILE 而不是 HOME，只设 HOME 时
// 测试会拿真实主目录去比较，CI 里必挂。
func setHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	if runtime.GOOS != "windows" {
		return
	}
	t.Setenv("USERPROFILE", dir)
	volume := filepath.VolumeName(dir)
	t.Setenv("HOMEDRIVE", volume)
	t.Setenv("HOMEPATH", strings.TrimPrefix(dir, volume))
}

const minimalYAML = `server:
  listen: 127.0.0.1:9999
  token: literal-token
providers:
  - name: p
    type: openai
    base_url: http://127.0.0.1:1/v1
    model: m
    api_key: k
`

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("写入临时配置: %v", err)
	}
	return p
}

func TestLoadMissingFileIsActionable(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err == nil {
		t.Fatal("期望报错")
	}
	if !strings.Contains(err.Error(), "配置文件不存在") || !strings.Contains(err.Error(), "-init") {
		t.Fatalf("错误信息不可操作: %v", err)
	}
}

func TestMaxRoundsZeroMeansUnlimited(t *testing.T) {
	cfg, err := Load(writeTemp(t, strings.Replace(minimalYAML, "providers:", "agent:\n  max_rounds: 0\nproviders:", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Agent.MaxRoundsValue(); got != 0 {
		t.Fatalf("显式 0 应保留为「不限制」，实际 %d", got)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("0 应通过校验：%v", err)
	}

	cfg, err = Load(writeTemp(t, strings.Replace(minimalYAML, "providers:", "agent:\n  max_rounds: -1\nproviders:", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	err = cfg.ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "不能为负数") {
		t.Fatalf("负数应报错，得到 %v", err)
	}
}

func TestStoragePathsExpandHome(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	yaml := strings.Replace(minimalYAML, "providers:",
		"storage:\n  db_path: ~/data/jiaoag.db\n  output_dir: ~/out\nproviders:", 1)
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	if want := filepath.Join(home, "data", "jiaoag.db"); cfg.Storage.DBPath != want {
		t.Fatalf("db_path = %q，期望 %q", cfg.Storage.DBPath, want)
	}
	if want := filepath.Join(home, "out"); cfg.Storage.OutputDir != want {
		t.Fatalf("output_dir = %q，期望 %q", cfg.Storage.OutputDir, want)
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.MaxRoundsValue() != 24 {
		t.Errorf("MaxRounds = %d，期望 24", cfg.Agent.MaxRoundsValue())
	}
	if cfg.Agent.CommandTimeoutSeconds != 120 {
		t.Errorf("CommandTimeoutSeconds = %d，期望 120", cfg.Agent.CommandTimeoutSeconds)
	}
	if !strings.HasSuffix(cfg.Storage.DBPath, "jiaoag.db") {
		t.Errorf("DBPath = %q，期望以 jiaoag.db 结尾", cfg.Storage.DBPath)
	}
	if !strings.HasSuffix(cfg.Storage.OutputDir, "outputs") {
		t.Errorf("OutputDir = %q，期望以 outputs 结尾", cfg.Storage.OutputDir)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
}

func TestValidateServerRequiresProviders(t *testing.T) {
	cfg, err := Load(writeTemp(t, "server:\n  listen: 127.0.0.1:1\n  token: t\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "providers") {
		t.Fatalf("期望 providers 缺失错误，得到 %v", err)
	}
	if err := cfg.ValidateClient(); err != nil {
		t.Fatalf("客户端不应要求 providers: %v", err)
	}
}

func TestValidateServerRejectsUnknownProviderType(t *testing.T) {
	cfg, err := Load(writeTemp(t, strings.Replace(minimalYAML, "type: openai", "type: gemini", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	err = cfg.ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "type 必须是") {
		t.Fatalf("期望 type 校验错误，得到 %v", err)
	}
}

func TestValidateServerRejectsUnresolvableKey(t *testing.T) {
	cfg, err := Load(writeTemp(t, strings.Replace(minimalYAML, "api_key: k", "api_key: $JIAOAG_DEFINITELY_UNSET", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	err = cfg.ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "环境变量 JIAOAG_DEFINITELY_UNSET 未设置") {
		t.Fatalf("期望环境变量错误，得到 %v", err)
	}
}

func TestValidateServerAPIKeys(t *testing.T) {
	cfg, err := Load(writeTemp(t, strings.Replace(minimalYAML, "api_key: k", "api_keys:\n      - k1\n      - k2", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("多 key 配置应通过校验：%v", err)
	}
	if len(cfg.Providers[0].APIKeys) != 2 {
		t.Fatalf("api_keys 未解析：%+v", cfg.Providers[0].APIKeys)
	}

	// 列表里任何一个 key 解析失败都要指出下标，且不回显明文。
	cfg, err = Load(writeTemp(t, strings.Replace(minimalYAML, "api_key: k", "api_keys:\n      - k1\n      - $JIAOAG_NO_SUCH_KEY", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	err = cfg.ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "api_keys[1]") {
		t.Fatalf("期望指出 api_keys[1] 的错误，得到 %v", err)
	}

	// api_key 与 api_keys 都不配是配置错误，不能等到第一次请求才暴露。
	cfg, err = Load(writeTemp(t, strings.Replace(minimalYAML, "    api_key: k\n", "", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	err = cfg.ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "至少要配置一个") {
		t.Fatalf("期望缺少 key 的校验错误，得到 %v", err)
	}
}

func TestSecretResolve(t *testing.T) {
	t.Run("明文", func(t *testing.T) {
		got, err := Secret("plain").Resolve()
		if err != nil || got != "plain" {
			t.Fatalf("got=%q err=%v", got, err)
		}
	})

	t.Run("环境变量", func(t *testing.T) {
		t.Setenv("JIAOAG_TEST_SECRET", "from-env")
		got, err := Secret("$JIAOAG_TEST_SECRET").Resolve()
		if err != nil || got != "from-env" {
			t.Fatalf("got=%q err=%v", got, err)
		}
	})

	t.Run("文件", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "key")
		if err := os.WriteFile(p, []byte("  from-file\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Secret("file:" + p).Resolve()
		if err != nil || got != "from-file" {
			t.Fatalf("got=%q err=%v", got, err)
		}
	})

	t.Run("空值", func(t *testing.T) {
		if _, err := Secret("").Resolve(); err == nil {
			t.Fatal("期望报错")
		}
	})

	t.Run("隐藏明文", func(t *testing.T) {
		if got := Secret("super-secret").String(); strings.Contains(got, "super-secret") {
			t.Fatalf("String() 泄漏了明文: %s", got)
		}
	})
}

func TestWriteExampleRefusesOverwrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yaml")
	if err := WriteExample(p); err != nil {
		t.Fatalf("首次写入: %v", err)
	}
	if err := WriteExample(p); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("期望拒绝覆盖，得到 %v", err)
	}
	if _, err := Load(p); err != nil {
		t.Fatalf("样例配置应当能被 Load 解析: %v", err)
	}
}

func TestProviderTimeoutAndRetriesDefaults(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p := cfg.Providers[0]
	if p.TimeoutSeconds != nil || p.MaxRetries != nil {
		t.Fatalf("未配置时字段应保持 nil：%+v", p)
	}
	if got := p.Timeout(); got != 120*time.Second {
		t.Errorf("Timeout() = %s，期望 120s", got)
	}
	if got := p.Retries(); got != 2 {
		t.Errorf("Retries() = %d，期望 2", got)
	}
}

func TestProviderTimeoutAndRetriesExplicitZero(t *testing.T) {
	// max_retries 显式 0 与「未配置」语义不同：前者表示不重试。
	yaml := strings.Replace(minimalYAML, "api_key: k",
		"api_key: k\n    timeout_seconds: 30\n    max_retries: 0", 1)
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p := cfg.Providers[0]
	if got := p.Timeout(); got != 30*time.Second {
		t.Errorf("Timeout() = %s，期望 30s", got)
	}
	if got := p.Retries(); got != 0 {
		t.Errorf("Retries() = %d，期望 0（显式不重试）", got)
	}
}

func TestValidateServerRejectsBadProviderLimits(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  string
	}{
		{"超时为零", "timeout_seconds: 0", "timeout_seconds"},
		{"超时为负", "timeout_seconds: -5", "timeout_seconds"},
		{"重试为负", "max_retries: -1", "max_retries"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			yaml := strings.Replace(minimalYAML, "api_key: k", "api_key: k\n    "+tc.extra, 1)
			cfg, err := Load(writeTemp(t, yaml))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			err = cfg.ValidateServer()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("期望 %q 校验错误，得到 %v", tc.want, err)
			}
		})
	}
}

func TestValidateServerAllowsZeroRetries(t *testing.T) {
	yaml := strings.Replace(minimalYAML, "api_key: k", "api_key: k\n    max_retries: 0", 1)
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("max_retries=0 应合法：%v", err)
	}
}

func TestContextBudgetDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.ContextBudgetTokens != DefaultContextBudgetTokens {
		t.Fatalf("默认 token 预算 = %d，期望 %d", cfg.Agent.ContextBudgetTokens, DefaultContextBudgetTokens)
	}
	if got := cfg.Agent.ContextBudgetTokenValue(); got != DefaultContextBudgetTokens {
		t.Fatalf("生效预算 = %d，期望 %d", got, DefaultContextBudgetTokens)
	}

	// 旧写法仍然有效，按 2 字符/token 折算。
	legacy := strings.Replace(minimalYAML, "providers:", "agent:\n  context_budget_chars: 40000\nproviders:", 1)
	cfg, err = Load(writeTemp(t, legacy))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Agent.ContextBudgetTokenValue(); got != 20000 {
		t.Fatalf("chars 折算预算 = %d，期望 20000", got)
	}

	// 两个都配时以 token 为准。
	both := strings.Replace(minimalYAML, "providers:", "agent:\n  context_budget_chars: 40000\n  context_budget_tokens: 5000\nproviders:", 1)
	cfg, err = Load(writeTemp(t, both))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Agent.ContextBudgetTokenValue(); got != 5000 {
		t.Fatalf("双配置时预算 = %d，期望 5000", got)
	}

	tooSmall := strings.Replace(minimalYAML, "providers:", "agent:\n  context_budget_tokens: 500\nproviders:", 1)
	cfg, err = Load(writeTemp(t, tooSmall))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "context_budget_tokens") {
		t.Fatalf("过小的 token 预算应校验失败，得到 %v", err)
	}

	legacySmall := strings.Replace(minimalYAML, "providers:", "agent:\n  context_budget_chars: 500\nproviders:", 1)
	cfg, err = Load(writeTemp(t, legacySmall))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "context_budget_chars") {
		t.Fatalf("过小的字符预算应校验失败，得到 %v", err)
	}
}

func TestContextCompactDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.ContextCompact != ContextCompactAuto {
		t.Fatalf("默认压缩模式 = %q，期望 %q", cfg.Agent.ContextCompact, ContextCompactAuto)
	}

	off := strings.Replace(minimalYAML, "providers:", "agent:\n  context_compact: off\nproviders:", 1)
	cfg, err = Load(writeTemp(t, off))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("context_compact=off 应合法：%v", err)
	}

	bad := strings.Replace(minimalYAML, "providers:", "agent:\n  context_compact: always\nproviders:", 1)
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "context_compact") {
		t.Fatalf("非法压缩模式应校验失败，得到 %v", err)
	}
}

func TestWriteApprovalDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.WriteApproval != WriteApprovalWorkspace {
		t.Fatalf("默认写入审批模式 = %q，期望 %q", cfg.Agent.WriteApproval, WriteApprovalWorkspace)
	}
	if got := cfg.Agent.WriteApprovalMode(); got != WriteApprovalWorkspace {
		t.Fatalf("WriteApprovalMode = %q", got)
	}

	for _, mode := range []string{WriteApprovalWorkspace, WriteApprovalAlways, WriteApprovalOff} {
		yaml := strings.Replace(minimalYAML, "providers:", "agent:\n  write_approval: "+mode+"\nproviders:", 1)
		cfg, err := Load(writeTemp(t, yaml))
		if err != nil {
			t.Fatalf("Load(%s): %v", mode, err)
		}
		if err := cfg.ValidateServer(); err != nil {
			t.Fatalf("write_approval=%s 应合法：%v", mode, err)
		}
	}

	bad := strings.Replace(minimalYAML, "providers:", "agent:\n  write_approval: never\nproviders:", 1)
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "write_approval") {
		t.Fatalf("非法写入审批模式应校验失败，得到 %v", err)
	}
}

func TestResumeQueuedDefaultsAndOverride(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Agent.ResumeQueuedEnabled() {
		t.Fatal("resume_queued 默认应开启")
	}

	off := strings.Replace(minimalYAML, "providers:", "agent:\n  resume_queued: false\nproviders:", 1)
	cfg, err = Load(writeTemp(t, off))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.ResumeQueuedEnabled() {
		t.Fatal("resume_queued: false 应关闭续跑")
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("resume_queued: false 应合法：%v", err)
	}
}

func TestApprovalTTLDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.ApprovalTTL != DefaultApprovalTTL {
		t.Fatalf("approval_ttl 默认应为 %q，实际 %q", DefaultApprovalTTL, cfg.Agent.ApprovalTTL)
	}
	if got := cfg.Agent.ApprovalTTLDuration(); got != 12*time.Hour {
		t.Fatalf("默认时长应为 12h，实际 %v", got)
	}

	custom := strings.Replace(minimalYAML, "providers:", "agent:\n  approval_ttl: 30m\nproviders:", 1)
	cfg, err = Load(writeTemp(t, custom))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("approval_ttl: 30m 应合法：%v", err)
	}
	if got := cfg.Agent.ApprovalTTLDuration(); got != 30*time.Minute {
		t.Fatalf("时长应为 30m，实际 %v", got)
	}

	// 授权必须有过期时间：0 或负数不能当作「永不过期」放过去。
	for _, bad := range []string{"0", "-1h", "forever"} {
		src := strings.Replace(minimalYAML, "providers:",
			"agent:\n  approval_ttl: "+bad+"\nproviders:", 1)
		cfg, err = Load(writeTemp(t, src))
		if err != nil {
			t.Fatalf("Load(%q): %v", bad, err)
		}
		if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "approval_ttl") {
			t.Fatalf("approval_ttl: %q 应校验失败，得到 %v", bad, err)
		}
	}
}

func TestMemoryDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.Memory != MemoryAuto || !cfg.Agent.MemoryEnabled() {
		t.Fatalf("memory 默认应为 %q，实际 %q", MemoryAuto, cfg.Agent.Memory)
	}

	off := strings.Replace(minimalYAML, "providers:", "agent:\n  memory: off\nproviders:", 1)
	cfg, err = Load(writeTemp(t, off))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.MemoryEnabled() {
		t.Fatal("memory: off 应关闭记忆")
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("memory: off 应合法：%v", err)
	}

	bad := strings.Replace(minimalYAML, "providers:", "agent:\n  memory: always\nproviders:", 1)
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Fatalf("非法记忆模式应校验失败，得到 %v", err)
	}
}

func TestProviderModelsParsed(t *testing.T) {
	yaml := strings.Replace(minimalYAML, "    api_key: k",
		"    api_key: k\n    models:\n      - m-fast\n      - m-pro", 1)
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	got := cfg.Providers[0].Models
	if len(got) != 2 || got[0] != "m-fast" || got[1] != "m-pro" {
		t.Fatalf("models = %v，期望 [m-fast m-pro]", got)
	}
}

func TestProviderPricingParsedAndValidated(t *testing.T) {
	yaml := strings.Replace(minimalYAML, "    api_key: k",
		"    api_key: k\n    pricing:\n      input_per_mtok: 0.5\n      output_per_mtok: 1.5", 1)
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	got := cfg.Providers[0].Pricing
	if got.InputPerMTok != 0.5 || got.OutputPerMTok != 1.5 {
		t.Fatalf("pricing = %+v", got)
	}
	if !got.Configured() {
		t.Fatal("配了价格应报 Configured")
	}

	// 未配置：Configured 为 false，校验也通过（价格是可选信息）。
	if (Pricing{}).Configured() {
		t.Fatal("空价格不该算已配置")
	}

	bad := strings.Replace(minimalYAML, "    api_key: k",
		"    api_key: k\n    pricing:\n      input_per_mtok: -1", 1)
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil {
		t.Fatal("负价格应报错")
	}
}

func TestPromptCacheDefaultsAndValidation(t *testing.T) {
	// 不配视为开启：OpenAI 兼容网关由服务端自动做前缀缓存，Anthropic 需要
	// 显式断点，默认打开才对两家都合理。
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Providers[0].PromptCacheEnabled() {
		t.Fatal("未配置 prompt_cache 时应默认开启")
	}

	off := strings.Replace(minimalYAML, "    api_key: k", "    api_key: k\n    prompt_cache: false", 1)
	cfg, err = Load(writeTemp(t, off))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Providers[0].PromptCacheEnabled() {
		t.Fatal("prompt_cache: false 应关闭")
	}

	on := strings.Replace(minimalYAML, "    api_key: k", "    api_key: k\n    prompt_cache: true", 1)
	cfg, err = Load(writeTemp(t, on))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Providers[0].PromptCacheEnabled() {
		t.Fatal("prompt_cache: true 应开启")
	}
}

func TestMCPTrustDefaultsToAllow(t *testing.T) {
	yaml := minimalYAML + `mcp:
  servers:
    - name: fs
      command: /bin/true
    - name: guarded
      command: /bin/true
      trust: ask
`
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	if got := cfg.MCP.Servers[0].Trust; got != "allow" {
		t.Fatalf("默认 trust = %q，期望 allow", got)
	}
	if got := cfg.MCP.Servers[1].Trust; got != "ask" {
		t.Fatalf("显式 trust = %q，期望 ask", got)
	}

	bad := minimalYAML + `mcp:
  servers:
    - name: fs
      command: /bin/true
      trust: always
`
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "trust") {
		t.Fatalf("非法 trust 应报错，得到 %v", err)
	}
}

func TestSkillsDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Agent.Skills; got != "auto" {
		t.Fatalf("默认 skills = %q，期望 auto", got)
	}
	if dirs := cfg.Agent.SkillDirsOrDefault(); len(dirs) != 1 || dirs[0] != DefaultSkillsDir {
		t.Fatalf("默认技能目录 = %v", dirs)
	}

	home := t.TempDir()
	setHome(t, home)
	yaml := strings.Replace(minimalYAML, "providers:", `agent:
  skills: off
  skills_dirs:
    - ~/my-skills
    - .jiaoag/skills
providers:`, 1)
	cfg, err = Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	if cfg.Agent.Skills != "off" {
		t.Fatalf("skills = %q", cfg.Agent.Skills)
	}
	if got := cfg.Agent.SkillsDirs[0]; got != filepath.Join(home, "my-skills") {
		t.Fatalf("~ 应展开，得到 %q", got)
	}
	if got := cfg.Agent.SkillsDirs[1]; got != ".jiaoag/skills" {
		t.Fatalf("相对目录应保持原样，得到 %q", got)
	}

	bad := strings.Replace(minimalYAML, "providers:", "agent:\n  skills: always\nproviders:", 1)
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "agent.skills") {
		t.Fatalf("非法 skills 应报错，得到 %v", err)
	}
}

func TestProjectModeDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Project.Mode != ProjectAsk {
		t.Fatalf("project.mode 默认应为 %q，实际 %q", ProjectAsk, cfg.Project.Mode)
	}

	for _, mode := range []string{ProjectAsk, ProjectAuto, ProjectOff} {
		yaml := strings.Replace(minimalYAML, "providers:", "project:\n  mode: "+mode+"\nproviders:", 1)
		cfg, err := Load(writeTemp(t, yaml))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Project.Mode != mode {
			t.Fatalf("project.mode = %q，期望 %q", cfg.Project.Mode, mode)
		}
		if err := cfg.ValidateServer(); err != nil {
			t.Fatalf("mode %q 应合法：%v", mode, err)
		}
	}

	bad := strings.Replace(minimalYAML, "providers:", "project:\n  mode: always\nproviders:", 1)
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "project.mode") {
		t.Fatalf("非法项目模式应校验失败，得到 %v", err)
	}
}

func TestMCPServerToolFilter(t *testing.T) {
	yaml := minimalYAML + `mcp:
  servers:
    - name: lsp
      command: /bin/true
      tools:
        include: [definition, " references "]
        exclude: [edit_file, rename_symbol]
`
	cfg, err := Load(writeTemp(t, yaml))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}
	include, exclude := cfg.MCP.Servers[0].ToolFilter()
	if !reflect.DeepEqual(include, []string{"definition", "references"}) {
		t.Fatalf("include = %v，期望去掉空白后的两项", include)
	}
	if !reflect.DeepEqual(exclude, []string{"edit_file", "rename_symbol"}) {
		t.Fatalf("exclude = %v", exclude)
	}

	bad := minimalYAML + `mcp:
  servers:
    - name: lsp
      command: /bin/true
      tools:
        include: [""]
`
	cfg, err = Load(writeTemp(t, bad))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := cfg.ValidateServer(); err == nil || !strings.Contains(err.Error(), "tools.include") {
		t.Fatalf("空工具名应报错，得到 %v", err)
	}
}

func TestPolicyFeedValidation(t *testing.T) {
	pub := base64.StdEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))

	load := func(extra string) *Config {
		t.Helper()
		cfg, err := Load(writeTemp(t, strings.Replace(minimalYAML, "providers:", "policy:\n"+extra+"providers:", 1)))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return cfg
	}

	// 都不配：不用 feed，正常。
	if cfg := load("  dir: /tmp/p\n"); func() error { return cfg.ValidateServer() }() != nil {
		t.Fatalf("未配置 feed 时不应报错: %v", cfg.ValidateServer())
	}

	// url 与 keys 都配：通过，且能解析出公钥。
	both := load("  dir: /tmp/p\n  feed:\n    url: https://example.com/feed.yaml\n    keys: [" + pub + "]\n")
	if err := both.ValidateServer(); err != nil {
		t.Fatalf("完整配置应通过: %v", err)
	}
	keys, err := both.FeedKeys()
	if err != nil || len(keys) != 1 {
		t.Fatalf("FeedKeys = %v, %v", keys, err)
	}

	// 只配一半都算错：会让「以为有签名保护」静默落空。
	if cfg := load("  feed:\n    url: https://example.com/feed.yaml\n"); cfg.ValidateServer() == nil ||
		!strings.Contains(cfg.ValidateServer().Error(), "policy.feed.keys") {
		t.Fatalf("只配 url 应报错")
	}
	if cfg := load("  feed:\n    keys: [" + pub + "]\n"); cfg.ValidateServer() == nil ||
		!strings.Contains(cfg.ValidateServer().Error(), "policy.feed.url") {
		t.Fatalf("只配公钥应报错")
	}
	if cfg := load("  feed:\n    url: https://example.com/feed.yaml\n    keys: [not-base64]\n"); cfg.ValidateServer() == nil ||
		!strings.Contains(cfg.ValidateServer().Error(), "policy.feed.keys") {
		t.Fatalf("非法公钥应报错")
	}
}

// pluginsBlock 把一段 plugins 配置插到 providers 之前，其余用最小配置。
func pluginsBlock(section string) string {
	return strings.Replace(minimalYAML, "providers:", section+"providers:", 1)
}

func TestPluginsValidation(t *testing.T) {
	ok := `plugins:
  servers:
    - name: notes
      command: /bin/true
      args: [--flag]
      timeout_s: 30
`
	cfg, err := Load(writeTemp(t, pluginsBlock(ok)))
	if err != nil {
		t.Fatalf("合法插件配置应通过: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("合法插件配置应通过校验: %v", err)
	}
	if len(cfg.Plugins.Servers) != 1 || cfg.Plugins.Servers[0].Name != "notes" {
		t.Fatalf("插件配置未解析: %+v", cfg.Plugins.Servers)
	}

	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "缺名字",
			body: "plugins:\n  servers:\n    - command: /bin/true\n",
			want: "plugins.servers[0].name",
		},
		{
			name: "非法名字",
			body: "plugins:\n  servers:\n    - name: \"bad name\"\n      command: /bin/true\n",
			want: "只允许字母",
		},
		{
			name: "名字重复",
			body: "plugins:\n  servers:\n    - name: dup\n      command: /bin/true\n    - name: dup\n      command: /bin/true\n",
			want: "重复",
		},
		{
			name: "缺命令",
			body: "plugins:\n  servers:\n    - name: nocmd\n",
			want: "plugins.servers[0].command",
		},
		{
			name: "超时越界",
			body: "plugins:\n  servers:\n    - name: slow\n      command: /bin/true\n      timeout_s: 601\n",
			want: "timeout_s",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTemp(t, pluginsBlock(tc.body)))
			if err != nil {
				t.Fatalf("加载配置: %v", err)
			}
			err = cfg.ValidateServer()
			if err == nil {
				t.Fatal("期望校验失败")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误应包含 %q，实际: %v", tc.want, err)
			}
		})
	}
}

func notifyBlock(section string) string {
	return strings.Replace(minimalYAML, "providers:", section+"providers:", 1)
}

func TestNotifyValidation(t *testing.T) {
	ok := `notify:
  webhooks:
    - name: ops
      url: https://example.com/hook
      secret: $HOOK_SECRET
      events: [approval, failed]
      min_severity: critical
      timeout_s: 5
`
	t.Setenv("HOOK_SECRET", "s3cr3t")
	cfg, err := Load(writeTemp(t, notifyBlock(ok)))
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("合法通知配置不该报错: %v", err)
	}
	if len(cfg.Notify.Webhooks) != 1 {
		t.Fatalf("应解析出 1 个端点，实际 %d", len(cfg.Notify.Webhooks))
	}
	if got := cfg.Notify.Webhooks[0].TimeoutSeconds; got != 5 {
		t.Fatalf("timeout 应为 5，实际 %d", got)
	}
	if got := cfg.Notify.Webhooks[0].MinSeverity; got != "critical" {
		t.Fatalf("min_severity 应为 critical，实际 %q", got)
	}

	cases := []struct {
		name   string
		body   string
		expect string
	}{
		{
			name: "缺名字",
			body: `notify:
  webhooks:
    - url: https://example.com/hook
`,
			expect: "notify.webhooks[0].name",
		},
		{
			name: "重名",
			body: `notify:
  webhooks:
    - name: ops
      url: https://example.com/a
    - name: ops
      url: https://example.com/b
`,
			expect: "重复",
		},
		{
			name: "非 http 地址",
			body: `notify:
  webhooks:
    - name: ops
      url: ftp://example.com/hook
`,
			expect: "必须是 http(s) 地址",
		},
		{
			name: "未知事件",
			body: `notify:
  webhooks:
    - name: ops
      url: https://example.com/hook
      events: [approval, everything]
`,
			expect: "只支持 approval / completed / failed / canceled",
		},
		{
			name: "未知级别",
			body: `notify:
  webhooks:
    - name: ops
      url: https://example.com/hook
      min_severity: loud
`,
			expect: "min_severity",
		},
		{
			name: "超时越界",
			body: `notify:
  webhooks:
    - name: ops
      url: https://example.com/hook
      timeout_s: 120
`,
			expect: "timeout_s",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load(writeTemp(t, notifyBlock(c.body)))
			if err != nil {
				t.Fatalf("加载配置: %v", err)
			}
			err = cfg.ValidateServer()
			if err == nil || !strings.Contains(err.Error(), c.expect) {
				t.Fatalf("应报含 %q 的错误，实际 %v", c.expect, err)
			}
		})
	}
}

func TestStorageRetentionValidation(t *testing.T) {
	base := func(extra string) string {
		return `
server:
  listen: 127.0.0.1:8787
  token: t
storage:
  db_path: /tmp/x.db
  output_dir: /tmp/out
` + extra + `
providers:
  - name: p
    type: openai
    base_url: http://127.0.0.1:1/v1
    model: m
    api_key: k
`
	}

	// 不配就是 0：不自动清理。
	cfg, err := Load(writeTemp(t, base("")))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Storage.RetentionDays != 0 {
		t.Errorf("默认 retention_days 应为 0，实际 %d", cfg.Storage.RetentionDays)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}

	// 正数合法。
	cfg2, err := Load(writeTemp(t, base("  retention_days: 90\n")))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg2.Storage.RetentionDays != 90 {
		t.Errorf("retention_days = %d，期望 90", cfg2.Storage.RetentionDays)
	}
	if err := cfg2.ValidateServer(); err != nil {
		t.Fatalf("ValidateServer: %v", err)
	}

	// 负数报错。
	bad, err := Load(writeTemp(t, base("  retention_days: -1\n")))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := bad.ValidateServer(); err == nil || !strings.Contains(err.Error(), "retention_days") {
		t.Fatalf("负数应报 retention_days 错误，实际 %v", err)
	}
}

func TestTokenRateLimitDefaultsAndValidation(t *testing.T) {
	cfg := withProvider(validConfig())
	if got := cfg.Server.TokenRateLimitValue(); got != DefaultTokenRateLimit {
		t.Fatalf("未配置时应取默认值 %d，实际 %d", DefaultTokenRateLimit, got)
	}

	unlimited := 0
	cfg.Server.TokenRateLimit = &unlimited
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("显式 0（不限）应合法: %v", err)
	}
	if cfg.Server.TokenRateLimitValue() != 0 {
		t.Fatalf("显式 0 应原样返回")
	}

	strict := 120
	cfg.Server.TokenRateLimit = &strict
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("正数应合法: %v", err)
	}

	bad := withProvider(validConfig())
	negative := -1
	bad.Server.TokenRateLimit = &negative
	if err := bad.ValidateServer(); err == nil || !strings.Contains(err.Error(), "token_rate_limit") {
		t.Fatalf("负数应报 token_rate_limit 错误，实际 %v", err)
	}
}

func TestApprovalLinkSettings(t *testing.T) {
	cfg := withProvider(validConfig())
	cfg.Server.PublicURL = "https://jiaog.example.com/"
	cfg.Server.ApprovalTicketTTL = "45m"
	cfg.Server.ApprovalSecret = "plain-secret"
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("合法配置被拒: %v", err)
	}
	if cfg.Server.PublicURL != "https://jiaog.example.com" {
		t.Errorf("尾部斜杠应被去掉，得到 %q", cfg.Server.PublicURL)
	}
	if got := cfg.Server.ApprovalTicketTTLDuration(); got != 45*time.Minute {
		t.Errorf("TTL 期望 45m，得到 %v", got)
	}

	bad := []struct {
		name string
		mut  func(*Config)
		want string
	}{
		{"非 http", func(c *Config) { c.Server.PublicURL = "ftp://x" }, "public_url"},
		{"没主机", func(c *Config) { c.Server.PublicURL = "https://" }, "public_url"},
		{"TTL 太短", func(c *Config) { c.Server.ApprovalTicketTTL = "30s" }, "approval_ticket_ttl"},
		{"TTL 太长", func(c *Config) { c.Server.ApprovalTicketTTL = "48h" }, "approval_ticket_ttl"},
		{"TTL 非法", func(c *Config) { c.Server.ApprovalTicketTTL = "半小时" }, "approval_ticket_ttl"},
	}
	for _, c := range bad {
		cfg := withProvider(validConfig())
		c.mut(cfg)
		err := cfg.ValidateServer()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 期望含 %q 的错误，得到 %v", c.name, c.want, err)
		}
	}

	cfg = withProvider(validConfig())
	if got := cfg.Server.ApprovalTicketTTLDuration(); got != 30*time.Minute {
		t.Errorf("未配置时 TTL 期望 30m，得到 %v", got)
	}
}

func TestFeishuIMDefaultsAndValidation(t *testing.T) {
	// 未配置 = 关闭：没有 app_id 却去连飞书，只会在日志里刷失败。
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	if cfg.IM.Feishu.IsEnabled() {
		t.Fatal("默认应关闭飞书审批")
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("未配置 IM 不该报错: %v", err)
	}

	t.Setenv("FEISHU_SECRET", "s3cr3t")
	ok := `im:
  feishu:
    enabled: true
    app_id: cli_123
    app_secret: $FEISHU_SECRET
    chat_id: oc_123
    allowed_users: [ou_1, ou_2]
`
	cfg, err = Load(writeTemp(t, notifyBlock(ok)))
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("合法飞书配置不该报错: %v", err)
	}
	if !cfg.IM.Feishu.IsEnabled() {
		t.Fatal("显式 enabled 应生效")
	}
	if got := len(cfg.IM.Feishu.AllowedUsers); got != 2 {
		t.Fatalf("allowed_users 应解析出 2 条，实际 %d", got)
	}

	// 只配 app_id 不写 enabled：按「填了就算启用」处理，且必须完整。
	cfg, err = Load(writeTemp(t, notifyBlock("im:\n  feishu:\n    app_id: cli_123\n")))
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	if !cfg.IM.Feishu.IsEnabled() {
		t.Fatal("填了 app_id 应视为启用")
	}
	err = cfg.ValidateServer()
	if err == nil || !strings.Contains(err.Error(), "chat_id") {
		t.Fatalf("缺 chat_id 应报错，实际 %v", err)
	}

	cases := []struct {
		name   string
		body   string
		expect string
	}{
		{
			name:   "显式关闭时不校验字段",
			body:   "im:\n  feishu:\n    enabled: false\n    app_id: cli_123\n",
			expect: "",
		},
		{
			name:   "缺密钥",
			body:   "im:\n  feishu:\n    enabled: true\n    app_id: cli_1\n    chat_id: oc_1\n",
			expect: "app_secret",
		},
		{
			name:   "密钥解析失败",
			body:   "im:\n  feishu:\n    enabled: true\n    app_id: cli_1\n    app_secret: file:/nonexistent/feishu.secret\n    chat_id: oc_1\n",
			expect: "im.feishu.app_secret",
		},
		{
			name:   "名单里有空项",
			body:   "im:\n  feishu:\n    enabled: true\n    app_id: cli_1\n    app_secret: s\n    chat_id: oc_1\n    allowed_users: [ou_1, \"\"]\n",
			expect: "allowed_users[1]",
		},
		{
			name:   "domain 不是完整地址",
			body:   "im:\n  feishu:\n    enabled: true\n    app_id: cli_1\n    app_secret: s\n    chat_id: oc_1\n    domain: open.larksuite.com\n",
			expect: "im.feishu.domain",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTemp(t, notifyBlock(tc.body)))
			if err != nil {
				t.Fatalf("加载配置: %v", err)
			}
			err = cfg.ValidateServer()
			if tc.expect == "" {
				if err != nil {
					t.Fatalf("不该报错: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.expect) {
				t.Fatalf("错误应含 %q，实际 %v", tc.expect, err)
			}
		})
	}
}

func TestDingTalkAndWeComIMValidation(t *testing.T) {
	// 未配置 = 关闭。
	cfg, err := Load(writeTemp(t, minimalYAML))
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	if cfg.IM.DingTalk.IsEnabled() || cfg.IM.WeCom.IsEnabled() {
		t.Fatal("默认应关闭钉钉与企业微信")
	}

	ok := `im:
  dingtalk:
    client_id: ding_1
    client_secret: $DING_SECRET
    robot_code: robot_1
    conversation_id: cid_1
    allowed_staff_ids: [staff_1]
  wecom:
    bot_id: bot_1
    secret: $WECOM_SECRET
    chat_id: chat_1
    allowed_users: [u_1]
`
	t.Setenv("DING_SECRET", "s1")
	t.Setenv("WECOM_SECRET", "s2")
	cfg, err = Load(writeTemp(t, notifyBlock(ok)))
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	if err := cfg.ValidateServer(); err != nil {
		t.Fatalf("合法配置不该报错: %v", err)
	}
	if !cfg.IM.DingTalk.IsEnabled() || !cfg.IM.WeCom.IsEnabled() {
		t.Fatal("填了 client_id / bot_id 应视为启用")
	}

	cases := []struct {
		name   string
		body   string
		expect string
	}{
		{
			name:   "钉钉缺 robot_code",
			body:   "im:\n  dingtalk:\n    client_id: d\n    client_secret: s\n    conversation_id: c\n",
			expect: "im.dingtalk.robot_code",
		},
		{
			name:   "钉钉缺密钥",
			body:   "im:\n  dingtalk:\n    client_id: d\n    robot_code: r\n    conversation_id: c\n",
			expect: "im.dingtalk.client_secret",
		},
		{
			name:   "钉钉名单空项",
			body:   "im:\n  dingtalk:\n    client_id: d\n    client_secret: s\n    robot_code: r\n    conversation_id: c\n    allowed_staff_ids: [\"\"]\n",
			expect: "allowed_staff_ids[0]",
		},
		{
			name:   "企微缺 chat_id",
			body:   "im:\n  wecom:\n    bot_id: b\n    secret: s\n",
			expect: "im.wecom.chat_id",
		},
		{
			name:   "企微密钥解析失败",
			body:   "im:\n  wecom:\n    bot_id: b\n    secret: file:/nonexistent/wecom.secret\n    chat_id: c\n",
			expect: "im.wecom.secret",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTemp(t, notifyBlock(tc.body)))
			if err != nil {
				t.Fatalf("加载配置: %v", err)
			}
			err = cfg.ValidateServer()
			if err == nil || !strings.Contains(err.Error(), tc.expect) {
				t.Fatalf("错误应含 %q，实际 %v", tc.expect, err)
			}
		})
	}
}
