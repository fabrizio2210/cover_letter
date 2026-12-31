module github.com/fabrizio2210/cover_letter/src/go/cmd/emailer

go 1.25

require (
	github.com/fabrizio2210/cover_letter/src/go v0.0.0-00010101000000-000000000000
	github.com/go-redis/redis/v8 v8.11.5
)

replace github.com/fabrizio2210/cover_letter/src/go => ../../

require (
	github.com/cespare/xxhash/v2 v2.1.2 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
)
