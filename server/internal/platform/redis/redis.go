package redis

import (
	"context"
	"fmt"
	"time"

	"model-test-platform/server/internal/config"

	"github.com/hibiken/asynq"
	goredis "github.com/redis/go-redis/v9"
)

func ClientOptions(cfg config.RedisConfig) asynq.RedisClientOpt {
	return asynq.RedisClientOpt{
		Addr:     cfg.Addr,
		Username: cfg.Username,
		Password: cfg.Password,
		DB:       cfg.DB,
	}
}

func Inspector(cfg config.RedisConfig) *asynq.Inspector {
	return asynq.NewInspector(ClientOptions(cfg))
}

func NewClient(cfg config.RedisConfig) *asynq.Client {
	return asynq.NewClient(ClientOptions(cfg))
}

func GoRedisClient(cfg config.RedisConfig) *goredis.Client {
	return goredis.NewClient(&goredis.Options{
		Addr:     cfg.Addr,
		Username: cfg.Username,
		Password: cfg.Password,
		DB:       cfg.DB,
	})
}

func Ping(ctx context.Context, cfg config.RedisConfig) error {
	client := GoRedisClient(cfg)
	defer client.Close()
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if err := client.Ping(pingCtx).Err(); err != nil {
		return fmt.Errorf("ping redis: %w", err)
	}
	return nil
}
