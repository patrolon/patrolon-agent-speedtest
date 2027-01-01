# Patrolon Agent for Speedtest Tracker

The [Patrolon](https://github.com/patrolon) agent for Speedtest Tracker. It
reads the results from the Speedtest Tracker API, with `GET` requests only, and
reports the connection speed to Patrolon Core. It runs no speed test itself and
uses no bandwidth.

## What Speedtest Tracker needs

Create an API token in Speedtest Tracker that may only read results.

## Run

Create a pairing code with `patrolon-core pair --agent`, put the token in a file
that user 64750 can read, then:

```sh
docker run -d --name patrolon-agent-speedtest --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  -v patrolon-speedtest-data:/var/lib/patrolon \
  -v /srv/patrolon/speedtest-token:/run/secrets/speedtest-token:ro \
  -e PATROLON_CORE_URL=https://patrolon.example.com \
  -e PATROLON_PAIRING_CODE=XXXXXXXX \
  -e SPEEDTEST_URL=https://speedtest.example.com \
  -e SPEEDTEST_TOKEN_FILE=/run/secrets/speedtest-token \
  ghcr.io/patrolon/patrolon-agent-speedtest:0.0.1
```

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `SPEEDTEST_URL` | required | `http(s)://host[:port][/path]`, the part before `/api` |
| `SPEEDTEST_TOKEN_FILE`, `SPEEDTEST_TOKEN` | required | API token; the file wins |
| `SPEEDTEST_POLL_INTERVAL` | `15m` | 1m to 24h |
| `SPEEDTEST_MIN_DOWNLOAD_MBPS` | none | Slower than this is degraded |
| `SPEEDTEST_MIN_UPLOAD_MBPS` | none | Slower than this is degraded |
| `SPEEDTEST_MAX_PING_MS` | none | A higher ping is degraded |
| `SPEEDTEST_STALE_AFTER` | learned | Age of the newest result that is too old |
| `PATROLON_CORE_URL` | required | Patrolon Core |
| `PATROLON_PAIRING_CODE` | none | Needed once |
| `PATROLON_ALLOW_HTTP` | `false` | Allow plain HTTP to a Core on another machine |
| `PATROLON_HOST_NAME` | host of `SPEEDTEST_URL` | Name shown in Patrolon |
| `PATROLON_DATA_DIR` | `/var/lib/patrolon` | Agent key, buffer, last inventory |
| `PATROLON_BUFFER_MAX_BYTES` | `33554432` | Offline buffer |
| `PATROLON_LOG_LEVEL`, `PATROLON_LOG_FORMAT` | `info`, `json` | Logging |

## Security

* TLS certificates are always verified. For a private CA, mount it and set
  `SSL_CERT_FILE`.
* Redirects are not followed and answers are size limited.
* The token is sent only to the host of `SPEEDTEST_URL` and is never logged or
  sent to Core.
* External and internal IP addresses, MAC addresses, interface names, server
  hosts and addresses and result links are not read and not sent.

## What is reported

* A `Speedtest` resource with the speeds, latency, jitter, packet loss, ISP and
  server of the newest successful test, and the time of the newest test.
* One metric sample for every successful test, dated with the test. On the first
  start the results of the newest page of the API are sent too.
* The resource is down when the newest test failed. It is degraded when the
  newest result is too old, or when the test is below a threshold or Speedtest
  Tracker marks it as unhealthy. In that order.
* Without `SPEEDTEST_STALE_AFTER` a result is too old after twice the median
  interval between the recent results plus one hour, at least two hours, and
  after 25 hours when there is only one result.
* Running and skipped tests are ignored.
* While the API cannot be read, the system is down and the last known resource
  is kept.

## Development

`make fake` serves a made up Speedtest Tracker on `127.0.0.1:8098`. Point the
agent at it, for example with a `.env` file and `make dev`:

```sh
SPEEDTEST_URL=http://127.0.0.1:8098
SPEEDTEST_TOKEN=fake-token
SPEEDTEST_POLL_INTERVAL=1m
PATROLON_CORE_URL=http://127.0.0.1:8080
PATROLON_PAIRING_CODE=XXXXXXXX
PATROLON_DATA_DIR=.data
PATROLON_HOST_NAME=speedtest-demo
```

Tests: `go test -race ./...`

## License

[GNU Affero General Public License v3.0 or later](LICENSE).

Copyright (C) 2026 Orkun KARAKUŞ

## 🏷️ Releasing

Merge a pull request. When it changes what is shipped (`feat`, `fix`, `perf`,
`refactor`, `revert` or a dependency update), CI releases the next patch version
of the image and tags it.
