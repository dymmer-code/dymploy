# dymploy.yaml: format reference (version 1)

The file every repository carries in its root (`dymploy.yaml` or `dymploy.yml`, not both), or multiple manifest files under `dymploy.d/*.yaml` (or `.yml`) for monorepos. It says when to run, how to build, what to pack and, optionally, where to deploy. Check it with `dymploy validate`, try it with `dymploy try`, and give your editor the JSON Schema (`dymploy schema`).

## Principles

1. **The file comes from a repository: it is untrusted input.** Unknown keys, anchors and aliases are errors; every size
   is bounded (64 KiB the file, 100 steps, 8 KiB per script); no path may leave the repository or the build; the file
   cannot be a symbolic link.
2. **It may name a target, it does not define one.** `deploy.target` is the *name* of a target configured on the dymploy
   server, or it is left out and the application the run is for says where it goes (see "Where it deploys"). Machines,
   users, keys and which repositories may use which target belong to the server's configuration, never to the file.
   Whoever can push to an allowed branch can change the commands, but cannot point them at a machine the server has not
   granted.
3. **No secrets.** The format has nowhere to put them (and `DYMPLOY_*` variables are reserved). Secrets and database
   migrations live on the target.

## Structure

```yaml
version: 1                  # required; the format version this dymploy understands
on:                         # optional; trigger filters (useful in dymploy.d/*.yaml)
  branches: [main]          # glob patterns for branches
  tags: ["v*"]              # glob patterns for tags
  paths: ["web/**"]         # glob patterns for changed files (supports !exclusions)
build:                      # required
  image: …                  # the environment: from (an image) or dockerfile (one of the repository), exactly one
  env: {…}                  # variables for every step
  network: default | none   # none cuts the network of every step
  limits: {cpus, memory, timeout, nofile}
  cache: [{name, path}]     # container directories kept between builds
  steps: [{name, run, image, workdir, env}]
artifact:                   # optional; required when there is a deploy
  name: …                   # optional (defaults to the base name of the first path)
  paths: […]
  exclude: […]
deploy:                     # optional; without it the job only builds
  target: production        # optional: left out, the application the run is for says where (target or targets, not both)
  timeout: 10m
  secrets: false            # true: the server puts the target's secrets on it for the steps
  steps: [{name, run, env}]
  check: {run, attempts, interval, timeout}
  after: {steps: […]}       # optional
  steps_undo: […]           # optional recovery
  finally: {steps: […]}     # optional cleanup/notification
  secrets_steps: [{name, run, env}]   # optional: what `dymploy secrets` runs to change only the secrets (needs secrets: true)
  secrets_undo: [{name, run, env}]    # optional: put back what secrets_steps replaced if they or the check fail
```

A job with **neither `artifact` nor `deploy`** only checks the code (tests, linters): it builds, runs its steps and
succeeds or fails with them.

## on (triggers)

Optional filters that decide whether a manifest runs for a given event (especially useful when a repository has multiple manifests in `dymploy.d/*.yaml`):

- **`branches`**: list of glob patterns (`*`, `**`, `?`, `!exclusion`). Matched against the push branch name. If `branches` is set and `tags` is not, tag pushes do not run this manifest.
- **`tags`**: list of glob patterns matched against the tag name. If `tags` is set and `branches` is not, branch pushes do not run this manifest.
- **`paths`**: list of relative path glob patterns (`*`, `**`, `?`, `!exclusion`) matched against the files added, modified, or removed in a webhook push. If a job is started manually without a commit file list, `paths` does not block it.

## build

- **`image`**: `from: debian:13` (pulled) **or** `dockerfile: path` with optional `context` and `args` (built from the
  repository's Dockerfile; the image belongs to the job and is removed afterwards; the Dockerfile and the context cannot
  leave the repository). Not both. `context` and `args` only go with `dockerfile`. If the environment must install
  packages (compilers, git), do it in the Dockerfile: the steps run without privileges.
- **`steps`** (at least one): each is a `run` script (run with `sh -ec`, so it stops at the first failing command) and,
  optionally, a `name` (unique), an `image` (another image for this step only, like the services of a compose file), a
  `workdir` (relative to the repository) and an `env`. Every step runs in its own container with the repository at
  `/work`, as the daemon's own uid:gid and with `HOME=/tmp`.
