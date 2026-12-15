package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the root configuration for GatePulse.
type Config struct {
	Server       ServerConfig       `yaml:"server"`
	Storage      StorageConfig      `yaml:"storage"`
	Auth         AuthConfig         `yaml:"auth"`
	Engine       EngineConfig       `yaml:"engine"`
	Gateway      GatewayConfig      `yaml:"gateway"`
	Metrics      MetricsConfig      `yaml:"metrics"`
	Logs         LogsConfig         `yaml:"logs"`
	PublicStatus PublicStatusConfig `yaml:"public_status"`
	LLM          LLMConfig          `yaml:"llm"`
	Notify       NotifyConfig       `yaml:"notify"`
	Links        LinksConfig        `yaml:"links"`
}

type ServerConfig struct {
	ListenAddr     string        `yaml:"listen_addr"`
	PublicBaseURL  string        `yaml:"public_base_url"`
	TrustedProxies []string      `yaml:"trusted_proxies"`
	ReadTimeout    time.Duration `yaml:"read_timeout"`
	WriteTimeout   time.Duration `yaml:"write_timeout"`
}

type StorageConfig struct {
	Driver        string `yaml:"driver"` // sqlite | postgres
	DSN           string `yaml:"dsn"`
	RetentionDays int    `yaml:"retention_days"`
}

type AuthConfig struct {
	Mode              string `yaml:"mode"` // local | header | none (dev only)
	AdminUsername     string `yaml:"admin_username"`
	AdminPassword     string `yaml:"admin_password"`
	AdminPasswordHash string `yaml:"admin_password_hash"`
	SessionSecret     string `yaml:"session_secret"`
	HeaderUser        string `yaml:"header_user"` // e.g. Cf-Access-Authenticated-User-Email
	CookieSecure      bool   `yaml:"cookie_secure"`
}

type EngineConfig struct {
	PollInterval     time.Duration `yaml:"poll_interval"`
	WindowMinutes    int           `yaml:"window_minutes"`
	RulesFile        string        `yaml:"rules_file"`
	EnableDemoSeeder bool          `yaml:"enable_demo_seeder"`
}

type GatewayConfig struct {
	Type              string        `yaml:"type"` // cchp | demo
	DSN               string        `yaml:"dsn"`
	Schema            string        `yaml:"schema"` // default: pulse_read
	StatementTimeout  time.Duration `yaml:"statement_timeout"`
	MaxConns          int32         `yaml:"max_conns"`
	DetailURLTemplate string        `yaml:"detail_url_template"`
}

type MetricsConfig struct {
	Enabled bool          `yaml:"enabled"`
	Type    string        `yaml:"type"` // victoriametrics | prometheus
	URL     string        `yaml:"url"`
	Timeout time.Duration `yaml:"timeout"`
}

type LogsConfig struct {
	Enabled     bool          `yaml:"enabled"`
	Type        string        `yaml:"type"` // loki
	URL         string        `yaml:"url"`
	CAFile      string        `yaml:"ca_file"`
	TenantID    string        `yaml:"tenant_id"`
	Namespace   string        `yaml:"namespace"`
	ServiceName string        `yaml:"service_name"`
	Timeout     time.Duration `yaml:"timeout"`
}

type PublicStatusConfig struct {
	Enabled               bool          `yaml:"enabled"`
	SiteTitle             string        `yaml:"site_title"`
	SiteSubtitle          string        `yaml:"site_subtitle"`
	CacheTTL              time.Duration `yaml:"cache_ttl"`
	RateLimitRPS          float64       `yaml:"rate_limit_rps"`
	RateLimitBurst        int           `yaml:"rate_limit_burst"`
	PublishMode           string        `yaml:"publish_mode"` // auto_guarded | manual_only
	DegradeMinUsers       int           `yaml:"degrade_min_users"`
	DegradeMinErrorRatio  float64       `yaml:"degrade_min_error_ratio"`
	OutageMinErrorRatio   float64       `yaml:"outage_min_error_ratio"`
	DegradeHoldConsec     int           `yaml:"degrade_hold_consecutive"`
	RecoverHoldConsec     int           `yaml:"recover_hold_consecutive"`
}

type LLMConfig struct {
	Enabled          bool          `yaml:"enabled"`
	BaseURL          string        `yaml:"base_url"`
	APIKey           string        `yaml:"api_key"`
	Model            string        `yaml:"model"`
	FallbackModels   []string      `yaml:"fallback_models"`
	DailyTokenBudget int           `yaml:"daily_token_budget"`
	MaxTokens        int           `yaml:"max_tokens"`
	Timeout          time.Duration `yaml:"timeout"`
}

