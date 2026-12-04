#!/usr/bin/env bash
# Manual, image-only deployment for an EXISTING new-api Compose installation.
# Requires Bash, Docker Compose >= 2.24.4, flock (util-linux), curl, and coreutils.
# Local image cleanup additionally requires Python 3.10+ (standard library only).
set -Eeuo pipefail
umask 077

APP_DIR=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
cd "$APP_DIR"
STATE_DIR="$APP_DIR/.release"
mkdir -p "$STATE_DIR"
exec 9>"$STATE_DIR/deploy.lock"
flock -n 9 || { echo 'Another deployment is running.' >&2; exit 1; }

ACTION=${1:-status}
if [[ "$ACTION" != deploy && "$ACTION" != rollback && "$ACTION" != status && "$ACTION" != cleanup ]]; then
  echo "Usage: bash deploy-image.sh deploy ghcr.io/lgwtonylgw/new-api@sha256:..." >&2
  echo '       bash deploy-image.sh rollback | status' >&2
  echo '       bash deploy-image.sh cleanup [--apply]' >&2
  exit 2
fi

for path in .env compose.runtime.yml compose.image.yml; do
  [[ -f "$APP_DIR/$path" ]] || { echo "Required file missing: $path" >&2; exit 1; }
done
save_state() {
  printf '%s\n' "$2" > "$STATE_DIR/$1.tmp"
  mv -- "$STATE_DIR/$1.tmp" "$STATE_DIR/$1"
}

RELEASE_DIGEST='^ghcr\.io/lgwtonylgw/new-api@sha256:[a-f0-9]{64}$'
ROLLBACK_TAG='^new-api-local-rollback:[a-zA-Z0-9_.-]+$'
LIVE_ID=''
SAVED_PROJECT=''
if [[ -s "$STATE_DIR/compose-project" ]]; then
  SAVED_PROJECT=$(cat "$STATE_DIR/compose-project")
fi
if LIVE_ID=$(docker inspect --format '{{.Image}}' new-api 2>/dev/null); then
  PROJECT=$(docker inspect --format '{{ index .Config.Labels "com.docker.compose.project" }}' new-api)
  SERVICE=$(docker inspect --format '{{ index .Config.Labels "com.docker.compose.service" }}' new-api)
  ORIGINAL_DIR=$(docker inspect --format '{{ index .Config.Labels "com.docker.compose.project.working_dir" }}' new-api)
  [[ "$SERVICE" == new-api && -d "$ORIGINAL_DIR" && "$(cd "$ORIGINAL_DIR" && pwd -P)" == "$APP_DIR" ]] || {
    echo 'Install this script in the ORIGINAL new-api Compose working directory.' >&2; exit 1;
  }
  [[ -z "$SAVED_PROJECT" || "$PROJECT" == "$SAVED_PROJECT" ]] || {
    echo 'The live container and saved deployment state belong to different Compose projects.' >&2; exit 1;
  }
else
  LIVE_ID=''
  PROJECT=$SAVED_PROJECT
fi
[[ "$PROJECT" =~ ^[a-z0-9][a-z0-9_-]*$ ]] || {
  echo 'No valid Compose project found in the live container or saved deployment state.' >&2; exit 1;
}

compose() {
  NEW_API_IMAGE="$TARGET_IMAGE" docker compose \
    --project-directory "$APP_DIR" --env-file "$APP_DIR/.env" \
    -p "$PROJECT" -f "$APP_DIR/compose.runtime.yml" -f "$APP_DIR/compose.image.yml" "$@"
}

cleanup_images() {
  command -v python3 >/dev/null || { echo 'Image cleanup requires Python 3.10+.' >&2; return 1; }
  python3 "$APP_DIR/scripts/cleanup-new-api-images.py" \
    --app-dir "$APP_DIR" \
    --keep "${KEEP_ROLLBACK_IMAGES:-3}" \
    --min-age-days "${IMAGE_MIN_AGE_DAYS:-7}" "$@"
}

app_healthy() {
  curl --fail --silent --show-error --max-time 10 http://127.0.0.1:3000/api/status \
    | grep -E '"success"[[:space:]]*:[[:space:]]*true' >/dev/null
}