- **`cache`**: `name` (lowercase letters, digits, `. _ -`, unique) and `path` (absolute inside the container, no `..`).
  Kept per repository between builds. **They must not be inside `/work`** (that is the build tree, and the artifact is read
  from it): use paths such as `/cache/...` and the variables of your tools (`MIX_HOME`, `npm_config_cache`…).
- **`limits`**: `cpus` (> 0, ≤ 64), `memory` (`512m`, `2g`…), `timeout` (default 30m, at most 4h, for the whole build; when
  it runs out the job ends with exit code 124) and `nofile` (1 to 1048576: the limit of open files of the containers,
  `--ulimit nofile`). The server sets defaults and maximums (`runner.params.limits`); asking for more is an error.
  `nofile` is optional: unset, the containers keep the limit of the container engine, which on some hosts is about a
  billion, and some runtimes size their tables from it (the Erlang VM, for one, takes about 2 GiB just to start).
  If the server sets `runner.params.limits.nofile`, that is what a build gets when it asks for nothing and the most it may ask for.
- **`env`**: valid variable names; those starting with `DYMPLOY_` are reserved; values up to 4 KiB with no NUL. Layers,
  in order: `build.env`, `step.env`, then the `DYMPLOY_*` variables, which always win.

## artifact

- `paths`: **relative to the build directory**, no `..`, not starting with `/` or `-`. Each path is stored in the `tar.gz`
  **under its base name** at the root of the archive (`app/_build/rel/shop` → `shop/…`; `out/book.pdf` → `book.pdf`), so
  the layout is predictable (and a release is installed with `--strip-components=1`). Two paths with the same base name
  are an error.
  A path can be a **pattern**: `*`, `?` and `[…]` (Go's `path.Match`, applied to one segment at a time, so there is no
  `**`). Everything the pattern matches is stored, each match under its own base name: `pub/*.pdf` stores
  `pub/book_1.2.pdf` as `book_1.2.pdf`, and `site/*` stores the *contents* of `site` at the root of the archive (where the
  plain path `site` would store a directory named `site`). Matches are sorted; two that would be stored under the same name
  are an error. A pattern that matches nothing is **not** an error: the log says so, and if nothing else is packed the
  artifact is empty (a build that has nothing to publish, such as a commit that is not a release, ends well and a bucket
  target puts nothing). A path with no wildcard that does not exist still is an error.
- `exclude`: patterns (`path.Match` syntax). Without `/` they match the name of a file or directory at any depth
  (`*.log`); with `/` they match the path inside the archive (`shop/log/*`). An excluded directory is left out with
  everything below it.
- Packing rules: fixed order and normalized owners (the same tree gives the same archive), links only if relative and
  inside what is packed, special files refused, a limit on the uncompressed size (4 GiB by default).
- Result, in `<data_dir>/artifacts/<job>/`: `<name>.tar.gz` and **`artifact.json`** (name, file, `sha256`, size, entries,
  provider, owner, repository, commit, ref, job, date). Whatever deploys the archive reads it **through its record**,
  which checks size and sha256. Kept for `artifact_keep_days` (14 by default).
- Exit codes of the job: 2 `dymploy.yaml` missing or invalid (or it asks for more limits than the server allows); 3 the
  build worked but could not be packed; 124 time ran out; in a build step, the step's own code.

## deploy

Runs **on the target**, in order, as the user the target defines, with `sh -ec` and the environment passed through
`env(1)` (no `AcceptEnv` needed). dymploy first uploads the artifact to the target's `upload_dir` and **verifies its
sha256 on the target before running anything**; the upload is removed at the end.

- **`secrets`** (default `false`): the deployment needs the target's secrets (database URLs, keys, tokens). The
  definition says *that* it wants them, never *from where*: the source is configured on the server for the target
  (see "Secrets" below). dymploy fetches them **before** touching the target, uploads them next to the artifact
  (mode 0600, SHA-256 verified), gives the steps the path in `$DYMPLOY_SECRETS_FILE` and removes the file when the
  deployment ends. If the source fails, nothing is changed on the target.
