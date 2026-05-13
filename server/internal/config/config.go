package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/kelseyhightower/envconfig"
)

// Config is the process-level runtime configuration shared by API, worker,
// and migration commands.
type Config struct {
	AppName         string        `envconfig:"APP_NAME" default:"model-test-platform"`
	Environment     string        `envconfig:"APP_ENV" default:"development" validate:"oneof=development test staging production"`
	HTTPAddr        string        `envconfig:"HTTP_ADDR" default:":8080"`
	ShutdownTimeout time.Duration `envconfig:"SHUTDOWN_TIMEOUT" default:"10s"`

	Database  DatabaseConfig
	Redis     RedisConfig
	Security  SecurityConfig
	Storage   StorageConfig
	Logging   LoggingConfig
	Tracing   TracingConfig
	Worker    WorkerConfig
	Migration MigrationConfig
}

type DatabaseConfig struct {
	DSN             string        `envconfig:"DATABASE_DSN" default:"root:password@tcp(127.0.0.1:3306)/model_test_platform?charset=utf8mb4&parseTime=True&loc=Local" validate:"required"`
	MaxOpenConns    int           `envconfig:"DATABASE_MAX_OPEN_CONNS" default:"25" validate:"gte=1"`
	MaxIdleConns    int           `envconfig:"DATABASE_MAX_IDLE_CONNS" default:"10" validate:"gte=0"`
	ConnMaxLifetime time.Duration `envconfig:"DATABASE_CONN_MAX_LIFETIME" default:"30m"`
}

type RedisConfig struct {
	Addr     string `envconfig:"REDIS_ADDR" default:"127.0.0.1:6379" validate:"required"`
	Username string `envconfig:"REDIS_USERNAME" default:""`
	Password string `envconfig:"REDIS_PASSWORD" default:""`
	DB       int    `envconfig:"REDIS_DB" default:"0" validate:"gte=0"`
}

type SecurityConfig struct {
	EncryptionKey string `envconfig:"ENCRYPTION_KEY" default:"0123456789abcdef0123456789abcdef" validate:"required,len=32"`
}

const developmentEncryptionKey = "0123456789abcdef0123456789abcdef"

type StorageConfig struct {
	Driver        string `envconfig:"STORAGE_DRIVER" default:"local" validate:"oneof=local s3"`
	LocalRoot     string `envconfig:"STORAGE_LOCAL_ROOT" default:"./var/storage" validate:"required_if=Driver local"`
	S3Endpoint    string `envconfig:"STORAGE_S3_ENDPOINT" default:""`
	S3Bucket      string `envconfig:"STORAGE_S3_BUCKET" default:""`
	S3Region      string `envconfig:"STORAGE_S3_REGION" default:"us-east-1"`
	S3AccessKey   string `envconfig:"STORAGE_S3_ACCESS_KEY" default:""`
	S3SecretKey   string `envconfig:"STORAGE_S3_SECRET_KEY" default:""`
	S3PathStyle   bool   `envconfig:"STORAGE_S3_PATH_STYLE" default:"true"`
	PublicBaseURL string `envconfig:"STORAGE_PUBLIC_BASE_URL" default:""`
}

type LoggingConfig struct {
	Level  string `envconfig:"LOG_LEVEL" default:"info" validate:"oneof=debug info warn error"`
	Format string `envconfig:"LOG_FORMAT" default:"json" validate:"oneof=json text"`
}

type TracingConfig struct {
	Enabled      bool    `envconfig:"TRACING_ENABLED" default:"false"`
	ServiceName  string  `envconfig:"OTEL_SERVICE_NAME" default:"model-test-platform"`
	Endpoint     string  `envconfig:"OTEL_EXPORTER_OTLP_ENDPOINT" default:""`
	SampleRatio  float64 `envconfig:"OTEL_TRACES_SAMPLER_ARG" default:"1.0" validate:"gte=0,lte=1"`
	InsecureOTLP bool    `envconfig:"OTEL_EXPORTER_OTLP_INSECURE" default:"true"`
}

type WorkerConfig struct {
	Concurrency int            `envconfig:"WORKER_CONCURRENCY" default:"10" validate:"gte=1"`
	Queues      map[string]int `envconfig:"WORKER_QUEUES"`
}

type MigrationConfig struct {
	LockName string `envconfig:"MIGRATION_LOCK_NAME" default:"model_test_platform_migrations" validate:"required"`
}

// Load reads environment variables, applies defaults, and validates the
// resulting configuration.
func Load() (Config, error) {
	var cfg Config
	if err := envconfig.Process("", &cfg); err != nil {
		return Config{}, fmt.Errorf("load config: %w", err)
	}

	if len(cfg.Worker.Queues) == 0 {
		cfg.Worker.Queues = DefaultQueues()
	}

	validate := validator.New(validator.WithRequiredStructEnabled())
	if err := validate.Struct(cfg); err != nil {
		return Config{}, fmt.Errorf("validate config: %w", err)
	}
	if cfg.IsProduction() && cfg.Security.EncryptionKey == developmentEncryptionKey {
		return Config{}, fmt.Errorf("ENCRYPTION_KEY must not use the development sample value in production")
	}

	return cfg, nil
}

func DefaultQueues() map[string]int {
	return map[string]int{
		"critical": 6,
		"default":  5,
		"media":    2,
		"poll":     3,
		"export":   1,
	}
}

func (c Config) IsProduction() bool {
	return strings.EqualFold(c.Environment, "production")
}
