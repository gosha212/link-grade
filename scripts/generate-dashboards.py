#!/usr/bin/env python3
"""Render the five provisioned dashboards using only the Python standard library."""
import argparse
import json
from pathlib import Path

DESTINATION = Path(__file__).resolve().parents[1] / "deploy/grafana/dashboards"
SOURCE = {"type": "prometheus", "uid": "linkgrade-prometheus"}
DASHBOARDS = [
    ("connection", "Connection Overview"),
    ("speed", "Speed & Bandwidth"),
    ("latency", "Latency & Stability"),
    ("services", "Connectivity & Services"),
    ("health", "Monitoring System Health"),
]
STATUS = {
    "-2": {"text": "No data", "color": "gray"},
    "-1": {"text": "Scrape failed", "color": "orange"},
    "0": {"text": "Offline", "color": "red"},
    "1": {"text": "Online", "color": "green"},
}


def query(expr, legend="", *, instant=False, as_table=False):
    return {
        "expr": expr, "legendFormat": legend, "datasource": SOURCE,
        "range": not instant, "instant": instant, "editorMode": "code",
        "format": "table" if as_table else "time_series",
    }


def panel(title, kind, unit, description, *targets, width=12, height=8):
    defaults = {"unit": unit, "noValue": "No data", "color": {"mode": "palette-classic"}}
    options = {}
    if kind == "stat":
        options = {
            "reduceOptions": {"calcs": ["lastNotNull"], "fields": "", "values": False},
            "graphMode": "none", "textMode": "auto", "colorMode": "value", "wideLayout": True,
        }
    elif kind == "timeseries":
        defaults["custom"] = {"lineWidth": 2, "spanNulls": False, "drawStyle": "line"}
        options = {
            "legend": {"displayMode": "list", "placement": "bottom", "showLegend": True},
            "tooltip": {"mode": "multi", "sort": "desc"},
        }
    elif kind == "state-timeline":
        options = {"mergeValues": True, "rowHeight": 0.8, "showValue": "auto"}
    return {
        "title": title, "type": kind, "description": description, "datasource": SOURCE,
        "gridPos": {"w": width, "h": height}, "options": options,
        "fieldConfig": {"defaults": defaults, "overrides": []},
        "targets": [dict(target, refId=chr(65 + i)) for i, target in enumerate(targets)],
    }


def stat(title, unit, desc, *targets, width=6):
    return panel(title, "stat", unit, desc, *targets, width=width, height=4)


def series(title, unit, desc, *targets, width=12):
    return panel(title, "timeseries", unit, desc, *targets, width=width)


def show_samples(model):
    model["fieldConfig"]["overrides"].append({
        "matcher": {"id": "byFrameRefID", "options": "A"},
        "properties": [{"id": "custom.lineWidth", "value": 0}, {"id": "custom.showPoints", "value": "always"}],
    })
    return model


def status(panel_model, mapping=STATUS):
    defaults = panel_model["fieldConfig"]["defaults"]
    defaults["mappings"] = [{"type": "value", "options": mapping}]
    defaults["color"] = {"mode": "thresholds"}
    defaults["thresholds"] = {"mode": "absolute", "steps": [
        {"value": None, "color": "gray"}, {"value": -1, "color": "orange"},
        {"value": 0, "color": "red"}, {"value": 1, "color": "green"},
    ]}
    return panel_model


def table_columns(model, *, hide=None, rename=None, sort=None):
    model["transformations"] = [{"id": "organize", "options": {
        "excludeByName": {name: True for name in (hide or [])},
        "renameByName": rename or {},
    }}]
    if sort:
        model["options"]["sortBy"] = [{"displayName": sort, "desc": sort == "Time"}]
    return model


def variable(name, label, metric, key):
    expression = f"label_values({metric}, {key})"
    return {
        "name": name, "label": label, "type": "query", "datasource": SOURCE,
        "definition": expression, "query": {"query": expression, "refId": "VariableQuery"},
        "refresh": 2, "sort": 1, "multi": True, "includeAll": True, "allValue": ".*",
        "current": {"selected": True, "text": "All", "value": "$__all"},
    }