- **`steps`** (at least one): `run`, `name` (unique), `env`. The first step that fails stops the deployment.
- **`check`**: the health check after the steps: `attempts` (1–120, default 5), `interval` (1s–5m, default 3s) and a
  `timeout` per attempt (1s–10m, default 10s). If no attempt succeeds the deployment fails.
- **`after`** (optional): runs only if everything went well. If it fails the job is marked failed, but the deployment is
  already done and is left alone.
- **`secrets_steps`** and **`secrets_undo`** (optional, ssh targets with `secrets: true`): the commands that
  `dymploy secrets <repository> --ref <branch>` runs to put **new secrets** in place **without building or delivering
  anything**: the release already on the target stays as it is. dymploy fetches the target's current secrets, uploads
  them (mode 0600, SHA-256 verified) and runs `secrets_steps` in order with the same variables as `steps` except the
  artifact ones, so `$DYMPLOY_SECRETS_FILE` is there; then `check` runs. Typically they install the file and restart the
  service. If a step or the check fails, `secrets_undo` runs in order (it is the definition's way to put back what it
  replaced: keep the previous file in the first step and restore it there); without it the log says nothing was undone.
  A definition without `secrets_steps` is refused (exit code 9). The steps are those of the commit you name: use the branch
  that is deployed. The job goes through the same queue and policy as a deployment.
- **`timeout`**: for the whole deployment (default 10m, at most 1h; it also bounds `dymploy secrets`).
- **Recovery is opt-in**: without `steps_undo`, a failed deployment leaves changes as they are. With it, the explicitly configured recovery commands run; dymploy does not infer how to restore an application.
- If a job is stopped in the middle of a deployment, the remote command receives TERM and then KILL. OpenSSH delivers the
  signal to the command's shell, not to its whole tree, so steps should be short and safe to repeat.

### Where it deploys: the target, or the application

A definition can say where it goes (`target: production`, or `targets: [a, b]`), or leave it out. An application defined in
Dymmer and accepted on the builder has its **destinations**, one for each place it is deployed in its environment (the
application of development goes to `web-dev`, the one of production to `web-prod`): a run for it that finds no target in
the file deploys to those destinations, one at a time in the order of the application, as if the file had said
`targets: [...]` (so `run_first` and `run_last` work the same). The same `dymploy.yaml`, on every branch, then serves every
environment, and merging development into production does not carry the target of one to the other.

- The destinations are the ones a person **accepted** for the application on the builder, and must exist in its
  configuration and allow the repository, as for any target: the file cannot widen what was accepted.
- If the file **does** name a target, it keeps it, and it must be one of the destinations of the application (otherwise the
  job fails before building).
- A run that is **not** for an application with destinations (a push that only the policy allows, `dymploy secrets`, or
  `dymploy try --deploy` without `--target`) fails before building with exit code 4 and says it: name a target in the file,
  or start it from an application. `dymploy validate` accepts such a file, because it cannot know which application will
  run it. `dymploy try --deploy --target web-dev` plays the application: the targets given are its destinations.
- A failed deployment retried reuses the destinations the first run had.

An older dymploy rejects a file that names no target: update the builder first. See `examples/app-destination.yaml`.

### What runs when

| Situation | What happens | Exit code |
|---|---|---|
| The target does not exist or the repository may not use it | The job fails **before building**. | 4 |
| The definition names no target and the run is not for an application with destinations | The job fails **before building**, saying so. | 4 |
| The definition names a target that the application did not accept | The job fails **before building**. | the error of the job |
| The build fails | The job fails; nothing is deployed. | the step's |
| A `deploy.steps` step fails | It stops; optional `steps_undo` runs. | 5 |
| A file cannot be put in the bucket of an `s3` target (or fails its read-back) | It stops there; the files already put stay. | 8 |
| `check` fails (attempts used up) | Optional `steps_undo` runs. | 6 |
| All went well, `after` fails | The job fails; the deployment stays; no recovery runs. | 7 |
| Only `finally` fails | The job fails; the deployment stays. | 10 |
| `deploy.timeout` runs out | The command stops; optional recovery runs if steps/check had started. | 124 |
| Target unreachable, damaged upload (sha256 differs), job stopped | An error of the runner (not of the file); a stopped job ends `aborted` with its reason. | — |

### Point of no return

A newer job of the same branch stops the one that is running, and `dymploy abort` does too, until the job reaches its point of
no return: the first step of `deploy.steps`, or the step marked `no_return: true` (one at most).

