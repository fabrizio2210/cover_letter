package main

import "github.com/go-redis/redis/v8"

func newRedisClient(cfg Config) *redis.Client {
	sentinels := parseSentinels(cfg.RedisSentinels)
	if len(sentinels) > 0 && cfg.RedisMasterName != "" {
		return redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName:    cfg.RedisMasterName,
			SentinelAddrs: sentinels,
		})
	}
	return redis.NewClient(&redis.Options{Addr: cfg.RedisHost + ":" + cfg.RedisPort})
}
