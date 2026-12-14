# knock-exporter

Prometheus exporter for [Knock](https://knock.app). It receives Knock's
outbound webhooks and exposes what they report as counters on `/metrics`
(Prometheus text format, or OpenMetrics when the scraper asks for it).

Knock has no metrics endpoint to scrape. Its metrics exports push to Datadog
and New Relic. Outbound webhooks are the one event feed available to everyone,
so this exporter is a webhook receiver.

## Run

Prerequisites: Go 1.26+ (or Docker), and a URL Knock can reach.

1. In the Knock dashboard, go to **Platform > Webhooks** and create a webhook
   pointing at `https://<your-host>/webhook`. Select the `message.*` and
   `workflow_recipient_run.*` events. Copy the signing secret from the
   webhook's Overview tab. Webhooks are per environment, so repeat this in
   each environment you want metrics for.

2. Start the exporter:

   ```bash
   export KNOCK_WEBHOOK_SECRETS='development=<secret>,production=<secret>'
   go run .
   ```

   or

   ```bash
   docker build -t knock-exporter .
   docker run -p 8080:8080 -p 9464:9464 \
     -e KNOCK_WEBHOOK_SECRETS='development=<secret>,production=<secret>' knock-exporter
   ```

3. Scrape it:

   ```yaml
   scrape_configs:
     - job_name: knock
       static_configs:
         - targets: ['knock-exporter:9464']
   ```

## Configuration

| Environment variable | Flag | Default | |
|---|---|---|---|
| `KNOCK_WEBHOOK_SECRETS` | | | `name=secret` pairs, comma separated. The name becomes the `environment` label. |
| `KNOCK_WEBHOOK_SECRET` | | | A single secret, as an alternative to the above. |
| `KNOCK_ENVIRONMENT` | | `default` | `environment` label for `KNOCK_WEBHOOK_SECRET`. |
| `WEBHOOK_LISTEN_ADDRESS` | `-webhook.listen-address` | `:8080` | Where Knock posts. |
| `WEBHOOK_PATH` | `-webhook.path` | `/webhook` | |
| `METRICS_LISTEN_ADDRESS` | `-metrics.listen-address` | `:9464` | Where Prometheus scrapes. |
| `KNOCK_SIGNATURE_TOLERANCE` | `-signature-tolerance` | `5m` | Allowed gap between a signature's timestamp and the local clock. |
| `KNOCK_INCLUDE_TENANT` | `-include-tenant` | `false` | Adds a `tenant` label. |

Secrets are read from the environment only, so they never show up in a process
listing.

The webhook and metrics endpoints listen on separate ports because the first
must be reachable from the internet and the second should not be. Set both
addresses to the same value to serve them from one port. Both ports answer
`GET /healthz`.

## Metrics

| Metric | Labels |
|---|---|
| `knock_message_events_total` | `environment`, `event`, `source_type`, `workflow`, `channel`, `channel_type`, `provider`, `failure_reason` |
| `knock_workflow_recipient_run_events_total` | `environment`, `event`, `workflow` |
| `knock_webhook_events_total` | `environment`, `type` |
| `knock_webhook_last_event_timestamp_seconds` | `environment` |
| `knock_webhook_requests_total` | `result` |

- `event` is the Knock event type without its prefix: `sent`, `delivered`,
  `delivery_attempted`, `undelivered`, `bounced`, `read`, `link_clicked` and so
  on for messages; `started`, `completed`, `error` for workflow runs.
- `failure_reason` is set for `undelivered` only (`fatal_error` or
  `retries_exhausted`). Bounce reasons are left out because they are provider
  free text.
- `knock_webhook_events_total` counts every event type you subscribe to,
  including the ones without a dedicated metric (commits, branches, resources).
- `result` is one of `accepted`, `invalid_signature`, `stale_signature`,
  `invalid_payload`.

Example queries:

```promql
# delivery failures per workflow
sum by (workflow) (rate(knock_message_events_total{event=~"undelivered|bounced"}[15m]))

# share of sent messages that were delivered, per channel
sum by (channel) (rate(knock_message_events_total{event="delivered"}[1h]))
  / sum by (channel) (rate(knock_message_events_total{event="sent"}[1h]))

# the webhook has gone quiet
time() - knock_webhook_last_event_timestamp_seconds > 86400
```

## Things to know

- **Counters live in memory.** They restart at zero with the process, which
  `rate()` and `increase()` handle. Run one replica: with several, each sees a
  share of the events, so aggregate with `sum without (instance)`.
- **Events during downtime are mostly recovered.** Knock retries a failed
  delivery a few times over a few hours. An outage longer than that loses
  events.
- **A retry can count twice.** Knock retries on timeout, and the exporter does
  not deduplicate.
- **Tenant is off by default.** Tenants are often one per customer, which
  makes one series per customer per label combination.

## Development

```bash
go test ./...
```

## Releases

Pushing a `v*` tag builds the image and pushes it to
`zot.pedanticorderliness.com/knock-exporter` as that tag and as `latest`:

```bash
git tag v0.1.0
git push origin v0.1.0
```

The workflow needs the `ZOT_REG_USER` and `ZOT_REG_PASS` repository secrets.
Pull requests and pushes to `main` run the tests and build the image without
pushing it.