```yaml
deploy:
  target: production
  steps:
    - {name: fetch, run: "git fetch --all"}              # can be cut: it changes nothing that runs
    - {name: migrate, run: "./migrate", no_return: true} # from here on the job runs to the end
    - {name: restart, run: "systemctl restart app"}
```

Steps before the mark must be safe to cut at any moment. A stopped job does not run `steps_undo`, but it does run
`finally`, with `DYMPLOY_DEPLOY_STATUS=aborted`: clean up there what those steps leave behind. With several targets the first
one to reach the mark commits the whole job. A server older than this feature rejects a definition that has `no_return`.

### Recovery and finalization

These optional fields extend version 1 for **SSH deployments only**. Existing definitions keep their
behavior. Older dymploy binaries reject the new keys: upgrade the executor before adding them to a repository.
`dymploy secrets` keeps its separate `secrets_steps`/`secrets_undo` flow and does not run these new phases.

- `steps_undo`: a list with the same format as `steps`. Runs after a failing step or health check,
  including command/transport errors and deployment timeout. It stops on the first recovery failure.
  It does not run after an `after` failure, before deployment steps begin, or on an explicit cancellation.
  Cancellation may mean authorization was revoked; recovering or unlocking automatically would be unsafe.
- `finally: {steps: [...]}`: independent notification/cleanup commands, attempted after success, failure
  or cancellation once an SSH connection has been established, including upload failures. Each step is
  attempted even if an earlier finalization step fails, until its time budget expires. It runs before
  the uploaded artifact and secrets are cleaned up. No commands can run if connecting or fetching secrets
  failed; a broken connection, daemon crash, SIGKILL or power loss also prevents guaranteed delivery.
- Recovery and finalization each have a separate **two-minute total budget**, outside `deploy.timeout`.
  A deployment can therefore take up to four additional minutes to recover/finalize. A successful
  recovery preserves the original job failure; a failed finalization also preserves any original failure,
  or returns exit 10 if the deployment had otherwise succeeded.

Recovery/finalization receive these reserved variables (step `env` cannot override them):

| Variable | Values |
|---|---|
| `DYMPLOY_DEPLOY_STATUS` | `succeeded`, `failed`, `aborted` (outcome before finalization) |
| `DYMPLOY_FAILED_PHASE` | `upload`, `steps`, `check`, `after`, `run_last`, `deployment` (see below), or empty on success |
| `DYMPLOY_FAILED_TARGET` | Only in the undo of a target that had been deployed (see below): the target that did not get to the end |
| `DYMPLOY_EXIT_CODE` | Original exit code; transport errors/cancellation may have 0, so use status too |
| `DYMPLOY_UNDO_STATUS` | `not_run`, `skipped` (cancellation), `succeeded`, `failed`; available to finalization |

### A step for the first or the last target

With several `targets`, every step of `steps` and `after` runs on every target. A step can say, instead of `run`, that it is
for one of them only (a step has exactly one of the three keys):

| Key | Where it runs |
|---|---|
| `run` | on every target |
| `run_first` | only on the first target of `deploy.targets`, before the other steps of that list |
| `run_last` | only on the last target, after the other steps of that list |

They are valid in `deploy.steps` and `deploy.after` only, with `max_parallel` 1 (the default): the targets are changed one at a
time, so the first one is known and the last one comes when the others are done. In a list the `run_first` steps go first and the
`run_last` steps go last. With a single target it is both the first and the last one.

```yaml
deploy:
  targets: [api-1, api-2]
  steps:
    - {name: install, run: /opt/deploy/install-release}
  after:
    steps:
      - {name: migrations, run_last: cd /srv/api/current && npm run runMigration}
  steps_undo:
    - {run: /opt/deploy/restore-previous-release}
```

`migrations` runs once, on `api-2` (`$DYMPLOY_TARGET`, its connection, its secrets), when the code is already on both.

**A definition with a `run_last` is one deployment of all its targets.** If it does not get to the end (the `run_last` step fails,
or a target before the last one fails so the last is never reached), the targets already deployed are undone, last first, with
their `steps_undo`. This is an exception to what the rest of this page says, and it only applies to definitions that have a
`run_last`:

