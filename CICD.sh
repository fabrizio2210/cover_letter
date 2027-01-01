#!/bin/bash -xe

#############
# Environment

case "$(uname -m)" in
  x86_64)
    arch="x86_64"
    ;;
  aarch64|arm64)
    arch="arm64"
    ;;
  *)
    echo "Unsupported build architecture: $(uname -m)"
    exit 2
    ;;
esac

DOCKER_ORG="${DOCKER_ORG:-fabrizio2210}"
CANDIDATE_TAG="${CANDIDATE_TAG:-candidate-${CI_COMMIT_SHA:-$(git rev-parse --short HEAD)}}"
PROMOTE_TAGS="${PROMOTE_TAGS:-$arch}"
STACK_NAME="${STACK_NAME:-coverletter}"
STACK_FILE="${STACK_FILE:-docker/prod/stack.yml}"
DEPLOY_TAG="${DEPLOY_TAG:-${PROMOTE_TAGS%% *}}"

if [ -z "$DEPLOY_TAG" ] ; then
  DEPLOY_TAG="$arch"
fi

declare -A CANDIDATE_DIGESTS

######################
# Supporting functions

build_candidate_image() {
  local image="$1"
  local dockerfile="$2"
  shift 2
  local -a extra_build_args=("$@")
  local tag="$DOCKER_ORG/$image:$CANDIDATE_TAG-$arch"
  docker buildx build --cache-from type=registry,ref=$DOCKER_ORG/$image:$arch --push -t "$tag" -f "$dockerfile" "${extra_build_args[@]}" .

  local digest
  digest="$(docker buildx imagetools inspect "$tag" | awk '/^Digest:/ {print $2; exit}')"

  if [ -z "$digest" ]; then
    echo "Failed to resolve digest for candidate image: $tag"
    exit 2
  fi

  CANDIDATE_DIGESTS["$image"]="$digest"
  echo "[ci] candidate image built: $tag@$digest"
}

promote_candidate_image() {
  local image="$1"
  local digest="$2"
  local promote_tag

  for promote_tag in $PROMOTE_TAGS; do
    docker buildx imagetools create -t "$DOCKER_ORG/$image:$promote_tag" "$DOCKER_ORG/$image@$digest"
    echo "[ci] promoted $DOCKER_ORG/$image@$digest -> $DOCKER_ORG/$image:$promote_tag"
  done
}

assert_swarm_secret_exists() {
  local secret_name="$1"

  if ! docker secret inspect "$secret_name" >/dev/null 2>&1; then
    echo "Missing required Docker Swarm secret: $secret_name"
    exit 2
  fi
}

assert_swarm_jwt_secrets_valid() {
  local validator_image="${JWT_SECRET_VALIDATOR_IMAGE:-${DOCKER_ORG}/coverletter-api:${DEPLOY_TAG}}"
  local validation_output

  # Docker does not expose Swarm secret values via the API. Run a one-shot
  # service with the secrets mounted and validate them without printing their
  # contents. The API startup checks these same conditions and fails closed, so
  # catching them here prevents deploying a stack whose API cannot start.
  if ! validation_output="$(
    set -u
    service_name="coverletter-jwt-secret-check-$(date +%s)-$$"
    cleanup_secret_check() {
      docker service rm "$service_name" >/dev/null 2>&1 || true
    }
    trap cleanup_secret_check EXIT

    if ! docker service create --detach --name "$service_name" \
        --restart-condition none --with-registry-auth \
        --secret COVERLETTER_JWT_SECRET \
        --secret COVERLETTER_ADMIN_JWT_SECRET \
        --entrypoint /bin/sh "$validator_image" -c '
          set -eu
          jwt_secret="$(cat /run/secrets/COVERLETTER_JWT_SECRET)"
          admin_jwt_secret="$(cat /run/secrets/COVERLETTER_ADMIN_JWT_SECRET)"
          validate_secret() {
            name="$1"
            value="$2"
            [ -n "$(printf "%s" "$value" | tr -d "[:space:]")" ] || {
              echo "$name must be set"
              exit 1
            }
            [ "$value" != "change_this_secret" ] || {
              echo "$name must not use the placeholder value"
              exit 1
            }
            bytes="$(printf "%s" "$value" | wc -c | tr -d " ")"
            [ "$bytes" -ge 32 ] || {
              echo "$name must be at least 32 bytes"
              exit 1
            }
          }
          validate_secret JWT_SECRET "$jwt_secret"
          validate_secret ADMIN_JWT_SECRET "$admin_jwt_secret"
          [ "$jwt_secret" != "$admin_jwt_secret" ] || {
            echo "JWT_SECRET and ADMIN_JWT_SECRET must be different"
            exit 1
          }
        ' >/dev/null 2>&1; then
      echo "could not start JWT secret validation service"
      exit 1
    fi

    state=""
    for _ in $(seq 1 120); do
      state="$(docker service ps "$service_name" --format '{{.CurrentState}}' 2>/dev/null | head -n 1 || true)"
      case "$state" in
        Complete*) exit 0 ;;
        Failed*|Rejected*|Shutdown*) break ;;
      esac
      sleep 1
    done

    docker service logs --raw --tail 20 "$service_name" 2>&1 || true
    if [ -z "$state" ]; then
      echo "timed out waiting for JWT secret validation service"
    else
      echo "JWT secret validation service did not complete: $state"
    fi
    exit 1
  )"; then
    echo "Invalid production JWT secrets; refusing deployment:"
    printf '%s\n' "$validation_output"
    exit 2
  fi

  echo "[ci] production JWT secrets validated"
}

