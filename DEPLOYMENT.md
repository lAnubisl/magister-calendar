# Deployment

The pipeline updates the existing native Linux ARMv6 cron installation. The
server inventory specifies `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6`.
The build image supplies Go 1.27. No application execution occurs in CI.

`.woodpecker.yaml` has two steps: `build` and `deploy`. Push, pull request, and
manual events build the executable and SHA-256 manifest in `dist/`. Deploy
depends on a successful build and runs only for push or manual events on `main`.
Top-level `concurrency: 1` queues additional runs of this workflow, including
build and deploy, instead of allowing overlapping deployments. See the
[Woodpecker concurrency documentation](https://woodpecker-ci.org/docs/usage/workflows#concurrency).

## Repository secrets

In the Woodpecker repository's Secrets settings, create all five secrets below.
Enable each for **push and manual only**; leave pull requests disabled. Leave
plugin/image restrictions empty: this deployment uses commands, not a plugin.
Only the deploy step receives these values; there are no fallback values.

| Secret | Value to configure |
| --- | --- |
| `deploy_host` | Confirmed SSH hostname or IP, without a username or port suffix. |
| `deploy_port` | Explicit numeric SSH port, between 1 and 65535. |
| `deploy_user` | Existing deployment SSH login account. |
| `deploy_ssh_key` | Complete multiline, passphrase-free OpenSSH private key, including its header and footer. |
| `deploy_known_hosts` | Independently verified server public host-key entry matching the exact hostname/IP and port used above. |

Reuse the existing deployment key where possible. The CI public login key belongs
in the deployment login account's `~/.ssh/authorized_keys`; Woodpecker holds the
corresponding private key. A server-side copy of that private key is unnecessary
after saving it in Woodpecker. Do not replace application keys or other SSH keys.

`deploy_known_hosts` contains the **server's public host key**, which is different
from the login key. Obtain and verify its fingerprint through a trusted channel
such as the server console or existing verified inventory. A nondefault SSH port
uses `[hostname]:port` known-hosts syntax; its hostname/IP and port must match the
secrets. Do not trust an unverified network key scan. SSH uses strict host-key
checking, only the supplied identity and known-hosts file, no agent, no ambient
SSH configuration, and no password or interactive authentication. Temporary key
and trust files are private and removed when the deploy script exits.

## Access and prerequisites

Enable this repository in Woodpecker with `.woodpecker.yaml` as its pipeline
configuration. Use a Woodpecker version supporting workflow `concurrency: 1`.
Allow push, pull request, and manual workflows. Disable any repository setting
that cancels a running pipeline when a newer commit arrives, so queued deployments
can finish and clean up. Keep repository write access restricted: writers can
change the commands that receive push/manual secrets.

The runner needs DNS and HTTPS access to its Git forge, container registries,
Go module proxy/checksum services, and Alpine package repositories. It also needs
TCP access to the deployment host at the configured SSH port. The build container
provides Go, a POSIX shell, tar, and SHA-256 tools; the deploy container installs
the OpenSSH client. No inbound application port is required.

The existing server needs SSH public-key authentication, a POSIX login shell,
`/bin/sh`, `sudo`, GNU-compatible `stat`, `install`, `mv`, `mktemp`, `rm`,
`sha256sum`, and `tar`. The login account must be able to create and remove private
temporary directories. `/opt/magister-calendar` and its existing executable must
already exist. GNU `mv -T` must be supported. No compiler or new runtime is needed
on the server. Its existing outbound application access remains unchanged.

### Exact sudo requirement

The remote login runs `sudo -n /bin/sh -c <constant-install-command>
deploy-install <temporary-upload-directory>`. The temporary path is a positional
argument, never interpolated into shell code. Sudo must allow this command as the
superuser without a password, terminal, or interactive prompt. The shell command
uses `stat`, `mktemp`, `install`, `sha256sum`, `mv`, and `rm` as the superuser.
The script does not elevate separately for individual tools.

An administrator must review existing policy and, if necessary, manually authorize
passwordless `/bin/sh` with these arguments for the selected login account, with
no requiretty restriction. Allowing the individual tools alone is insufficient.
No sudoers policy is installed by this repository. Permission to invoke a
superuser shell **effectively gives the deployment key root authority**; the
constant command in this script does not constrain someone who possesses that
key and can open another SSH session. Restrict key access accordingly.

## Installation behavior

Only the executable and its checksum are archived and uploaded over one SSH
connection into a private temporary directory. The server verifies the uploaded
checksum before installation. It reads the existing executable's numeric owner,
group, and mode, prepares a replacement with those same attributes in a private
temporary directory under `/opt/magister-calendar`, verifies the prepared
executable again, then atomically renames it over
`/opt/magister-calendar/magister-calendar`. There are no deployment backups or
automatic rollbacks. Local and remote deployment temporary files are cleaned on
normal exit and handled signals. A forced kill, host crash, or connection loss
that prevents remote cleanup may require an administrator to remove only the
abandoned deployment temporary directory.

Cron stays unchanged, running every three hours in the server's existing timezone
under its existing service account, with `/etc/magister-calendar` as the working
directory. The application reads `config.json` there and exits after each sync.
Deployment neither waits for a running cycle nor starts another: an active
process finishes using its old executable; subsequent cron invocations use the
replacement. No service is restarted, and no configuration validation or health
check is performed.

Configuration and credentials under `/etc/magister-calendar`, tokens, persistent
data, state and recovery files under `/var/lib/magister-calendar`, logs and
journals, application SSH material, cron and logrotate files, service units,
and unrelated services are preserved. The existing service account and all
runtime settings are retained. Deployment errors produce only a generic message;
investigate connection details and sudo policy privately without publishing keys,
credential files, or raw diagnostics.

## Recovery

Redeploy a known-good revision using this same build and deploy path. On `main`,
revert the faulty application changes while retaining this pipeline, review and
push the resulting commit, or manually run a known-good `main` revision containing
this pipeline from Woodpecker. Check for newer queued deployments before recovery
so they do not immediately supersede it. Recovery replaces only the executable;
it does not restore old tokens, configuration, state, or recovery files. The next
scheduled invocation uses the recovered executable.
