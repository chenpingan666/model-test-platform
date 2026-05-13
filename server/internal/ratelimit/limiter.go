package ratelimit

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"gorm.io/datatypes"
)

type Decision struct {
	Allowed    bool
	RetryAfter time.Duration
	Reason     string
}

type Limiter interface {
	Allow(ctx context.Context, scope string, id uint64, policy datatypes.JSONMap) (Decision, error)
}

type NoopLimiter struct{}

func (NoopLimiter) Allow(context.Context, string, uint64, datatypes.JSONMap) (Decision, error) {
	return Decision{Allowed: true}, nil
}

type RedisLimiter struct {
	client *goredis.Client
	now    func() time.Time
	prefix string
}

func NewRedisLimiter(client *goredis.Client) *RedisLimiter {
	return &RedisLimiter{client: client, now: time.Now, prefix: "model-test-platform:rate"}
}

func (l *RedisLimiter) Allow(ctx context.Context, scope string, id uint64, policy datatypes.JSONMap) (Decision, error) {
	if l == nil || l.client == nil {
		return Decision{Allowed: true}, nil
	}
	limit, ok := intPolicyValue(policy, "requests_per_minute", "requestsPerMinute", "rpm")
	if !ok || limit <= 0 {
		return Decision{Allowed: true}, nil
	}
	now := l.now().UTC()
	windowStart := now.Truncate(time.Minute)
	key := fmt.Sprintf("%s:%s:%d:rpm:%d", l.prefix, sanitize(scope), id, windowStart.Unix())
	count, err := l.client.Incr(ctx, key).Result()
	if err != nil {
		return Decision{}, err
	}
	if count == 1 {
		if err := l.client.Expire(ctx, key, time.Minute).Err(); err != nil {
			return Decision{}, err
		}
	}
	if count > int64(limit) {
		retryAfter := time.Until(windowStart.Add(time.Minute))
		if retryAfter < 0 {
			retryAfter = time.Second
		}
		return Decision{
			Allowed:    false,
			RetryAfter: retryAfter,
			Reason:     fmt.Sprintf("%s rate limit exceeded: %d requests/minute", scope, limit),
		}, nil
	}
	return Decision{Allowed: true}, nil
}

func intPolicyValue(policy datatypes.JSONMap, keys ...string) (int, bool) {
	for _, key := range keys {
		raw, ok := policy[key]
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case int:
			return value, true
		case int64:
			return int(value), true
		case float64:
			return int(value), true
		case json.Number:
			parsed, err := value.Int64()
			return int(parsed), err == nil
		case string:
			parsed, err := strconv.Atoi(value)
			return parsed, err == nil
		}
	}
	return 0, false
}

func sanitize(scope string) string {
	scope = strings.ToLower(strings.TrimSpace(scope))
	scope = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, scope)
	if scope == "" {
		return "unknown"
	}
	return scope
}