################
# Login creation

if [ ! -f ~/.docker/config.json ] ; then 
  mkdir -p ~/.docker/

  if [ -z "$DOCKER_LOGIN" ] ; then
	  echo "Docker login not found in the environment, set DOCKER_LOGIN"
  else
    cat << EOF > ~/.docker/config.json
{
  "experimental": "enabled",
        "auths": {
                "https://index.docker.io/v1/": {
                        "auth": "$DOCKER_LOGIN"
                }
        },
        "HttpHeaders": {
                "User-Agent": "Docker-Client/17.12.1-ce (linux)"
        }
}
EOF
  fi
fi

##################
# BUILD BASE IMAGE
if [ "$MANUAL_TRIGGER" == "1" ]; then
  docker builder prune --all -f
  docker buildx build -t fabrizio2210/docker_light-cover_letter:$arch --push -f docker/x86_64/Dockerfile-container .
fi


########################
# BUILD CANDIDATE IMAGES (always-on)
export E2E_COMPOSE_FILE="${E2E_COMPOSE_FILE:-tests/e2e/docker-compose.candidate.yml}"
export E2E_WORKFLOW1_COMPOSE_FILE="${E2E_WORKFLOW1_COMPOSE_FILE:-tests/e2e/docker-compose.workflow1.yml}"

# Service images
build_candidate_image "coverletter-api" "docker/x86_64/Dockerfile-api"
build_candidate_image "coverletter-emailer" "docker/x86_64/Dockerfile-emailer"
build_candidate_image "coverletter-alerter" "docker/x86_64/Dockerfile-alerter"
build_candidate_image "coverletter-ai-scorer" "docker/x86_64/Dockerfile-ai-scorer"
build_candidate_image "coverletter-web-crawler" "docker/x86_64/Dockerfile-web-crawler"
build_candidate_image "coverletter-frontend" "docker/x86_64/Dockerfile-frontend"
build_candidate_image "coverletter-crawler-4dayweek" "docker/x86_64/Dockerfile-crawler-4dayweek"
build_candidate_image "coverletter-crawler-ats-job-extraction" "docker/x86_64/Dockerfile-crawler-ats-job-extraction"
build_candidate_image "coverletter-crawler-hackernews" "docker/x86_64/Dockerfile-crawler-hackernews"
build_candidate_image "coverletter-crawler-levelsfyi" "docker/x86_64/Dockerfile-crawler-levelsfyi"
build_candidate_image "coverletter-crawler-ycombinator" "docker/x86_64/Dockerfile-crawler-ycombinator"
build_candidate_image "coverletter-enrichment-ats-enrichment" "docker/x86_64/Dockerfile-enrichment-ats-enrichment"
build_candidate_image "coverletter-enrichment-heuristic-careers" "docker/x86_64/Dockerfile-enrichment-heuristic-careers"
build_candidate_image "coverletter-enrichment-retiring-jobs" "docker/x86_64/Dockerfile-enrichment-retiring-jobs"
build_candidate_image "coverletter-zabbix-agent" "docker/x86_64/Dockerfile-zabbix-agent"

# Export E2E image digests for harness services
export E2E_IMAGE_API="$DOCKER_ORG/coverletter-api@${CANDIDATE_DIGESTS[coverletter-api]}"
export E2E_IMAGE_ALERTER="$DOCKER_ORG/coverletter-alerter@${CANDIDATE_DIGESTS[coverletter-alerter]}"
export E2E_IMAGE_AI_SCORER="$DOCKER_ORG/coverletter-ai-scorer@${CANDIDATE_DIGESTS[coverletter-ai-scorer]}"
export E2E_IMAGE_WEB_CRAWLER="$DOCKER_ORG/coverletter-web-crawler@${CANDIDATE_DIGESTS[coverletter-web-crawler]}"


