# Link Grade

Link Grade monitors the quality and availability of an internet connection from a single Linux host. It runs in Docker Compose on Linux ARM64 and AMD64, with Prometheus for history and Grafana for visualization.

## Start

Install Docker Engine with the Compose v2 plugin on the host. For a Pi 4, use a 64-bit Raspberry Pi OS or another 64-bit Linux distribution. Check architecture with `uname -m` (`aarch64` on a 64-bit Pi or `x86_64` on AMD64).

```sh
git clone <repository-url>
cd link-grade
docker compose up -d --build
docker compose ps
```

The stack starts network monitoring and provisions Grafana. The default speed provider is Ookla. Its setup runs automatically at startup after you opt in below.

Open [Grafana on localhost](http://localhost:3000). Sign in as `admin` with the randomly generated bootstrap password.

```sh
docker compose exec -T grafana cat /run/linkgrade/admin-password
```

Change the password in Grafana after the first login. The bootstrap file stays available for the initial setup. Grafana stores password changes in its data volume.

For a Pi or another remote host, forward the loopback port and open the same URL on your workstation.

```sh
ssh -N -L 3000:127.0.0.1:3000 <user>@<monitoring-host>
```

Grafana is the only published service. A deployment can override `LINKGRADE_PORT` and `LINKGRADE_BIND_ADDRESS` in a local `.env`. For shared access, keep the bind address on loopback behind an authenticated TLS reverse proxy, or restrict the chosen bind address at the host firewall.

## Configure measurements

Edit [config/linkgrade.yaml](config/linkgrade.yaml). Omitted fields inherit the documented defaults. An explicit `targets: []` removes the default public targets. A local `.env` setting such as `LINKGRADE_CONFIG_DIR=./local-config` lets you keep site configuration and custom server lists separately from Git updates. The directory must contain `linkgrade.yaml` and be readable by the containers.

| Setting | Default or accepted values |
| --- | --- |
| `isp.expected_download_mbps`, `isp.expected_upload_mbps` | Enter your advertised decimal Mbps. A value of `0` suppresses the corresponding baseline. |
| `features` | `gateway`, `network`, `host`, and `speed` are enabled. `network` controls custom and public targets. `gateway` controls the built-in LAN router target independently. |
| `gateway.address` | `auto` uses the native Linux host's lowest-metric IPv4 default gateway. An explicit router IP supports multi-WAN, VPNs, IPv6 or Docker Desktop development. Set `features.gateway: false` to skip it. |
| `measurements.icmp` | Interval 2 seconds, timeout 1 second. Applies to the gateway and all ICMP targets. |
| `measurements.dns`, `.http`, `.tcp` | Interval 30 seconds, timeout 5 seconds. `.http` also controls HTTPS. |
| `measurements.host` | Interval 15 seconds, timeout 5 seconds. |
| `speed` | `provider: ookla` waits for opt-in and a usable CLI. The checked-in YAML runs every 10 minutes and at startup with a 2-minute timeout. Omit the interval and startup setting to use a 60-minute interval with the first test after one interval. `librespeed` and `mock` are explicit alternatives. |
| `speed.ookla.accept_terms` | Defaults to `false`. Set local opt-in with the script below. The setting in `.env` takes precedence over YAML. |
| `speed.server_id` | `0` auto-selects a server. Set a positive ID from the selected provider for repeatable measurements. |
| `speed.server_list_url`, `speed.server_list_file` | Optional LibreSpeed-only settings. Choose one list source. Put local lists in the configuration directory and use a container path such as `/config/servers.json`. |
| `storage.retention`, `storage.max_size` | 30 days and 4 GiB of Prometheus retention. Use a positive integer with `h`, `d`, `w` or `y` for time and `MB`, `GB` or `TB` for size. |
| `logging` | Go service log level `debug`, `info`, `warn` or `error` and format `json` or `text`. The monitoring services use structured JSON logs. |
| `LINKGRADE_LOG_MAX_SIZE`, `LINKGRADE_LOG_MAX_FILES` | Optional `.env` settings for local Docker log rotation across services. Defaults are `10m` and `3`. |

Set each timeout below its corresponding interval. Duration values use Go duration syntax such as `1500ms`, `30s` or `1h`, except for the Prometheus retention setting above.

Each target has a unique `name` and an `address`. Supply a hostname or IP for ICMP, a full URL for HTTP(S), and a `host:port` pair for TCP. DNS endpoints accept a default port of 53, use UDP, and require a `query_name`. `query_type` defaults to `A`. Bracket an IPv6 address when including a port. Use an IPv6-capable Docker network for IPv6 egress.

```yaml
targets:
  - {name: cloudflare, type: icmp, address: 1.1.1.1, internet: true}
  - {name: dns-home, type: dns, address: "192.168.1.53:53", query_name: example.com., query_type: A}
  - {name: router-ui, type: http, address: "http://192.168.1.1/"}
  - {name: github, type: https, address: "https://github.com/", internet: true}
  - {name: nas-ssh, type: tcp, address: "nas.home.arpa:22"}
```

Mark independent public destinations with `internet: true` to include them in the internet connectivity rollup. The defaults use Cloudflare, Google and Quad9 ICMP plus Google and GitHub HTTPS. Cloudflare, Google and Quad9 DNS also have individual availability and performance measurements. HTTPS probes verify certificates and expect a successful HTTP response. ICMP uses the least-privilege Linux ping socket.

Validate edited settings, then recreate the services to apply the rendered configuration.

```sh
docker compose run --rm --no-deps configure validate
docker compose up -d --build --force-recreate
```

### Speed tests

With the shipped configuration, speed testing waits until Ookla is enabled. Network and host monitoring and Grafana remain available while speed tests are paused. A setup failure also pauses new speed measurements. LibreSpeed runs only when explicitly selected. An existing `provider: auto` setting is treated as `ookla`.

Ookla licenses the CLI for personal, non-commercial use on a single personal computer. Keep `accept_terms: false` in shared configuration. The script shows the terms and asks you to type `yes` before recording opt-in in your ignored `.env`. [CLI license](https://www.speedtest.net/about/eula) · [Terms](https://www.speedtest.net/about/terms) · [Privacy policy](https://www.speedtest.net/about/privacy)

```sh
sh scripts/install-ookla.sh --accept-terms
docker compose up -d --build
```

The script sets `LINKGRADE_OOKLA_ACCEPT_TERMS=true` in `.env` and preserves your other settings. Set it to `false` to opt out and run Compose again to apply the change. An unset variable leaves the setting from YAML in effect. On the first startup with opt-in configured, Compose fetches the pinned Ookla binary, verifies its checksum, and stores it in a persistent Docker volume.

Existing deployments with an executable at `ookla/speedtest` inside their configuration directory can continue to use it. If both paths exist, the Docker volume takes precedence.

Trigger a test manually and follow its logs as needed.

```sh
docker compose exec -T linkgrade linkgrade trigger
docker compose logs -f linkgrade
```

The CLI sends `POST /api/speedtest` to the collector from inside its container. The API returns `202` for an accepted test, `409` during an active test and `503` when speed tests are unavailable or the collector is stopping. Grafana also shows provider readiness.

Ookla reports idle latency and jitter, separate download- and upload-loaded latency and jitter, and packet loss when the server supports it. LibreSpeed uses a pre-transfer latency phase and has result telemetry disabled. Set a stable nearby server to reduce server-to-server variation. Use the mock provider for deterministic, network-free speed tests.

Hourly full tests can consume substantial data. For example, a 100 Mbps download and 20 Mbps upload sustained for 15 seconds per direction would use about 225 MB of payload per test, or about 162 GB over 30 days of hourly tests. Dashboard traffic sums cover successful tests that reported payload and exclude transport overhead and traffic from incomplete tests.

### Dashboards and interpreting the data

- **Connection Overview** shows internet reachability, known-state availability, the ISP plan, speed freshness and external ICMP loss/latency.
- **Speed & Bandwidth** shows successful tests, throughput percentiles per server, performance by UTC hour, failures and speed-test payload traffic.
- **Latency & Stability** compares gateway and external ICMP probes, shows latency percentiles and distribution, annotates speed tests and compares idle and loaded latency and jitter. It also shows speed-test packet loss where supported.
- **Connectivity & Services** covers explicitly configured DNS, HTTP, HTTPS and TCP endpoints, including TLS handshake timing and certificate expiry.
- **Monitoring System Health** shows host resources, collectors, scrape failures, storage and measurement freshness.

Internet status is **Online** when at least one selected public probe succeeds. **Offline** requires measured failures from every configured public probe and at least two independent probe hosts. **Scrape failed** indicates an incomplete observation with a failed scrape. **No data** covers missing observations and insufficient evidence. Availability uses known states. ICMP loss is the fraction of unsuccessful collected one-echo probes, so it includes hosts that filter or deprioritize ICMP. It is specific to the sampled endpoints. A provider's last successful result stays visible through failures. The freshness display helps identify older results. Grafana shows optional measurements only when the host or provider supplies them.

## Raspberry Pi setup and storage

- Use wired Ethernet, a reliable power supply and a 64-bit OS. Install Docker Engine and the Compose plugin for your distribution. [Docker Engine on Debian](https://docs.docker.com/engine/install/debian/)
- Prefer an SSD for Docker's data directory and its named volumes. With the default 4 GiB Prometheus cap, reserve at least 8 GiB of free storage for the database, WAL, compaction headroom, Grafana, logs and upgrades. Measure actual usage on your target count before raising retention. Prometheus discards older blocks as it reaches retention limits and can transiently use additional disk space. [Prometheus local storage and retention](https://prometheus.io/docs/prometheus/latest/storage/)
- Use `ip -4 route show default` on the Pi and compare its gateway to `docker compose logs configure`. If the selected route is a VPN or an alternate uplink, set the physical LAN router address in the YAML and recreate services. Verify the gateway responds to ICMP, the real uplink appears in host network throughput and temperatures populate on your Pi.
- Check sustained CPU, thermals, throughput and disk I/O during a manual speed test. Compare to a known-good wired client using the same server to identify Pi hardware or network bottlenecks.

### Update and retain history

```sh
git pull
docker compose up -d --build
```

Keep the same Compose project name. The `prometheus-data` volume keeps time-series data, `grafana-data` keeps Grafana metadata and credentials, `grafana-bootstrap` keeps the initial password, and `ookla-bin` keeps the local Ookla executable. Regular stops and recreations preserve them. `docker compose down -v` deletes the volumes and their contents. Back up the data volumes consistently with services stopped when you need to restore or migrate.

### Troubleshooting

| Symptom | Check |
| --- | --- |
| Configure job exits with an error | Read `docker compose logs configure` and run the YAML validation command. |
| Gateway data is missing | Check the configure logs and the native host route, then use an explicit address if discovery is unavailable. Docker Desktop and WSL use a Linux VM, so their host metrics represent that VM and automatic gateway detection is suppressed. |
| ICMP probes fail | Check the target answers echo requests. Verify that the Linux kernel and Docker daemon accept the per-container `net.ipv4.ping_group_range` setting. |
| Speed data is missing | Run a manual test, inspect `docker compose logs linkgrade`, and confirm the server list and selected server are reachable. For Ookla setup errors, check `docker compose logs ookla-setup`. |
| Grafana shows a datasource or scrape error | Check `docker compose ps`, then logs for Prometheus and the relevant exporter. Use `docker compose exec -T prometheus promtool check config /generated/prometheus.yaml` to validate generated configuration. |
| Grafana is unreachable from another machine | Use the SSH tunnel above or verify your chosen bind address and port. |
| High disk usage | Review host disk utilization and Prometheus block and WAL metrics. Lower the retention or size setting and leave capacity for compaction and new samples. |

## Development checks

```sh
go test -race ./...
go vet ./...
python3 scripts/generate-dashboards.py --check
docker compose config --quiet
python3 tests/compose-smoke.py
```

The smoke test needs Docker, Python 3.10+ and OpenSSL. It uses an isolated Compose project, local ICMP, DNS, HTTP, HTTPS, TCP and LibreSpeed fixtures, and a stand-in executable that emits Ookla JSON. It validates PromQL, provisioning, metrics, failure classification and retention across container recreation. It cleans up its own test containers and volumes. Image pulls and builds require access to the pinned registries and dependencies.

See [ARCHITECTURE.md](ARCHITECTURE.md) for metric semantics and [ROADMAP.md](ROADMAP.md) for planned work.
