#!/bin/sh
# Never trace secret expansions, including when invoked with sh -x.
set +x
set -eu

deploy() (
    set -eu
    umask 077
    [ -n "${DEPLOY_HOST:-}" ]
    [ -n "${DEPLOY_PORT:-}" ]
    [ -n "${DEPLOY_USER:-}" ]
    [ -n "${DEPLOY_SSH_KEY:-}" ]
    [ -n "${DEPLOY_KNOWN_HOSTS:-}" ]
    case "$DEPLOY_HOST" in -*|*[!a-zA-Z0-9._:-]*) exit 1 ;; esac
    case "$DEPLOY_USER" in -*|*[!a-zA-Z0-9._-]*) exit 1 ;; esac
    case "$DEPLOY_PORT" in *[!0-9]*) exit 1 ;; esac
    [ "$DEPLOY_PORT" -ge 1 ] && [ "$DEPLOY_PORT" -le 65535 ]

    local_stage=$(mktemp -d)
    trap 'rm -rf -- "$local_stage"' EXIT
    trap 'exit 1' HUP INT TERM
    printf '%s\n' "$DEPLOY_SSH_KEY" > "$local_stage/identity"
    printf '%s\n' "$DEPLOY_KNOWN_HOSTS" > "$local_stage/known_hosts"
    ssh-keygen -y -P '' -f "$local_stage/identity" > /dev/null
    (
        cd dist
        sha256sum -c magister-calendar.sha256
        tar -cf "$local_stage/artifacts.tar" magister-calendar magister-calendar.sha256
    )

    # This entire command is constant. No local values enter remote shell code.
    remote_command=$(cat <<'REMOTE'
set -eu
umask 077
upload=$(mktemp -d)
trap 'rm -rf -- "$upload"' EXIT
trap 'exit 1' HUP INT TERM
tar -xf - -C "$upload" -- magister-calendar magister-calendar.sha256
cd "$upload"
sha256sum -c magister-calendar.sha256
sudo -n /bin/sh -c '
set -eu
umask 077
binary=/opt/magister-calendar/magister-calendar
[ -f "$binary" ] && [ ! -L "$binary" ]
owner=$(stat -c %u -- "$binary")
group=$(stat -c %g -- "$binary")
mode=$(stat -c %a -- "$binary")
stage=$(mktemp -d /opt/magister-calendar/.deploy.XXXXXXXXXX)
trap '\''rm -rf -- "$stage"'\'' EXIT
trap '\''exit 1'\'' HUP INT TERM
install -o "$owner" -g "$group" -m "$mode" -- "$1/magister-calendar" "$stage/magister-calendar"
cd "$stage"
sha256sum -c "$1/magister-calendar.sha256"
mv -fT -- "$stage/magister-calendar" "$binary"
' deploy-install "$upload"
REMOTE
    )

    ssh -F /dev/null -T \
        -o BatchMode=yes \
        -o StrictHostKeyChecking=yes \
        -o UserKnownHostsFile="$local_stage/known_hosts" \
        -o GlobalKnownHostsFile=/dev/null \
        -o IdentitiesOnly=yes \
        -o IdentityAgent=none \
        -o PasswordAuthentication=no \
        -o KbdInteractiveAuthentication=no \
        -o PreferredAuthentications=publickey \
        -o ForwardAgent=no \
        -o ClearAllForwardings=yes \
        -o ConnectTimeout=30 \
        -o LogLevel=ERROR \
        -i "$local_stage/identity" \
        -p "$DEPLOY_PORT" -l "$DEPLOY_USER" \
        -- "$DEPLOY_HOST" "$remote_command" < "$local_stage/artifacts.tar"
)

# Raw SSH, key parsing, and remote errors can contain private connection data.
# Call outside an if/! condition so set -e remains active inside the function.
set +e
deploy > /dev/null 2>&1
result=$?
set -e
if [ "$result" -ne 0 ]; then
    printf '%s\n' 'Deployment failed; check required secrets, SSH access, host trust, and noninteractive sudo privately.' >&2
    exit 1
fi
printf '%s\n' 'Executable deployed successfully.'