########################
# PYTHON DEPENDENCY SAFE NET
pip_cmd=""
if [ -x "/opt/venv/bin/pip" ] ; then
  pip_cmd="/opt/venv/bin/pip"
elif [ -x "$PWD/.venv/bin/pip" ] ; then
  pip_cmd="$PWD/.venv/bin/pip"
elif [ -n "$VIRTUAL_ENV" ] && [ -x "$VIRTUAL_ENV/bin/pip" ] ; then
  pip_cmd="$VIRTUAL_ENV/bin/pip"
fi

if [ -n "$pip_cmd" ] ; then
  "$pip_cmd" install --upgrade pip
  "$pip_cmd" install -r src/python/ai_scorer/requirements.txt
  "$pip_cmd" install -r src/python/web_crawler/requirements.txt
else
  echo "Skipping Python dependency bootstrap: no virtualenv pip found"
fi

#######
# TESTS
bash scripts/test-gate.sh --mode full

########################
# PROMOTE ALL CANDIDATES (unconditional, after tests pass)
echo "[ci] Promoting all candidate images to $PROMOTE_TAGS"
promote_candidate_image "coverletter-api" "${CANDIDATE_DIGESTS[coverletter-api]}"
promote_candidate_image "coverletter-emailer" "${CANDIDATE_DIGESTS[coverletter-emailer]}"
promote_candidate_image "coverletter-alerter" "${CANDIDATE_DIGESTS[coverletter-alerter]}"
promote_candidate_image "coverletter-ai-scorer" "${CANDIDATE_DIGESTS[coverletter-ai-scorer]}"
promote_candidate_image "coverletter-web-crawler" "${CANDIDATE_DIGESTS[coverletter-web-crawler]}"
promote_candidate_image "coverletter-frontend" "${CANDIDATE_DIGESTS[coverletter-frontend]}"
promote_candidate_image "coverletter-crawler-4dayweek" "${CANDIDATE_DIGESTS[coverletter-crawler-4dayweek]}"
promote_candidate_image "coverletter-crawler-ats-job-extraction" "${CANDIDATE_DIGESTS[coverletter-crawler-ats-job-extraction]}"
promote_candidate_image "coverletter-crawler-hackernews" "${CANDIDATE_DIGESTS[coverletter-crawler-hackernews]}"
promote_candidate_image "coverletter-crawler-levelsfyi" "${CANDIDATE_DIGESTS[coverletter-crawler-levelsfyi]}"
promote_candidate_image "coverletter-crawler-ycombinator" "${CANDIDATE_DIGESTS[coverletter-crawler-ycombinator]}"
promote_candidate_image "coverletter-enrichment-ats-enrichment" "${CANDIDATE_DIGESTS[coverletter-enrichment-ats-enrichment]}"
promote_candidate_image "coverletter-enrichment-heuristic-careers" "${CANDIDATE_DIGESTS[coverletter-enrichment-heuristic-careers]}"
promote_candidate_image "coverletter-enrichment-retiring-jobs" "${CANDIDATE_DIGESTS[coverletter-enrichment-retiring-jobs]}"
promote_candidate_image "coverletter-zabbix-agent" "${CANDIDATE_DIGESTS[coverletter-zabbix-agent]}"

######################
# SWARM STACK DEPLOY

if [ "${DEPLOY:-0}" == "1" ]; then
  if [ "$(docker info --format '{{.Swarm.LocalNodeState}}')" != "active" ]; then
    echo "Docker Swarm is not active on this node"
    exit 2
  fi

  if [ "$(docker info --format '{{.Swarm.ControlAvailable}}')" != "true" ]; then
    echo "Current node is not a Swarm manager"
    exit 2
  fi

  for required_secret in COVERLETTER_GEMINI_TOKEN COVERLETTER_ADMIN_PASSWORD COVERLETTER_AUTH_USERS_JSON COVERLETTER_AUTH_ALLOWED_EMAILS COVERLETTER_APP_BASE_URL COVERLETTER_ADMIN_JWT_SECRET COVERLETTER_JWT_SECRET COVERLETTER_SERPER_API_KEY COVERLETTER_SMTP_USERNAME COVERLETTER_SMTP_PASSWORD COVERLETTER_ZBX_SERVER_ACTIVE; do
    assert_swarm_secret_exists "$required_secret"
  done

  assert_swarm_jwt_secrets_valid

  export DOCKER_ORG
  export DEPLOY_TAG

  docker stack deploy --prune --with-registry-auth -c "$STACK_FILE" "$STACK_NAME"
  docker stack services "$STACK_NAME"
else
  echo "Skipping stack deployment: DEPLOY is not set to 1"
fi

######################
# Cleanup
docker system prune -f