- The last target is undone too when its `run_last` step fails, and also when any of its `after` steps fails, so no target stays
  with the new version while the others went back.
- A target that finished is undone by connecting to it again and running `steps_undo`. Its artifact and its secrets file are no
  longer there (each target removes them when it finishes), so `DYMPLOY_ARTIFACT` and `DYMPLOY_SECRETS_FILE` are not set: a
  `steps_undo` that goes back to the previous release does not need them. `finally` does not run again, and the `after` steps
  of that target did run. The variables are `DYMPLOY_DEPLOY_STATUS=failed`, `DYMPLOY_FAILED_PHASE=deployment`,
  `DYMPLOY_FAILED_TARGET` and `DYMPLOY_UNDO_STATUS=not_run`. The result of such a target is `undone`, or `undo_failed`; a failing
  target does not stop the undo of the others.
- Without `steps_undo` nothing is undone, and the log says so.
- A job that is stopped undoes nothing, as everywhere else.

`steps_undo` cannot revert a database migration that was already applied: going back to the previous code with a migrated schema
may not be safe. Write the `run_last` step (and the code) so that the previous release still works with the new schema.

An older dymploy rejects the new keys, so upgrade the executor before using them in a repository.

Maintenance must be released only in `after` or **after restoring and checking health in `steps_undo`**.
Never release it in `finally`. dymploy does not know any maintenance API: the commands below are example
scripts provided by the application/operator, not built-in commands or a released `dym` API.

```yaml
deploy:
  target: production
  steps:
    - run: /opt/deploy/request-maintenance-and-wait
    - run: /opt/deploy/install-release
  check:
    run: /opt/deploy/check-health
  after:
    steps:
      - run: /opt/deploy/report-success-and-release-maintenance
  steps_undo:
    - run: /opt/deploy/restore-previous-release
    - run: /opt/deploy/check-health
    - run: /opt/deploy/report-recovery-and-release-maintenance
  finally:
    steps:
      - run: /opt/deploy/notify-result
```

Recovery scripts must be safe after partial execution, including failure of the first step. Persist a
per-run marker before changing the application; restore/unlock only if that run actually owns maintenance
and has a valid previous release. If rollback or its health check fails, later steps do not run and the
target remains in maintenance for manual intervention. Retries and callbacks should be idempotent.
A successful command is the script's contract, not an independent health guarantee from dymploy.

## Variables dymploy gives to the commands

`DYMPLOY_COMMIT`, `DYMPLOY_SHORT_COMMIT`, `DYMPLOY_OWNER`, `DYMPLOY_REPO`, `DYMPLOY_BRANCH` or `DYMPLOY_TAG`,
`DYMPLOY_JOB` in build and deploy; in the deploy also `DYMPLOY_TARGET`, `DYMPLOY_ARTIFACT` (path of the uploaded file, on
the target), `DYMPLOY_ARTIFACT_SHA256` and, with `deploy.secrets: true`, `DYMPLOY_SECRETS_FILE`. There are no templates inside the file: use the shell's expansion
(`"$DYMPLOY_ARTIFACT"`).

An application managed from Dymmer can also give **build params**, with any other name: variables of environment for the build and
for every phase of the deployment (`steps`, `check`, `after`, `steps_undo` and `finally`). They sit between the file and dymploy: the `build.env`
of the file is the lowest layer, then the params, then the `env` of the step, and the `DYMPLOY_*` variables always win. A name
that starts with `DYMPLOY_` cannot be a param. See "Dymmer control plane" in the README.

## Targets (the server's configuration; they can be split across `config.d/*.yaml`)

```yaml
targets:
  production:
    host: 10.0.0.20
    port: 22                      # optional
    user: deploy-shop             # one user per application keeps applications apart
    key_file: /etc/dymploy/targets/production-shop.key   # at most 0600, no passphrase, one key per target
    known_hosts: /etc/dymploy/targets/production.known_hosts   # required: no trust on first use
    upload_dir: dymploy-uploads   # optional; relative to the login directory, or absolute
    allow:                        # which repositories may deploy here (the same rules as `policy`)
      - {provider: github, owner: acme, repositories: [shop], branches: [main]}
```

### Buckets (`kind: s3`)