type NotifyConfig struct {
	CooldownMinutes  int             `yaml:"cooldown_minutes"`
	MinAffectedUsers int             `yaml:"min_affected_users"`
	MaxPushesPerHour int             `yaml:"max_pushes_per_hour"`
	PushPrecursors   bool            `yaml:"push_precursors"`
	Telegram         TelegramConfig  `yaml:"telegram"`
	Webhook          WebhookConfig   `yaml:"webhook"`
	SreNautix        SreNautixConfig `yaml:"srenautix"`
}

type TelegramConfig struct {
	Enabled  bool   `yaml:"enabled"`
	BotToken string `yaml:"bot_token"`
	ChatID   string `yaml:"chat_id"`
	APIBase  string `yaml:"api_base"`
}

type WebhookConfig struct {
	Enabled     bool              `yaml:"enabled"`
	URL         string            `yaml:"url"`
	BearerToken string            `yaml:"bearer_token"`
	Headers     map[string]string `yaml:"headers"`
}

type SreNautixConfig struct {
	Enabled     bool   `yaml:"enabled"`
	WebhookURL  string `yaml:"webhook_url"`
	BearerToken string `yaml:"bearer_token"`
	ClusterID   string `yaml:"cluster_id"`
	ConsoleURL  string `yaml:"console_url"`
}

type LinksConfig struct {
	SreNautixURL string `yaml:"srenautix_url"`
	GrafanaURL   string `yaml:"grafana_url"`
}

// Default returns safe, single-binary-friendly defaults.
func Default() Config {
	return Config{
		Server: ServerConfig{
			ListenAddr:   ":8080",
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 30 * time.Second,
		},
		Storage: StorageConfig{
			Driver:        "sqlite",
			DSN:           "./data/gatepulse.db",
			RetentionDays: 30,
		},
		Auth: AuthConfig{
			Mode:          "local",
			AdminUsername: "admin",
			HeaderUser:    "Cf-Access-Authenticated-User-Email",
		},
		Engine: EngineConfig{
			PollInterval:  60 * time.Second,
			WindowMinutes: 5,
		},
		Gateway: GatewayConfig{
			Type:             "demo",
			Schema:           "pulse_read",
			StatementTimeout: 3 * time.Second,
			MaxConns:         2,
		},
		Metrics: MetricsConfig{
			Type:    "victoriametrics",
			Timeout: 5 * time.Second,
		},
		Logs: LogsConfig{
			Type:        "loki",
			Namespace:   "cchp-prod",
			ServiceName: "gateway",
			Timeout:     8 * time.Second,
		},
		PublicStatus: PublicStatusConfig{
			Enabled:              true,
			SiteTitle:            "AI Model Status",
			SiteSubtitle:         "Real-time model availability derived from live gateway traffic",
			CacheTTL:             15 * time.Second,
			RateLimitRPS:         5,
			RateLimitBurst:       20,
			PublishMode:          "auto_guarded",
			DegradeMinUsers:      3,
			DegradeMinErrorRatio: 0.15,
			OutageMinErrorRatio:  0.50,
			DegradeHoldConsec:    2,
			RecoverHoldConsec:    3,
		},
		LLM: LLMConfig{
			DailyTokenBudget: 200000,
			MaxTokens:        1600,
			Timeout:          25 * time.Second,
		},
		Notify: NotifyConfig{
			CooldownMinutes:  30,
			MinAffectedUsers: 3,
			MaxPushesPerHour: 4,
			PushPrecursors:   false,
			Telegram: TelegramConfig{
				APIBase: "https://api.telegram.org",
			},
		},
	}
}