def dashboard(key, description, panels, variables=(), *, annotations=(), period="now-24h"):
    x, y, row_h = 0, 0, 0
    for i, model in enumerate(panels, 1):
        grid = model["gridPos"]
        if x + grid["w"] > 24:
            x, y, row_h = 0, y + row_h, 0
        grid.update(x=x, y=y)
        x += grid["w"]
        row_h = max(row_h, grid["h"])
        model["id"] = i
    return {
        "uid": f"linkgrade-{key}", "title": dict(DASHBOARDS)[key], "tags": ["linkgrade"],
        "description": description, "schemaVersion": 41, "version": 1, "editable": False,
        "timezone": "browser", "time": {"from": period, "to": "now"}, "refresh": "15s",
        "links": [
            {"title": title, "type": "link", "url": f"/d/linkgrade-{other}", "keepTime": True}
            for other, title in DASHBOARDS if other != key
        ],
        "annotations": {"list": list(annotations)}, "templating": {"list": list(variables)}, "panels": panels,
    }


EXPECTED = "linkgrade_isp_expected_bits_per_second"
SAMPLE = "linkgrade_speed_sample_bits_per_second"
EVENT = "linkgrade_speed_attempt_event"
LATEST_SPEED_TEST = "max_over_time(linkgrade_speed_sample_timestamp_seconds[$__range]) and on(provider) linkgrade_speed_ready"
FRESHNESS = f"time() - max({LATEST_SPEED_TEST})"
RTT = "probe_icmp_duration_seconds"
AVAILABLE = "linkgrade:internet_available"
INTERNET_STATUS = "linkgrade:internet_status"
FRESH_STATUS = f"{INTERNET_STATUS} and (time() - timestamp({INTERNET_STATUS}) < 6)"
OK = "linkgrade:probe_success"
MEASURED_SPEED = "linkgrade_speed_bits_per_second"
PROVIDER = 'provider=~"${provider:regex}"'
SERVER = 'server=~"${server:regex}"'
TARGET = 'instance=~"${target:regex}"'
DEVICE = 'device=~"${device:regex}",device!~"lo|docker.*|veth.*|br-.*"'
SERVICE = 'probe_type=~"dns|http|https|tcp"'


def selector(metric, *matchers):
    return metric + "{" + ",".join(matchers) + "}"


def loss(*matchers):
    samples = selector("probe_success", 'probe_type="icmp"', *matchers)
    return f"1 - avg_over_time({samples}[$__rate_interval])"


def measured_rtt(*matchers):
    samples = selector(RTT, 'phase="rtt"', *matchers)
    return f"{samples} and on(job,instance) ({OK} == 1)"


def connection():
    speed_stats = []
    for direction in ("download", "upload"):
        match = f'direction="{direction}"'
        speed_stats.append(stat(
            direction.capitalize(), "bps",
            "Most recent successful test for the configured provider. After a restart, history for that provider within the selected range is used.",
            query(f'{selector(MEASURED_SPEED, match)} or on(direction) (last_over_time({selector(SAMPLE, match)}[$__range]) and on(provider,server,server_url,server_id,server_address) topk(1, {LATEST_SPEED_TEST}))',
                  "Measured · {{provider}}", instant=True),
        ))
    return dashboard("connection", "Connectivity and recent ISP performance at a glance.", [
        status(stat("Internet status", "none", "Any successful internet probe is online. Offline requires failures from all configured internet probes, with at least two independent hosts. Collector errors are shown separately.",
                    query(FRESH_STATUS, instant=True))),
        stat("Internet availability", "percentunit", "Share of known connection observations that were online. Failed scrapes and missing data are excluded.",
             query(f"avg_over_time({AVAILABLE}[$__range])", instant=True)),
        *speed_stats,
        status(panel("Connection timeline", "state-timeline", "none", "Recorded connection state. Gaps can occur while Prometheus is stopped.",
                     query(FRESH_STATUS, "Internet"), width=24, height=5)),
        show_samples(series("Throughput vs ISP plan", "bps", "Each point is a historical speed test labeled with its provider. Reference lines represent the configured ISP plan.",
                            query(f"{SAMPLE}[$__range]", "{{direction}} · {{provider}} · {{server}}", instant=True),
                            query(EXPECTED, "{{direction}} plan"), width=16)),
        stat("Latest successful speed test age", "s", "Age since the configured provider's last successful test in view. The collector uses the interval plus timeout as the freshness limit.",
             query(FRESHNESS, "Age", instant=True),
             query("linkgrade_speed_freshness_limit_seconds", "Freshness limit", instant=True), width=8),
        series("External ICMP round-trip time", "s", "Round-trip time for successful public ICMP probes.",
               query(measured_rtt('role="internet"'), "{{instance}}")),
        series("External ICMP packet loss", "percentunit", "Failed one-packet probes as a fraction of collected results. Missing scrapes are excluded.",
               query(loss('role="internet"'), "{{instance}}")),
    ])


