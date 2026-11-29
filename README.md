# terraform-provider-kiroku

OpenTofu provider for kiroku, hanabi-labs' self-hosted error tracking. It manages projects, DSN
keys, cron monitors, HTTP uptime checks and alert rules. The reference docs are in [`docs/`](docs/) and on the
OpenTofu registry.

## Install

The provider is not on a registry. Each release is a signed GitHub release; install it into a
filesystem mirror and point OpenTofu at it with a CLI config (stein-infra's
`scripts/kiroku-provider-mirror.sh` does this, verifying `SHA256SUMS` against the signing key).
The address stays `victorstein/kiroku`, so configuration is the same either way:

```hcl
terraform {
  required_providers {
    kiroku = {
      source = "victorstein/kiroku"
    }
  }
}

provider "kiroku" {}
```

`url` falls back to `KIROKU_URL`, then `https://kiroku.hanabi-labs.com`. `token` falls back to
`KIROKU_TOKEN`.

## Auth

Use a `plan` key for `tofu plan` and an `apply` key for `tofu apply`. Mint them in the kiroku-api
container:

```bash
bun run admin token:create --service plan
bun run admin token:create --service apply
```

The provider makes no request while it is configured, and it checks the token only when a request
is made. So a plan with `-refresh=false` needs no token.

A plan with `-refresh=false` still reads every object named in an `import` block, and every data
source. So for a plan with either, the plan token must be valid.

## What destroy does

- `kiroku_project`: the project is **archived**, not purged. Its data stays and ingest stops.
  Changing `slug` creates a new project and archives the old one.
- `kiroku_alert_rule` with a default key (such as `issue_new`): the rule is **disabled**, not
  removed, and it is not put back on its defaults. A custom rule is deleted.
- `kiroku_project_key`: the key is deleted, and its DSN stops working.
- `kiroku_monitor`: the monitor is deleted, and its open incidents are resolved.
- `kiroku_uptime_check`: the check is deleted, and its open incidents are resolved.

## Uptime checks

`kiroku_uptime_check` holds only the check's configuration. Its probe state (`status`, the last
and recent results, the open incident) changes on every probe, so it stays out of the state and a
refresh never shows a diff. Read it in kiroku instead.

A cron monitor and an uptime check share the project's slugs, so one can't take the other's.

## The `kiroku_project` data source

The data source calls the kiroku API at plan time, unlike the resources' refresh, which you can
skip. A plan that reads it always needs a token and a reachable kiroku.

## Import

| Resource              | Import id                    |
| --------------------- | ---------------------------- |
| `kiroku_project`      | `<id>`                       |
| `kiroku_project_key`  | `<project_id>/<public_key>`  |
| `kiroku_monitor`      | `<project_id>/<slug>`        |
| `kiroku_uptime_check` | `<project_id>/<slug>`        |
| `kiroku_alert_rule`   | `<project_id>/<key>`         |

## Development

The unit tests run every resource against an in-memory fake of the kiroku API. They need a
terraform-compatible binary, so they use OpenTofu:

```bash
TF_ACC_TERRAFORM_PATH=$(which tofu) TF_ACC_PROVIDER_NAMESPACE=victorstein \
  TF_ACC_PROVIDER_HOST=registry.opentofu.org go test -count=1 ./...
```

The acceptance tests run the same flows against a real local kiroku. Add `TF_ACC=1` to the same
command, with `KIROKU_URL` and an `apply` key in `KIROKU_TOKEN`. Set a `plan` key in
`KIROKU_PLAN_TOKEN` to also check that a plan key can plan but not apply.

Regenerate the docs after changing a schema description or an example:

```bash
go generate ./...
```

CI fails when `docs/` is out of date.

## Releases

release-please cuts each release, then dispatches `release-publish.yml`. That workflow runs
GoReleaser on the tag, which signs `SHA256SUMS` with GPG and appends the zips, the checksums, the
signature and the manifest to the release.