A target is a machine reached over SSH unless it says `kind: s3`: then it is a bucket of an S3 server (Garage, MinIO,
Amazon S3) and **no step runs anywhere**. The files of the artifact are put in the bucket, nothing else.

```yaml
targets:
  garage-books:
    kind: s3
    endpoint: http://10.0.0.5:3900          # the server, path-style requests; http or https
    bucket: books
    region: garage                          # what the server signs for; default us-east-1
    credentials_file: /etc/dymploy/targets/garage-books.env   # not readable by others; see below
    cache_control: public, max-age=300      # optional: the Cache-Control header every object is stored with
    allow:
      - {provider: github, owner: acme, repositories: [book], branches: [main]}
```

`credentials_file` has two lines, `S3_ACCESS_KEY_ID=…` and `S3_SECRET_ACCESS_KEY=…`: use a key that can write only in
that bucket. The fields of the other kind (`host`, `user`, `key_file`, `known_hosts`, `upload_dir`, `secrets`) are
errors on a bucket, and the other way round. The definition says only where inside the bucket:

```yaml
deploy:
  target: garage-books
  path: books/        # optional prefix; default the root of the bucket
```

A bucket takes `target`, `path` and `timeout`; `steps`, `check`, `after`, `steps_undo`, `finally`, `secrets` and `secrets_steps` are refused before building (exit
code 4), and so is `path` on a machine. What is put is every regular file of the artifact archive under the name it has
there (each of `artifact.paths` is stored under its base name, so `out/book.pdf` becomes `<path>book.pdf`, and a directory
keeps its tree); links and special files are skipped, and said in the log. Each file is sent with its content type and its
SHA-256 (kept with the object), and read back to check it, and with the target's `cache_control` if it has one. Pages
(`.html` and `.htm`) are put after everything else, so a page never goes up before the files it refers to, which makes
a bucket that serves a site safe to publish to. A file the bucket already has with the same SHA-256 (and the same
`cache_control`, when the target sets one) is left alone. **Nothing is ever deleted** in the bucket, and a failure stops at that file (exit code 8) and undoes nothing. The
file travels from the daemon, not from the build container, so the server of the bucket only has to be reachable from the
machine of dymploy.

### Secrets (machines only)

A target can say where its secrets come from. `secrets` is a command whose standard output is the content of the
file the steps receive; dymploy treats it as opaque bytes (up to 256 KiB of text), never logs it and never parses it.

```yaml
targets:
  production:
    # … host, user, key_file, known_hosts, allow …
    secrets:
      command: [/usr/local/bin/mytool, secrets, get, --app, shop, --format, dotenv]   # the program must be an absolute path
      env_file: /etc/dymploy/mytool.env    # optional: NAME=value lines for the command's environment (a credential), not readable by others
      timeout: 30s                         # default 30s, at most 5m
```

The command is run directly, with no shell, and a minimal environment (`PATH`, `HOME`, `LANG`, plus the variables of
`env_file`): nothing else of the daemon's environment reaches it. The mapping lives here and not in `dymploy.yaml` so
that a repository cannot name another application's secrets. A definition with `deploy.secrets: true` for a target
without this block fails before building. What the steps do with the file is theirs to decide (install it where the
service reads it, source it, …); it is removed from the upload directory when the deployment ends.

A repository that asks for a target that does not exist, or that exists but is not granted to it, fails **before**
building. A target whose files do not exist or cannot be used keeps the daemon from starting, and makes a `reload` be
refused as a whole. The connection is only accepted if the server presents the key in `known_hosts`.

## Build security

Steps run in containers **without privileges** (all capabilities dropped, `no-new-privileges`, no access to the container
engine's socket, no devices or ports, bounded processes and memory, no swap, nothing of the server mounted but the
repository, with `.git` read-only, and the caches), with the declared limits, with no secrets of the server in the
environment and with the network the file says. The Dockerfile is the repository's code, and as untrusted as the rest.

## Out of version 1, on purpose

Secrets in the file; inferred automatic rollback; publishing anywhere but an S3 bucket (no SFTP); build matrices,
conditionals and including other files; templates. Each would need a version change (`version: 2`) or a backwards
compatible extension.

## Multiple deployment destinations