def speed():
    rates = selector(SAMPLE, PROVIDER, SERVER)
    hourly = panel("Mean throughput by hour (UTC)", "barchart", "bps",
                   "Mean of successful tests for the selected providers and servers, grouped by UTC completion hour.",
                   *[query(f"sum by(hour) (sum_over_time({match}[$__range])) / sum by(hour) (count_over_time({match}[$__range]))",
                           instant=True, as_table=True)
                     for match in (selector("linkgrade_speed_hourly_sample_bits_per_second", PROVIDER, SERVER, f'direction="{direction}"')
                                   for direction in ("download", "upload"))],
                   width=16)
    hourly["options"]["xField"] = "hour"
    table_columns(hourly, hide=["Time", "Time 1", "Time 2"], rename={"Value #A": "Download", "Value #B": "Upload"})
    hourly["transformations"].insert(0, {"id": "joinByField", "options": {"byField": "hour", "mode": "outerTabular"}})
    summaries = []
    for direction in ("download", "upload"):
        match = selector(SAMPLE, PROVIDER, SERVER, f'direction="{direction}"') + "[$__range]"
        summaries.append(panel(direction.capitalize() + " statistics", "stat", "bps",
                               "Selected-range statistics across individual successful results, per server.",
                               query(f"min_over_time({match})", "{{server}} min", instant=True),
                               query(f"quantile_over_time(0.5, {match})", "{{server}} median", instant=True),
                               query(f"quantile_over_time(0.95, {match})", "{{server}} p95", instant=True),
                               query(f"quantile_over_time(0.99, {match})", "{{server}} p99", instant=True),
                               query(f"max_over_time({match})", "{{server}} max", instant=True), height=6))
    history = table_columns(
        panel("Speed test history", "table", "bps",
              "Successful tests by completion time, direction, provider and server.",
              query(f"{rates}[$__range]", instant=True, as_table=True), width=24, height=10),
        hide=["__name__", "instance", "job"],
        rename={"Value": "Throughput", "Value #A": "Throughput", "provider": "Provider", "server": "Server",
                "server_id": "Server ID", "server_address": "Server address", "server_url": "Server URL",
                "direction": "Direction"}, sort="Time")
    traffic = selector("linkgrade_speed_sample_payload_bytes", PROVIDER, SERVER)
    failures = selector(EVENT, PROVIDER, 'outcome!="success"')
    return dashboard("speed", "Speed test throughput, execution outcomes and reported payload traffic.", [
        show_samples(series("Download and upload history", "bps", "Points are successful test results. Reference lines show your configured ISP rates.",
                            query(f"{rates}[$__range]", "{{direction}} · {{server}}", instant=True),
                            query(EXPECTED, "{{direction}} plan"), width=24)),
        *summaries,
        hourly,
        panel("Speed test payload", "stat", "bytes", "Sum of engine-reported payload in successful tests for the period. Failed tests and protocol overhead are uncounted.",
              query(f"sum by(direction) (sum_over_time({traffic}[$__range]))", "{{direction}}", instant=True),
              width=8),
        series("Failed speed tests", "short", "Observed errors, timeouts and cancellations in each display interval.",
               query(f"count_over_time({failures}[$__interval])", "{{provider}} · {{outcome}}")),
        series("Speed test payload over time", "bytes", "Download and upload payload reported by successful tests.",
               query(f"sum by(direction) (sum_over_time({traffic}[$__interval]))", "{{direction}}")),
        history,
    ], [
        variable("provider", "Provider", "linkgrade_speed_attempts_total", "provider"),
        variable("server", "Server", SAMPLE, "server"),
    ])


