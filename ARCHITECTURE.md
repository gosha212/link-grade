# Link Grade architecture

## Implementation plan

1. Pin the Compose images and speed-test engines, and verify their Linux ARM64 and AMD64 artifacts.
2. Implement YAML validation and render the probe modules, scrape jobs and connectivity rules from that configuration.
3. Implement the Go speed runner and host interface counter reader, then provision the Prometheus datasource and five Grafana dashboards.
4. Exercise the stack against local fixtures, verify the dashboards' queries and check that data survives container recreation.
5. Use the Raspberry Pi checklist in [README.md](README.md) to validate the physical LAN route, sensors and sustained load during deployment.

## Components and data flow

```mermaid
flowchart LR
    yaml["config/linkgrade.yaml"] --> init["Go configure job"]
    yaml --> app["Go speed collector and host network counters"]
    init --> generated["Generated scrape jobs, probe modules and rules"]
    init --> password["Grafana bootstrap password volume"]
    generated --> prom["Prometheus"]
    generated --> blackbox["Blackbox Exporter"]
    prom -->|scrape and request probes| blackbox
    blackbox --> targets["LAN gateway and configured network targets"]
    prom -->|scrape| app
    prom -->|scrape| node["Node Exporter"]
    node --> host["Linux procfs, sysfs and filesystems"]
    app -->|read interface counters| host
    app -->|run and parse| speed["Ookla CLI, LibreSpeed CLI or mock"]
    prom --> data["Prometheus data volume"]
    grafana["Grafana"] -->|query| prom
    password --> grafana
    grafana --> users["Grafana data volume"]
```

Compose starts the one-shot configure job before the collector, Prometheus and Blackbox Exporter. The job validates the shared YAML and writes each generated file atomically to the `generated` volume. The Go service and the one-shot Ookla setup job read the same operator configuration. The collector waits for setup to finish. Disabled network features generate no corresponding scrape jobs. Disabling the host feature skips Node Exporter scrapes and host network collection. Existing exporter processes remain available on the internal Compose network. Grafana provisions the five dashboards under the Link Grade folder.

The configure container has no network access. It resolves an automatic gateway from the host PID 1 routing table, where Linux stores the default route for the host network namespace. It excludes conventional Docker bridge interfaces, skips known VM kernels and reports discovery failures in its logs. Use an explicit gateway address for setups with several routing tables, tunnels or a custom bridge configuration. The speed service reads host interface counters from the same host namespace via procfs. Node Exporter supplies CPU, memory, disk, uptime and sensors using the host procfs, sysfs and filesystem mounts.

## Probe and availability semantics

Prometheus scrapes Blackbox Exporter at the configured interval for each target and passes its module and address. Each probe has a stable `instance` label from the configured target name, plus `target`, `probe_type` and `role` labels. Grafana discovers targets from those labels. An HTTPS probe verifies TLS and requires a 2xx status, with a 2 MB response-body read limit. The DNS probe sends the configured question over UDP and requires a NOERROR response. ICMP loss counts failed single echo requests over the selected interval. ICMP latency graphs use successful round-trip measurements.

The recording rules combine `probe_success` and the corresponding `up` to keep monitored-service errors separate from collection errors. Any successful tagged public probe is evidence of internet reachability. If every configured public probe returns failure and there are at least two independent destinations, the internet status is offline. A failed scrape can prevent an outage decision. The availability denominator contains measured online and offline states. Prometheus downtime leaves gaps in the timeline.

## Speed collector

The provider interface accepts a Go context and returns normalized throughput, server identity and optional measurements. Ookla reports bandwidth in bytes per second, latency in milliseconds and loss as a percentage. LibreSpeed reports bandwidth in decimal Mbps and latency in milliseconds. Link Grade normalizes to decimal bits per second, seconds, bytes and fractional loss. Optional values are pointers so an observed zero differs from an absent metric. Ookla populates the server ID and address, along with idle latency and jitter, separate loaded measurements for both directions, and packet loss where reported. The collector disables LibreSpeed telemetry and uses its non-ICMP pre-transfer latency phase.

Ookla is the default speed provider. When the operator opts in, the Compose setup job fetches the pinned archive on startup, verifies the checksum, and installs the executable in the `ookla-bin` volume. Subsequent starts reuse that version. The collector mounts the volume read-only and runs the executable as a subprocess. It also recognizes `/config/ookla/speedtest` for existing deployments. Without opt-in or a usable binary, the collector reports the speed provider as unavailable and skips speed tests. LibreSpeed ships in the collector image for deployments that explicitly select it. The collector gives the CLI a private writable temporary directory and exposes the configured provider's readiness through Prometheus.

Periodic and manual triggers share one runner. It reserves the execution slot before starting a test, passes a deadline into the provider and cancels active commands at shutdown. A scheduled tick during an active test is skipped. Test failures update attempts and outcomes while preserving the last successful observation in the running collector.

Prometheus scrapes current gauges for the latest result, attempt timestamps, freshness, counters and provider/server identity. Timestamped result series store one sample per observed result at its completion time so Grafana can compute quantiles and payload sums without re-counting the last result on every scrape. The last result and counters live in memory and reset with the Go process. Prometheus retains successfully scraped observations, and Grafana can use that history after a restart. A result can be missed if it is superseded before a successful scrape, such as repeated immediate mock runs or a collector restart during an extended scrape outage. The default five-second collector scrape interval is shorter than a normal LibreSpeed run.

## Versions and platform verification

| Dependency | Version |
| --- | --- |
| Go Docker builder | `golang:1.26.4-alpine3.23` |
| Go YAML | `go.yaml.in/yaml/v2 v2.4.2` |
| Runtime image | `alpine:3.23.2` |
| Ookla Speedtest CLI | `1.2.0`, private Docker volume |
| LibreSpeed CLI | `v1.0.15` |
| Prometheus | `prom/prometheus:v3.12.0` |
| Blackbox Exporter | `prom/blackbox-exporter:v0.30.0` |
| Node Exporter | `prom/node-exporter:v1.13.1` |
| Grafana | `grafana/grafana:12.4.3` |

The Docker image manifests include Linux ARM64 and AMD64. The Dockerfile cross-compiles the Go service and checks the SHA-256 of the LibreSpeed release archive for the target architecture. The local Compose test runs on Linux ARM64 under Docker Desktop. The official Ookla binaries can be checked independently of the stack with a network-disabled version check. Native Raspberry Pi routing, sensors and sustained performance require validation on hardware. [Ookla CLI downloads](https://www.speedtest.net/apps/cli) · [LibreSpeed CLI release assets](https://github.com/librespeed/speedtest-cli/releases/expanded_assets/v1.0.15)
