package main

import (
	"os"
	"strings"

	"github.com/go-redis/redis/v8"
)

// newRedisClient returns a Redis client using the same Sentinel/host
// configuration conventions as the Go API.
func newRedisClient() *redis.Client {
	sentinels := parseSentinels(os.Getenv("REDIS_SENTINELS"))
	masterName := os.Getenv("REDIS_MASTER_NAME")
	if len(sentinels) > 0 && masterName != "" {
		return redis.NewFailoverClient(&redis.FailoverOptions{
			MasterName:    masterName,
			SentinelAddrs: sentinels,
		})
	}

	redisHost := os.Getenv("REDIS_HOST")
	if redisHost == "" {
		redisHost = "localhost"
	}
	redisPort := os.Getenv("REDIS_PORT")
	if redisPort == "" {
		redisPort = "6379"
	}
	return redis.NewClient(&redis.Options{Addr: redisHost + ":" + redisPort})
}

func parseSentinels(raw string) []string {
	if raw == "" {
		return nil
	}
	var addrs []string
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" || !strings.Contains(entry, ":") {
			continue
		}
		addrs = append(addrs, entry)
	}
	return addrs
}