def latency():
    measured = measured_rtt(TARGET)
    speed_annotation = {
        "name": "Speed tests", "datasource": SOURCE, "enable": True, "hide": False,
        "iconColor": "#9980ff", "titleFormat": "Speed test completed", "tagKeys": "provider",
        "target": {
            "expr": f'count_over_time({EVENT}{{outcome="success"}}[$__interval]) > 0',
            "interval": "5s", "range": True, "instant": False, "refId": "A",
        },
    }
    return dashboard("latency", "Round-trip latency, loss and speed test context.", [
        series("ICMP round-trip time", "s", "Successful echo reply round-trip time by target.",
               query(measured, "{{instance}}")),
        series("Gateway vs public ICMP", "s", "Compare the LAN router with external reachability targets.",
               query(measured_rtt(TARGET, 'role=~"gateway|internet"'), "{{role}} · {{instance}}")),
        series("Probe packet loss", "percentunit", "Fraction of collected ICMP probes that failed in the rolling interval. Each probe sends one echo request.",
               query(loss(TARGET), "{{instance}}")),
        series("Latency percentiles", "s", "Rolling p50, p95 and p99 across successful samples only.",
               *[query(f"quantile_over_time({p}, ({measured})[$__rate_interval:2s])", "{{instance}} " + f"p{p * 100:.0f}")
                 for p in (0.5, 0.95, 0.99)]),
        panel("Latency distribution", "histogram", "s", "Distribution of successful echo round-trip time observations in the selected range.",
              query(measured, "{{instance}}")),
        series("Speed test jitter", "s", "Idle jitter and jitter during each transfer phase, as reported by the speed test provider.",
               query("linkgrade_speed_idle_jitter_seconds", "{{provider}} idle"),
               query("linkgrade_speed_loaded_jitter_seconds", "{{provider}} {{direction}} load")),
        series("Speed test latency", "s", "Compare idle latency with the interquartile mean measured during download and upload.",
               query("linkgrade_speed_idle_latency_seconds", "{{provider}} idle"),
               query("linkgrade_speed_loaded_latency_seconds", "{{provider}} {{direction}} load")),
        series("Speed test packet loss", "percentunit", "Packet loss reported by the speed test server when supported. Separate from ICMP probe loss.",
               query("linkgrade_speed_packet_loss_ratio", "{{provider}}")),
    ], [variable("target", "ICMP target", 'up{probe_type="icmp"}', "instance")], annotations=[speed_annotation], period="now-6h")


def services():
    services = selector("linkgrade:service_status", SERVICE, TARGET)
    current = table_columns(
        status(panel("Current reachability", "table", "none", "A scrape failure is different from a measured probe failure.",
                     query(services, instant=True, as_table=True), width=10, height=7),
               {**STATUS, "0": {"text": "Probe failed", "color": "red"}, "1": {"text": "Available", "color": "green"}}),
        hide=["Time", "__name__", "job", "role", "target"],
        rename={"instance": "Service", "probe_type": "Type", "Value": "Status", "Value #A": "Status"}, sort="Service")
    success = selector("probe_success", SERVICE, TARGET)
    dns = selector("probe_dns_duration_seconds", 'phase="request"', TARGET)
    http = selector("probe_duration_seconds", 'probe_type=~"http|https"', TARGET)
    code = selector("probe_http_status_code", TARGET)
    tls = selector("probe_http_duration_seconds", 'phase="tls"', TARGET)
    tcp = selector("probe_duration_seconds", 'probe_type="tcp"', TARGET)
    return dashboard("services", "Availability and response performance for configured DNS, HTTP, HTTPS and TCP endpoints.", [
        current,
        status(panel("Availability timeline", "state-timeline", "none", "Service availability, failures and scrape errors over time.",
                     query(services, "{{instance}}"), width=14, height=7)),
        series("Historical availability", "percentunit", "Share of observed probes that succeeded in a rolling window. Missing scrapes are excluded.",
               query(f"avg_over_time({success}[$__rate_interval])", "{{instance}}")),
        series("DNS request time", "s", "Time taken by successful DNS queries.",
               query(f"{dns} and on(job,instance) ({OK} == 1)", "{{instance}}")),
        series("HTTP and HTTPS response time", "s", "Total probe duration when a response was received, including unsuccessful HTTP statuses.",
               query(f"{http} and on(job,instance) ({code} > 0)", "{{instance}}")),
        series("TLS handshake time", "s", "Measured HTTPS TLS phases; plain HTTP and missing TLS timing are omitted.",
               query(f"{tls} > 0", "{{instance}}")),
        series("HTTP response codes", "short", "HTTP status observed by the exporter. A connection without a response has no status.",
               query(f"{code} > 0", "{{instance}}")),
        stat("TLS certificate expires in", "s", "Time remaining for the earliest presented certificate in the TLS chain.",
             query(f'{selector("probe_ssl_earliest_cert_expiry", TARGET)} - time()', "{{instance}}", instant=True), width=12),
        series("TCP connection time", "s", "Total measured duration of successful TCP reachability probes, including lookup when applicable.",
               query(f"{tcp} and on(job,instance) ({OK} == 1)", "{{instance}}"), width=24),
    ], [variable("target", "Service", f"up{{{SERVICE}}}", "instance")])