`deploy.targets` is an ordered list of up to 32 **server-configured names**, mutually exclusive with
`deploy.target`. `max_parallel` defaults to 1 and accepts 1–32. This is an additive version-1 extension:
upgrade the executor before introducing these fields. Existing single-target manifests keep working.

```yaml
deploy:
  targets: [web-a, web-b]
  max_parallel: 1
  steps:
    - run: /opt/deploy/request-maintenance-and-wait
    - run: /opt/deploy/install-release
  check: {run: /opt/deploy/check-health}
  after:
    steps:
      - run: /opt/deploy/report-success-and-release-maintenance
  steps_undo:
    - run: /opt/deploy/restore-previous-release
    - run: /opt/deploy/check-health
    - run: /opt/deploy/report-recovery-and-release-maintenance
  finally:
    steps:
      - run: /opt/deploy/notify-result
```

Every destination is authorized **before building**. The build and packaging run once; each destination
receives the same size/SHA-256-verified artifact, its own secrets source and its own lifecycle. Commands
can use `DYMPLOY_TARGET` for destination-specific behavior; machines, credentials and permissions remain
in server configuration. Multiple-target log lines carry `[target-name]` prefixes. `dymploy job` and its
JSON/API `details.targets` show `running`, `succeeded`, `failed`, `aborted` or `skipped` per destination.

A failure, including a failed deployment with successful recovery, prevents new destinations from
starting. Destinations already running in parallel complete their own lifecycle. No already-successful
destination is rolled back because another failed. Use the default sequential strategy when updating
more than one destination at once would remove all healthy replicas.

`dymploy retry <job>` reuses the recorded artifact and original deployment definition for a failed
execution that reached deployment. It retries failed, aborted and skipped destinations, leaving successful
ones alone. It checks current destination permissions again and verifies artifact identity, size and hash;
it does not clone or start the build engine. Missing/expired artifacts produce an error, not a silent rebuild.
The new execution retains `retry_of`, receives its own artifact copy and fetches current secrets.
Runs without recorded deployment progress retain the existing full-job retry behavior. Retrying a fully
successful run also retains that full-job behavior. After a failed retry, retry that newest run to preserve
its latest per-destination results. Artifact retention still applies while a retry is waiting to start.

`dymploy secrets` also accepts multiple destinations, with the same concurrency limit and stop-on-failure
rules. It uses the existing, separate `secrets_steps` → `check` / `secrets_undo` lifecycle; it does not run
normal deployment `after`, `steps_undo` or `finally` phases.

## Cache compatibility and invalidation

An optional literal `key` defines compatibility for a named cache. Changing it starts an empty generation;
unchanged keys reuse the current generation. It is not tied automatically to the commit or lockfile.

```yaml
build:
  cache:
    - name: plt
      path: /cache/plt
      key: linux-amd64-otp29
```

The existing repository/branch isolation and age/size limits still apply. Definitions with only `name`
and `path` retain their old caches until explicitly invalidated. The administrative commands use the
owner-only control socket (no new public write endpoint):

```sh
dymploy cache list
dymploy cache list github/acme/app --json
dymploy cache invalidate github/acme/app --name plt
dymploy cache invalidate github/acme/app --all --scope @branch-main --json
```

Omitting `--scope` selects every scope of that repository. To narrow it, use the exact scope from `list`:
`repository`, `@branch-NAME`, `@tags` or `@other`. Invalidation requires exactly one of `--name`/`--all`.
Listing exposes name, scope, generation, compatibility key (current generation), measured bytes, last use,
active use and retirement. No other repository is invalidated.

Invalidation atomically replaces each selected cache's current-generation pointer under the same lock
used for build acquisition. It never renames or empties an active mount. Current builds keep their old
generation; later builds get an empty one. Retired generations are removed only when unused; the command
reports bytes reclaimed immediately. Ordinary age/size cleanup also collects unused retired generations.

Pointers and use markers survive restart. Leases are stored outside mounted cache content under
`@leases`, so a crash cannot make a still-running orphan container's cache look unused. A stale lease is
conservatively retained: after verifying/stopping the orphan containers, an administrator may remove the
corresponding stale lease files and let normal cleanup reclaim the retired generation. Do not remove a
lease merely because the daemon restarted. Metadata corruption fails closed instead of following arbitrary
paths. Cache scans do not traverse symlinks or user-created directories inside cached content.