if [[ "$ACTION" == cleanup ]]; then
  if [[ $# -eq 1 ]]; then
    cleanup_images
  elif [[ $# -eq 2 && "$2" == --apply ]]; then
    cleanup_images --apply
  else
    echo 'Usage: bash deploy-image.sh cleanup [--apply]' >&2
    exit 2
  fi
  exit 0
fi

if [[ "$ACTION" == status ]]; then
  if [[ -n "$LIVE_ID" ]]; then
    docker inspect --format 'Image={{.Config.Image}} Status={{.State.Status}} Health={{if .State.Health}}{{.State.Health.Status}}{{else}}not-configured{{end}}' new-api
  else
    echo 'The new-api container is missing.'
  fi
  if [[ -f "$STATE_DIR/current-image" ]]; then
    printf 'Last healthy image: '; cat "$STATE_DIR/current-image"
  fi
  if [[ -f "$STATE_DIR/previous-image" ]]; then
    printf 'Rollback image: '; cat "$STATE_DIR/previous-image"
  fi
  echo "Local cleanup: keep=${KEEP_ROLLBACK_IMAGES:-3}, minimum-age=${IMAGE_MIN_AGE_DAYS:-7}d, automatic=${AUTO_CLEANUP_IMAGES:-1}"
  exit 0
fi

LAST_HEALTHY_IMAGE=''
LAST_HEALTHY_ID=''
if [[ -s "$STATE_DIR/current-image" ]]; then
  LAST_HEALTHY_IMAGE=$(cat "$STATE_DIR/current-image")
  [[ "$LAST_HEALTHY_IMAGE" =~ $RELEASE_DIGEST || "$LAST_HEALTHY_IMAGE" =~ $ROLLBACK_TAG ]] || {
    echo 'Invalid saved last healthy image reference.' >&2; exit 1;
  }
  LAST_HEALTHY_ID=$(docker image inspect --format '{{.Id}}' "$LAST_HEALTHY_IMAGE" 2>/dev/null) || LAST_HEALTHY_ID=''
fi

if [[ "$ACTION" == deploy ]]; then
  TARGET_IMAGE=${2:-}
  [[ "$TARGET_IMAGE" =~ $RELEASE_DIGEST ]] || {
    echo 'Use the exact ghcr.io/lgwtonylgw/new-api@sha256:... value from Actions Summary.' >&2; exit 2;
  }
else
  if [[ -n "$LAST_HEALTHY_ID" && "$LIVE_ID" != "$LAST_HEALTHY_ID" ]]; then
    TARGET_IMAGE=$LAST_HEALTHY_IMAGE
  else
    [[ -s "$STATE_DIR/previous-image" ]] || { echo 'No saved rollback image.' >&2; exit 1; }
    TARGET_IMAGE=$(cat "$STATE_DIR/previous-image")
    [[ "$TARGET_IMAGE" =~ $ROLLBACK_TAG ]] || { echo 'Invalid saved rollback image reference.' >&2; exit 1; }
  fi
  echo 'Application rollback only. Database compatibility must be verified before using this command.'
fi

# Validate without printing interpolated secrets.
compose config --quiet

if [[ "$ACTION" == deploy ]]; then
  # Download completely before replacing the currently serving container.
  docker pull "$TARGET_IMAGE"
else
  # Rollback uses a retained local image and never depends on the registry.
  docker image inspect "$TARGET_IMAGE" >/dev/null
fi

IMAGE_ARCH=$(docker image inspect --format '{{.Architecture}}' "$TARGET_IMAGE")
case "$(uname -m)" in
  x86_64) SERVER_ARCH=amd64 ;;
  aarch64|arm64) SERVER_ARCH=arm64 ;;
  *) echo 'Unsupported host architecture.' >&2; exit 1 ;;
esac
[[ "$IMAGE_ARCH" == "$SERVER_ARCH" ]] || {
  echo "Image architecture $IMAGE_ARCH does not match server $SERVER_ARCH." >&2; exit 1;
}

save_state compose-project "$PROJECT"
if [[ "$ACTION" == deploy && -z "$LAST_HEALTHY_ID" ]]; then
  # Bootstrap or recover release state before replacing the current container.
  if [[ -z "$LIVE_ID" ]] || ! app_healthy; then
    echo 'No last healthy image is available for rollback. Deployment stopped before replacing the container.' >&2
    exit 1
  fi
  LAST_HEALTHY_IMAGE="new-api-local-rollback:$(date -u +%Y%m%dT%H%M%SZ)-$RANDOM"
  docker tag "$LIVE_ID" "$LAST_HEALTHY_IMAGE"
  LAST_HEALTHY_ID=$LIVE_ID
  save_state current-image "$LAST_HEALTHY_IMAGE"
fi

ROLLBACK_IMAGE=''
TARGET_ID=$(docker image inspect --format '{{.Id}}' "$TARGET_IMAGE")
if [[ "$ACTION" == deploy && -n "$LAST_HEALTHY_ID" && "$LAST_HEALTHY_ID" != "$TARGET_ID" ]]; then
  ROLLBACK_IMAGE=$LAST_HEALTHY_IMAGE
  if [[ ! "$ROLLBACK_IMAGE" =~ $ROLLBACK_TAG ]]; then
    ROLLBACK_IMAGE="new-api-local-rollback:$(date -u +%Y%m%dT%H%M%SZ)-$RANDOM"
    docker tag "$LAST_HEALTHY_ID" "$ROLLBACK_IMAGE"
  fi
fi

if compose up -d --no-deps --no-build --pull never --wait --wait-timeout 180 new-api && app_healthy; then
  if [[ -n "$ROLLBACK_IMAGE" ]]; then
    save_state previous-image "$ROLLBACK_IMAGE"
    printf '%s\tprevious=%s\tnew=%s\n' "$(date -u +%FT%TZ)" "$LAST_HEALTHY_IMAGE" "$TARGET_IMAGE" >> "$STATE_DIR/history.log"
  fi
  save_state current-image "$TARGET_IMAGE"
  printf '%s\tsuccess=%s\n' "$(date -u +%FT%TZ)" "$TARGET_IMAGE" >> "$STATE_DIR/history.log"
  echo "Deployment healthy: $TARGET_IMAGE"
  if [[ "$ACTION" == deploy && "${AUTO_CLEANUP_IMAGES:-1}" == 1 ]]; then
    if ! cleanup_images --apply; then
      echo 'Warning: image cleanup did not finish. The application deployment is healthy.' >&2
    fi
  fi
  exit 0
fi

printf '%s\tfailed=%s\n' "$(date -u +%FT%TZ)" "$TARGET_IMAGE" >> "$STATE_DIR/history.log"
echo 'Deployment failed health checks. No automatic database or application rollback was performed.' >&2
echo 'After checking schema compatibility, use: bash deploy-image.sh rollback' >&2
echo 'Inspect application logs locally; redact credentials before sharing.' >&2
exit 1