def health():
    collectors = 'up{job=~"prometheus|linkgrade|blackbox|node|host-network"}'
    return dashboard("health", "Host resource use and observability pipeline health.", [
        status(panel("Collector status", "state-timeline", "none",
                     "Prometheus scrape health by collector. Disabled host monitoring removes the Node Exporter and host network scrapes.",
                     query(collectors, "{{job}}"), width=16, height=5)),
        stat("System uptime", "s", "Time since the Linux host booted.",
             query("time() - node_boot_time_seconds", "Host uptime", instant=True), width=8),
        series("CPU and memory utilization", "percentunit", "Non-idle CPU and memory in use.",
               query('1 - avg by(instance) (rate(node_cpu_seconds_total{mode="idle"}[$__rate_interval]))', "CPU"),
               query("1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes", "RAM")),
        series("Disk utilization", "percentunit", "Used storage on host filesystems with nonzero capacity.",
               query('(1 - node_filesystem_avail_bytes / node_filesystem_size_bytes) and (node_filesystem_size_bytes > 0)', "{{mountpoint}}")),
        series("Host temperatures", "celsius", "Thermal zones and hardware sensors reported by the host.",
               query("node_thermal_zone_temp", "{{type}} · {{zone}}"),
               query("node_hwmon_temp_celsius", "{{chip}} · {{sensor}}")),
        series("Host network throughput", "bps", "Traffic per Linux host interface, excluding loopback and Docker bridges.",
               query(f"8 * rate({selector('linkgrade_host_network_receive_bytes_total', DEVICE)}[$__rate_interval])", "{{device}} RX"),
               query(f"8 * rate({selector('linkgrade_host_network_transmit_bytes_total', DEVICE)}[$__rate_interval])", "{{device}} TX")),
        series("Prometheus storage", "bytes", "On-disk blocks, WAL and head chunks, when reported by this Prometheus version.",
               query("prometheus_tsdb_storage_blocks_bytes", "Blocks"),
               query("prometheus_tsdb_wal_storage_size_bytes", "Write-ahead log"),
               query("prometheus_tsdb_head_chunks_storage_size_bytes", "Head chunks")),
        series("Failed scrapes", "short", "Number of currently failed scrapes by collector or probe protocol.",
               query('count by(job) (up{probe_type=""} == 0)', "{{job}}"),
               query('count by(probe_type) (up{probe_type!=""} == 0)', "{{probe_type}} probes")),
        series("Measurement freshness", "s", "Age of the latest observed result. A failed target probe still produces a result.",
               query(f"time() - timestamp(probe_success) and on(job,instance) ({OK} >= 0)", "{{instance}}"),
               query("time() - linkgrade_speed_last_success_timestamp_seconds", "{{provider}} successful speed test")),
        status(stat("Host network metrics", "none", "Whether the collector could read Linux host interface counters.",
                    query("linkgrade_host_network_up", "Host interface counters", instant=True), width=12)),
        status(stat("Speed test provider", "none", "Provider readiness. For Ookla, check the local binary and opt-in in the configuration.",
                    query("linkgrade_speed_ready", "{{provider}}", instant=True), width=12),
               {"0": {"text": "Unavailable", "color": "orange"}, "1": {"text": "Ready", "color": "green"}}),
    ], [variable("device", "Interface", "linkgrade_host_network_receive_bytes_total", "device")])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="fail if generated files are out of date")
    args = parser.parse_args()
    for build in (connection, speed, latency, services, health):
        model = build()
        path = DESTINATION / (model["uid"].removeprefix("linkgrade-") + ".json")
        content = json.dumps(model, indent=2, ensure_ascii=False) + "\n"
        if args.check:
            if not path.exists() or path.read_text() != content:
                parser.error(f"{path} is out of date")
        else:
            path.write_text(content)
