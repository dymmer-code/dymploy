Prepare a repository for dymploy
================================

This guide takes a repository from "nothing" to its first deployment through dymploy, managed from [Dymmer](https://dymmer.com). It is written for the version of dymploy you are reading it for: each release carries its own guide.

The full reference of the file is [dymploy.yaml: format reference](https://github.com/dymmer-code/dymploy/blob/main/docs/dymploy-yaml.md). Here you will find what to do, in order, and what each message means.

## How it works
{: #how}

1. You push to the branch of the app (or press **Deploy** in Dymmer).
2. dymploy, which runs on your own machine, clones the repository and reads its `dymploy.yaml`.
3. It builds in Docker, packs the result in an **artifact** and delivers it to the **target** the file names.
4. Dymmer shows the builds, their logs and the result of each target.

Three things live in three different places, and a deployment works only when the three agree:

| Where | What it holds |
|---|---|
| **The repository** (`dymploy.yaml`) | How to build, what to pack, what to run on the target. No secrets, no machines. |
| **The server running dymploy** (its configuration) | The targets: machine, user, key, and which repositories may use each one. |
| **Dymmer** (the app of the project) | Which repository and branch, which destinations, the build params, whether it deploys on push. |

## Prepare the repository
{: #repository}

1. Create `dymploy.yaml` in the root of the repository (`version: 1` is required) — or multiple manifests under `dymploy.d/*.yaml` for monorepos.
2. Try it on your machine, before pushing anything: see [Try it before you push](#try).
3. Commit it to the branch the app deploys.

The file is untrusted input: unknown keys are errors, and nothing may leave the repository. Check it at any time:

```bash
dymploy validate
```

Pick the example that is closest to your project and adjust it.

### Monorepos (`dymploy.d/*.yaml`)
{: #monorepo}

If a repository holds several independent deliverables (for example a web app under `web/` and a static blog under `blog/`), place one manifest per pipeline in `dymploy.d/*.yaml` and filter when each runs with `on`:

```yaml
version: 1

on:
  branches: [main]
  paths: ["blog/**"]

build:
  image: {from: "erlang:29"}
  steps:
    - run: echo "build blog"

artifact:
  paths: ["site/*"]

deploy:
  target: garage-kividex
  path: blog/
```

### An Elixir release
{: #elixir}

Built with Docker, deployed as a release that replaces the previous one, with a health check. The previous release is kept next to it.

```yaml
version: 1

build:
  image:
    dockerfile: docker/Dockerfile.build   # erlang + elixir; lives in this repository
  env:
    MIX_ENV: prod
  cache:
    - {name: hex, path: /cache/hex}
    - {name: mix, path: /cache/mix}
  limits: {cpus: 2, memory: 2g, timeout: 20m, nofile: 65536}
  steps:
    - name: dependencies
      run: mix deps.get --only prod
    - name: release
      run: |
        mix compile
        mix release --overwrite

artifact:
  name: shop
  paths: [_build/prod/rel/shop]

deploy:
  target: production
  steps:
    - name: keep the previous release
      run: |
        rm -rf /srv/apps/shop.previous
        mv /srv/apps/shop /srv/apps/shop.previous
    - name: install
      run: |
        mkdir -p /srv/apps/shop
        tar -xzf "$DYMPLOY_ARTIFACT" -C /srv/apps/shop --strip-components=1
    - name: restart
      run: sudo systemctl restart shop
  check:
    run: curl -fsS http://127.0.0.1:4022/healthz
    attempts: 10
    interval: 3s
  steps_undo:
    - run: |
        rm -rf /srv/apps/shop
        mv /srv/apps/shop.previous /srv/apps/shop
        sudo systemctl restart shop
```

Things to keep in mind:

- Packages (compilers, git) are installed **in the Dockerfile**, not in the steps: the steps run without privileges.
- Caches go outside `/work`, in paths such as `/cache/...`.
- `nofile` matters for the Erlang VM: without it, some hosts give the container a limit so high that the VM takes gigabytes just to start.
- `steps_undo` is **optional and opt-in**: without it, a failed deployment leaves things as they are.

### A static site (Node, Vite)
{: #static}

Built with Node and copied to the web server. `VITE_API_URL` is a [build param](#params): you set it in Dymmer, not in the file.

```yaml
version: 1

build:
  image: {from: "node:22-bookworm"}
  cache:
    - {name: npm, path: /cache/npm}
  env:
    npm_config_cache: /cache/npm
  steps:
    - name: install
      run: npm ci
    - name: build
      run: npm run build

artifact:
  paths: [dist]

deploy:
  target: web
  steps:
    - name: publish
      run: |
        mkdir -p /srv/sites/example.org
        tar -xzf "$DYMPLOY_ARTIFACT" -C /srv/sites/example.org --strip-components=1
```

Any variable the build needs and that is **not** a secret (the address of the API, a feature switch) goes in the build params of the app.

Other kinds of project (a bucket instead of a server, a container, a job that only runs the tests) have an example in the [`examples/` folder of the repository](https://github.com/dymmer-code/dymploy/tree/main/examples).

## The name of the target
{: #targets}

The usual way is to **leave the target out** of `dymploy.yaml`: under `deploy:` there is no `target`, only what to do. The app in Dymmer says where it goes (its **destination**), so the same file serves every environment: the app of development deploys to the destination of development, the app of production to the one of production, and merging one branch into the other does not carry the target of one to the other.

```yaml
deploy:
  steps:
    - name: publish
      run: tar -xzf "$DYMPLOY_ARTIFACT" -C /srv/site --strip-components=1
```

If you prefer the file to say it, `deploy.target` is only a **name** (`target: production`), and it must be one of the destinations of the app. Either way, the name of the destination must exist in two places besides the file:

1. in the configuration of the server running dymploy (the machine, the user and the key it stands for), with an `allow` rule that lists your repository and branch;
2. in the **destination** of the app in Dymmer (the "dymploy" block of the app), which is also the name the person accepts on the server.

If one of them says something different, the job fails before building anything, or the app stays [pending acceptance](#accept). A run that is not for an app with destinations (a push that only the policy allows, or [`dymploy try --deploy`](#try) without `--target`) and whose file names no target fails before building, saying so. This is on purpose: whoever can push to the repository can change the commands, but cannot send them to a machine the server did not grant. An older dymploy rejects a file without a target: update the server first.

## Build params and secrets
{: #params}

|  | Build params | Secrets |
|---|---|---|
| For | Values that are not secret: `VITE_API_URL`, a switch | Database URLs, keys, tokens |
| Set in | The app in Dymmer (a name and a default) | The source of secrets of the **target**, on the server |
| Seen by | Anyone who can see the app | Only the target |
| In the build | As environment variables | Never; only in the deployment, in `$DYMPLOY_SECRETS_FILE`, if the file says `secrets: true` |

About params:

- A name is a variable name (letters, digits and `_`, not starting with a digit). Names that start with `DYMPLOY_` are reserved.
- When you press **Deploy**, Dymmer asks for the value of each param, with its default. A push (webhook) uses the defaults.
- **The names are part of what the server accepts** ([acceptance](#accept)): adding or renaming one asks again. Changing a default does not.
- The history keeps the names that a run was given, never the values.

## Which branch deploys, and how
{: #refs}

- The app deploys **the branch you set in it**. A push to another branch does nothing; the **Deploy** button deploys that branch too.
- A push deploys it by webhook. If you want the app to run **only when someone starts it**, tick **Only deploy when I start it** in the dymploy block: pushes are then ignored (the answer to GitHub is still a success, and nothing is queued).
- Pressing **Deploy** shows a window with the build params, and queues the run. You can stop it while it is queued or running.

## Several servers
{: #servers}

List the targets and deploy them one at a time:

```yaml
deploy:
  targets: [api-1, api-2]
  max_parallel: 1
  steps:
    - {name: install, run: /opt/deploy/install-release}
  check: {run: /opt/deploy/check-health}
  after:
    steps:
      - {name: migrations, run_last: /opt/deploy/run-migrations}
  steps_undo:
    - run: /opt/deploy/restore-previous-release
    - run: /opt/deploy/check-health
```

- Every step runs on every target. `run_first` runs only on the first target, and `run_last` only on the last one, when the new code is already on all of them. They are valid in `steps` and `after`, with `max_parallel: 1`.
- **A definition with a `run_last` is one deployment of all its targets.** If it does not get to the end, the targets already deployed go back with `steps_undo`, last first. Their artifact and secrets are gone by then, so a `steps_undo` that goes back to the previous release must not need them.
- Without `steps_undo`, nothing is undone.
- `steps_undo` cannot revert a database migration that already ran: write the migration so that the previous release still works with the new schema.

Dymmer shows the result of each target next to the build.

## Try it before you push
{: #try}

Without a webhook, a clone or the daemon, in the directory of the repository:

```bash
dymploy try
```

It builds in a throw-away copy, with the same runner as the daemon, and shows the log as it happens. It needs Docker.

- With params: `dymploy try --params-file params.env`, a file of `NAME=VALUE` lines.
- Also deliver the artifact: `dymploy try --deploy --config /etc/dymploy/config.yaml`. The `allow` rules of the target apply, with the repository given by `--name` and the branch by `--ref`.

## Accept the app on the server
{: #accept}

A new app **does nothing until someone accepts it on the machine running dymploy**. Dymmer cannot do it for you, on purpose: it is what stops anyone with access to Dymmer from deploying to your servers.

When the app is waiting, its builds page shows the exact command, ready to copy:

```bash
dymploy apps accept APP_ID --repository github/acme/shop --branch main --environment prod --target production
```

Run it on the server. It lists what the app asks for (repository, branch, environment, destinations) and asks you about each one; the flags above state what you expect, and it refuses if anything differs.

The app asks again when **what it can do changes**: repository, branch, environment, destinations or the **names** of the build params. Defaults and values do not.

## What each message means
{: #states}

| You see | What it means | What to do |
|---|---|---|
| **Pending acceptance** | The app is not accepted on the server, or it changed since. | Run the command shown on the builds page. |
| **Disconnected** | Dymmer cannot reach dymploy. | Check that the service is running and has network access to Dymmer. |
| **The build parameters are not valid.** | A name is reserved, repeated or not allowed, or a value is too long. | Fix the params of the app. |
| **Access denied** | Your user cannot deploy this app. | Ask the owner of the project. |
| **Request timed out** | dymploy did not answer in time. | Try again; if it keeps happening, look at the server. |
| Revision changed (shown as pending) | The configuration changed while you were accepting. | Accept again. |

The result of each target:

| State | Meaning |
|---|---|
| **Succeeded** | The target was deployed. |
| **Failed** | Its steps or its check failed. |
| **Skipped** | Not reached: an earlier target failed. |
| **Aborted** | Someone stopped the job. |
| **Undone** | It was deployed, the deployment as a whole failed and `steps_undo` put it back. |
| **Undo failed** | `steps_undo` failed too: this target may be half done, look at the log. |

If the build fails before deploying, the log shows the step that failed. The exit code tells where: 2 the file is missing or invalid, 4 the target does not exist or the repository may not use it, 5 a deployment step failed, 6 the health check failed. The [reference](https://github.com/dymmer-code/dymploy/blob/main/docs/dymploy-yaml.md) has the whole table.