// Load reads YAML configuration (if path is non-empty) and applies environment overrides.
func Load(path string) (Config, error) {
	cfg := Default()
	if strings.TrimSpace(path) != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read config %q: %w", path, err)
		}
		expanded := os.ExpandEnv(string(raw))
		if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
			return cfg, fmt.Errorf("parse config %q: %w", path, err)
		}
	}
	applyEnvOverrides(&cfg)
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("GATEPULSE_LISTEN_ADDR"); v != "" {
		cfg.Server.ListenAddr = v
	}
	if v := os.Getenv("GATEPULSE_STORAGE_DRIVER"); v != "" {
		cfg.Storage.Driver = v
	}
	if v := os.Getenv("GATEPULSE_STORAGE_DSN"); v != "" {
		cfg.Storage.DSN = v
	}
	if v := os.Getenv("GATEPULSE_GATEWAY_TYPE"); v != "" {
		cfg.Gateway.Type = v
	}
	if v := os.Getenv("GATEPULSE_GATEWAY_DSN"); v != "" {
		cfg.Gateway.DSN = v
	}
	if v := os.Getenv("GATEPULSE_GATEWAY_DETAIL_URL_TEMPLATE"); v != "" {
		cfg.Gateway.DetailURLTemplate = v
	}
	if v := os.Getenv("GATEPULSE_METRICS_ENABLED"); v != "" {
		cfg.Metrics.Enabled = strings.EqualFold(v, "true") || v == "1"
	}
	if v := os.Getenv("GATEPULSE_METRICS_URL"); v != "" {
		cfg.Metrics.URL = v
	}
	if v := os.Getenv("GATEPULSE_ADMIN_USERNAME"); v != "" {
		cfg.Auth.AdminUsername = v
	}
	if v := os.Getenv("GATEPULSE_ADMIN_PASSWORD"); v != "" {
		cfg.Auth.AdminPassword = v
	}
	if v := os.Getenv("GATEPULSE_SESSION_SECRET"); v != "" {
		cfg.Auth.SessionSecret = v
	}
	if v := os.Getenv("GATEPULSE_AUTH_MODE"); v != "" {
		cfg.Auth.Mode = v
	}
	if v := os.Getenv("GATEPULSE_LLM_ENABLED"); v != "" {
		cfg.LLM.Enabled = strings.EqualFold(v, "true") || v == "1"
	}
	if v := os.Getenv("GATEPULSE_LLM_BASE_URL"); v != "" {
		cfg.LLM.BaseURL = v
	}
	if v := os.Getenv("GATEPULSE_LLM_API_KEY"); v != "" {
		cfg.LLM.APIKey = v
	}
	if v := os.Getenv("GATEPULSE_LLM_MODEL"); v != "" {
		cfg.LLM.Model = v
	}
	if v := os.Getenv("GATEPULSE_LLM_FALLBACK_MODELS"); v != "" {
		var list []string
		for _, item := range strings.Split(v, ",") {
			if s := strings.TrimSpace(item); s != "" {
				list = append(list, s)
			}
		}
		if len(list) > 0 {
			cfg.LLM.FallbackModels = list
		}
	}
	if v := os.Getenv("GATEPULSE_TELEGRAM_ENABLED"); v != "" {
		cfg.Notify.Telegram.Enabled = strings.EqualFold(v, "true") || v == "1"
	}
	if v := os.Getenv("GATEPULSE_TELEGRAM_BOT_TOKEN"); v != "" {
		cfg.Notify.Telegram.BotToken = v
	}
	if v := os.Getenv("GATEPULSE_TELEGRAM_CHAT_ID"); v != "" {
		cfg.Notify.Telegram.ChatID = v
	}
	if v := os.Getenv("GATEPULSE_SRENAUTIX_TOKEN"); v != "" {
		cfg.Notify.SreNautix.BearerToken = v
	}
}

func (c Config) Validate() error {
	switch c.Storage.Driver {
	case "sqlite", "postgres":
	default:
		return fmt.Errorf("unsupported storage.driver %q (want sqlite or postgres)", c.Storage.Driver)
	}
	if strings.TrimSpace(c.Storage.DSN) == "" {
		return errors.New("storage.dsn must not be empty")
	}
	if c.Storage.RetentionDays < 1 || c.Storage.RetentionDays > 365 {
		return fmt.Errorf("storage.retention_days must be between 1 and 365, got %d", c.Storage.RetentionDays)
	}
	switch c.Auth.Mode {
	case "local", "header", "none":
	default:
		return fmt.Errorf("unsupported auth.mode %q (want local, header, or none)", c.Auth.Mode)
	}
	if c.Engine.PollInterval < 10*time.Second {
		return fmt.Errorf("engine.poll_interval must be >= 10s, got %s", c.Engine.PollInterval)
	}
	switch c.Gateway.Type {
	case "cchp", "demo":
	default:
		return fmt.Errorf("unsupported gateway.type %q (want cchp or demo)", c.Gateway.Type)
	}
	if c.Gateway.Type == "cchp" && strings.TrimSpace(c.Gateway.DSN) == "" {
		return errors.New("gateway.dsn is required when gateway.type is cchp")
	}
	if c.Gateway.MaxConns <= 0 || c.Gateway.MaxConns > 8 {
		return fmt.Errorf("gateway.max_conns must be between 1 and 8, got %d", c.Gateway.MaxConns)
	}
	switch c.PublicStatus.PublishMode {
	case "auto_guarded", "manual_only":
	default:
		return fmt.Errorf("unsupported public_status.publish_mode %q", c.PublicStatus.PublishMode)
	}
	return nil
}
