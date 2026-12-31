#!/bin/sh
set -eu

SECRET_FILE="/run/secrets/COVERLETTER_ZBX_SERVER_ACTIVE"
if [ ! -r "$SECRET_FILE" ]; then
  echo "zabbix-agent: missing secret $SECRET_FILE" >&2
  exit 1
fi

SERVER_ACTIVE="$(tr -d '\r\n' < "$SECRET_FILE")"
if [ -z "$SERVER_ACTIVE" ]; then
  echo "zabbix-agent: secret COVERLETTER_ZBX_SERVER_ACTIVE is empty" >&2
  exit 1
fi
if [ -z "${ZBX_HOSTNAME:-}" ]; then
  echo "zabbix-agent: ZBX_HOSTNAME must be set" >&2
  exit 1
fi

CONFIG="/tmp/zabbix_agent2.conf"
umask 077
cat > "$CONFIG" <<EOF
LogType=console
Hostname=${ZBX_HOSTNAME}
ServerActive=${SERVER_ACTIVE}
Server=127.0.0.1
ListenPort=10050
Timeout=10
AllowRoot=1
PidFile=/tmp/zabbix_agent2.pid
UserParameter=curator.metrics[*],/usr/local/bin/curator-metrics.py "\$1"
EOF

if [ -x /usr/sbin/zabbix_agent2 ]; then
  AGENT_BIN=/usr/sbin/zabbix_agent2
elif command -v zabbix_agent2 >/dev/null 2>&1; then
  AGENT_BIN="$(command -v zabbix_agent2)"
else
  echo "zabbix-agent: zabbix_agent2 binary not found" >&2
  exit 1
fi

exec "$AGENT_BIN" -f -c "$CONFIG"
