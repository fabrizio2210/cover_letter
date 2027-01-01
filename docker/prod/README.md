# Production stack

The production stack runs on the three-node Docker Swarm formed by
`raspberrypi5`, `raspberrypi6`, and `raspberrypi7`.

## MongoDB replica set

MongoDB runs as the `coverletter-rs` replica set. Each member is constrained to
one node and stores its data in the node-local directory:

```text
/mnt/disk-usb1/docker/coverletter/mongo
```

The directory must exist before deploying the stack, must be owned by UID and
GID 999, and must have mode `0700`. The `mongo-rs-init` replicated job waits for
all members and initializes a new replica set. It does not reconfigure an
existing replica set.

MongoDB authentication is intentionally disabled. The database is not
published on a host port and is reachable only from services attached to the
stack-managed `coverletter_backend` network. Any container on that network has
unrestricted database access.

## Redis Sentinel

Redis runs as a three-node Sentinel deployment for high availability, not
sharding: one primary and two replicas, each holding a full copy, with three
sentinels monitoring the primary at quorum 2. Each data node is constrained to
one node and stores its RDB snapshot files in the node-local directory:

```text
/mnt/disk-usb1/docker/coverletter/redis
```

The directory must exist before deploying the stack, must be owned by UID and
GID 999, and must have mode `0700`. Run on `raspberrypi5`, `raspberrypi6`, and
`raspberrypi7`:

```sh
sudo install -d -o 999 -g 999 -m 0700 /mnt/disk-usb1/docker/coverletter/redis
```

`redis1` is the initial primary; `redis2` and `redis3` start with
`--replicaof redis1 6379`. Persistence is RDB-only (`--save`), intentionally
without AOF, so an unclean shutdown cannot leave a corrupt append-only file that
blocks startup; the queued data is ephemeral and replayable. Each node also sets
`--min-replicas-to-write 1` so an isolated primary refuses writes and cannot
diverge during a partition. Sentinels monitor the master named
`coverletter-redis` with quorum 2; their configuration is written to
`/tmp/sentinel.conf` by the container entrypoint before starting
`redis-server --sentinel`. Applications connect through the sentinels
(`REDIS_SENTINELS`) using failover-aware clients, so a single node failure
triggers automatic failover.

Redis authentication is intentionally disabled, matching MongoDB. The data
nodes are not published on a host port and are reachable only from services on
the `coverletter_backend` network.

### Verification and controlled failover

From a Swarm manager:

```sh
docker service ps coverletter_redis1 coverletter_redis2 coverletter_redis3
docker service ps coverletter_sentinel1 coverletter_sentinel2 coverletter_sentinel3
```

On `raspberrypi5`, inspect replication state:

```sh
docker exec "$(docker ps -q --filter name=coverletter_redis1)" \
  redis-cli info replication
```

Inspect the sentinel view from any sentinel:

```sh
docker exec "$(docker ps -q --filter name=coverletter_sentinel1)" \
  redis-cli -p 26379 sentinel masters
docker exec "$(docker ps -q --filter name=coverletter_sentinel1)" \
  redis-cli -p 26379 sentinel replicas coverletter-redis
```

Controlled failover: scale the current primary to zero, confirm a replica is
promoted and the application remains usable, then restore it:

```sh
docker service scale coverletter_redis1=0
# wait, then confirm redis2 or redis3 reports role:master
docker service scale coverletter_redis1=1
```

Redis is a queue/pub-sub transport only; MongoDB is the source of truth, so
in-flight queue messages may be lost during failover and can be re-triggered.

## Networks

Backend services use the stack-managed `coverletter_backend` overlay. It is not
an internal Docker network because crawlers and AI services require outbound
Internet access.

The API, mongo-express, and frontend also join the external `traefik_backends`
network. Their `traefik.docker.network` label explicitly selects that network so
Traefik does not attempt to route through the private overlay. The frontend
joins both `coverletter_backend` (so the Swarm-side Zabbix agent can scrape its
internal metrics port) and `traefik_backends`.

Mongo-express remains exposed through Traefik without dedicated HTTP
authentication. Adding that authentication is tracked as separate work.


## Observability agent

Application services expose Prometheus-format `/metrics` on internal port
`9090` (including the frontend nginx container, which serves `/metrics` and
`/healthz` on its internal port `9090`; port `80` stays application-only). A
single-replica `zabbix-agent` Swarm service attached to `coverletter_backend`
uses Zabbix **active checks** to scrape those endpoints and send results
outbound to the Zabbix server.

Required Swarm secret (value is managed outside the repository and never
committed):

```sh
printf '%s' '<zabbix-server-or-proxy:10051>' | docker secret create COVERLETTER_ZBX_SERVER_ACTIVE -
```

Plain agent hostname configuration:

- `ZBX_HOSTNAME` defaults to `coverletter-app` and must match the active-agent host name configured in Zabbix.
- `COVERLETTER_ZBX_SERVER_ACTIVE` is mounted only into the `zabbix-agent` service; the entrypoint generates the runtime agent configuration and does not log the secret.
- Optional TLS PSK secrets, if used, should follow the same Swarm-secret pattern.

The agent exposes the UserParameter `curator.metrics[<service>]` backed by
`curator-metrics.py`, which resolves Swarm tasks, fetches `/metrics` with a
short timeout, merges scaled replicas, and always emits
`coverletter_target_up{service="..."}`. Zabbix host/template/dashboard setup is
managed separately. See `docs/observability/SPEC.md`.

## Heuristic careers worker

`enrichment-heuristic-careers` is a single-replica, CPU-only fallback worker
behind `enrichment-ats-enrichment`. Its ONNX Runtime image is limited to 512M
memory (256M reservation), so the INT8 cross-encoder and tokenizer must be
baked into the image under `/app/models/heuristic_cross_encoder` before build
(see `models/heuristic_cross_encoder/README.md`). The worker performs no model
downloads or headless browser rendering. The producer flag
`CRAWLER_ENABLE_HEURISTIC_CAREERS_FALLBACK` can be set back to `0` to stop
fallback fan-out without redeploying this worker.
