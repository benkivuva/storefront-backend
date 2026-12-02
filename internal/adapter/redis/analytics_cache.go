package redis

import (
	"context"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// AnalyticsCache is the small get/set cache the analytics service uses. It is
// separate from Cache because analytics needs to report whether a result was a
// hit and because a Redis failure must fail open, never fail the request.
type AnalyticsCache struct {
	client goredis.UniversalClient
	prefix string
}

func NewAnalyticsCache(client goredis.UniversalClient, prefix string) *AnalyticsCache {
	return &AnalyticsCache{client: client, prefix: prefix}
}

func (c *AnalyticsCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	value, err := c.client.Get(ctx, c.prefix+":"+key).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (c *AnalyticsCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return c.client.Set(ctx, c.prefix+":"+key, value, ttl).Err()
}
