#!/usr/bin/env python3
"""Start an isolated Compose project and exercise it with local test endpoints."""
import base64
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

ROOT = Path(__file__).resolve().parents[1]


def run(args, **kwargs):
    return subprocess.run(args, cwd=ROOT, check=True, text=True, **kwargs)


def wait_for(description, predicate, timeout=45):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return
        time.sleep(1)
    raise AssertionError(f"Timed out waiting for {description}")


def assert_close(actual, expected, label):
    if actual != [expected]:
        raise AssertionError(f"{label}: expected {[expected]}, got {actual}")


def main(temp):
    temp = Path(temp)
    tls = temp / "tls"
    tls.mkdir(mode=0o755)
    run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-days", "2", "-nodes",
         "-keyout", str(tls / "key.pem"), "-out", str(tls / "cert.pem"),
         "-subj", "/CN=fixture", "-addext", "subjectAltName=DNS:fixture"],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    tls.chmod(0o755)
    (tls / "cert.pem").chmod(0o644)
    config_dir = temp / "config"
    shutil.copytree(ROOT / "tests/config", config_dir)
    env = dict(os.environ, LINKGRADE_CONFIG_DIR=str(config_dir), LINKGRADE_PORT="0",
               LINKGRADE_BIND_ADDRESS="127.0.0.1", LINKGRADE_SMOKE_TLS_DIR=str(tls),
               LINKGRADE_SMOKE_UID=str(os.getuid()), LINKGRADE_SMOKE_GID=str(os.getgid()))
    project = "linkgrade-smoke-" + secrets.token_hex(4)
    stack = ["docker", "compose", "-p", project, "-f", "compose.yaml", "-f", "tests/compose.yaml"]

    def compose(*args, capture=False):
        return run([*stack, *args], env=env, capture_output=capture).stdout

    def prom(endpoint, **params):
        url = "http://127.0.0.1:9090/api/v1/" + endpoint
        if params:
            url += "?" + urllib.parse.urlencode(params)
        result = json.loads(compose("exec", "-T", "prometheus", "wget", "-qO-", url, capture=True))
        assert result["status"] == "success", result
        return result["data"]

    def values(expr):
        return [float(item["value"][1]) for item in prom("query", query=expr)["result"]]

    def configure_speed(settings):
        path = config_dir / "linkgrade.yaml"
        before, _, rest = path.read_text().partition("\nspeed:\n")
        _, _, after = rest.partition("\nstorage:\n")
        path.write_text(before + "\nspeed:\n" + settings + "\nstorage:\n" + after)
        compose("up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "45", "linkgrade")

    def rejected_trigger(message):
        try:
            compose("exec", "-T", "linkgrade", "linkgrade", "trigger", capture=True)
        except subprocess.CalledProcessError as err:
            assert message in err.stderr, err.stderr
        else:
            raise AssertionError(f"speed test was accepted, expected {message}")

    def grafana_api(path, method="GET", data=None):
        port = compose("port", "grafana", "3000", capture=True).strip().split(":")[-1]
        req = urllib.request.Request(f"http://127.0.0.1:{port}{path}", method=method,
                                     headers={"Authorization": f"Basic {credentials}",
                                              "Content-Type": "application/json"},
                                     data=None if data is None else json.dumps(data).encode())
        with urllib.request.urlopen(req, timeout=10) as response:
            return json.load(response)

    try:
        compose("up", "-d", "--build", "--wait", "--wait-timeout", "150")
        compose("exec", "-T", "prometheus", "promtool", "check", "config", "/generated/prometheus.yaml")
        compose("exec", "-T", "blackbox", "blackbox_exporter", "--config.check", "--config.file=/generated/blackbox.yaml")
        password = compose("exec", "-T", "grafana", "cat", "/run/linkgrade/admin-password", capture=True).strip()
        credentials = base64.b64encode(f"admin:{password}".encode()).decode()
        assert len(password) == 48
        assert grafana_api("/api/datasources/uid/linkgrade-prometheus/health")["status"] == "OK"

        uids = ["connection", "speed", "latency", "services", "health"]
        for uid in uids:
            board = grafana_api("/api/dashboards/uid/linkgrade-" + uid)["dashboard"]
            targets = [target for panel in board["panels"] for target in panel["targets"]]
            targets += [a["target"] for a in board["annotations"]["list"]]
            for target in targets:
                expression = re.sub(r"\${\w+:regex}", ".*", target["expr"])
                for macro, value in (("$__rate_interval", "20s"), ("$__interval", "15s"), ("$__range", "5m")):
                    expression = expression.replace(macro, value)
                prom("query", query=expression)

        for target in ("fixture-http", "fixture-https", "fixture-second", "fixture-dns", "fixture-tcp", "fixture-ping"):
            wait_for(f"{target} success", lambda: values(f'probe_success{{instance="{target}"}}') == [1])
        for expr in ('probe_icmp_duration_seconds{phase="rtt",instance="fixture-ping"}', 'probe_dns_duration_seconds{phase="request",instance="fixture-dns"}',
                     'probe_http_duration_seconds{phase="tls",instance="fixture-https"}',
                     'probe_ssl_earliest_cert_expiry{instance="fixture-https"}', "node_cpu_seconds_total",
                     "node_memory_MemAvailable_bytes", "node_boot_time_seconds", "node_filesystem_avail_bytes",
                     "linkgrade_host_network_receive_bytes_total"):
            assert values(expr), f"missing metric: {expr}"

        assert_close(values("linkgrade:internet_status"), 1, "Internet reachable")
        assert_close(values('linkgrade_isp_expected_bits_per_second{direction="download"}'), 150e6, "ISP plan")
        assert not values("linkgrade_speed_sample_bits_per_second"), "unexpected speed data before the first test"
        compose("exec", "-T", "linkgrade", "linkgrade", "trigger")
        download = 'linkgrade_speed_sample_bits_per_second{provider="mock",direction="download"}'
        wait_for("mock speed result", lambda: values(f"last_over_time({download}[5m])") == [120e6])
        time.sleep(6)
        assert_close(values(f"count_over_time({download}[5m])"), 1, "one successful measurement across repeated scrapes")
        assert_close(values('linkgrade_speed_transferred_bytes_total{direction="download"}'), 24e6, "mock byte count")
        assert not values("linkgrade_speed_loaded_latency_seconds"), "provider does not supply loaded latency"
        now = int(time.time() * 1000)
        history = grafana_api("/api/ds/query", "POST", {
            "from": str(now - 300000), "to": str(now),
            "queries": [{
                "refId": "A", "datasource": {"type": "prometheus", "uid": "linkgrade-prometheus"},
                "expr": f"{download}[5m]", "intervalMs": 2000, "maxDataPoints": 1000,
                "format": "table", "instant": True, "range": False,
            }],
        })
        frames = history["results"]["A"]["frames"]
        assert len(frames) == 1 and [120e6] in frames[0]["data"]["values"], history

        compose("exec", "-T", "linkgrade", "wget", "-qO-", "--post-data=", "http://fixture:8000/offline")
        wait_for("measured Internet outage", lambda: values("linkgrade:internet_status") == [0])
        assert_close(values('up{instance="fixture-http"}'), 1, "scrape during measured outage")
        assert_close(values('probe_success{instance="fixture-http"}'), 0, "probe during measured outage")
        compose("stop", "blackbox")
        wait_for("collector failure", lambda: values("linkgrade:internet_status") == [-1])
        compose("start", "blackbox")
        compose("exec", "-T", "linkgrade", "wget", "-qO-", "--post-data=", "http://fixture:8000/online")
        wait_for("Internet recovery", lambda: values("linkgrade:internet_status") == [1])

        prefs = {"homeDashboardUID": "linkgrade-speed", "timezone": "utc", "theme": "light"}
        grafana_api("/api/org/preferences", "PUT", prefs)
        compose("up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "120",
                "prometheus", "grafana")
        assert_close(values(f"count_over_time({download}[5m])"), 1, "speed history after recreation")
        assert grafana_api("/api/org/preferences")["homeDashboardUID"] == "linkgrade-speed"

        configure_speed("  provider: librespeed\n  timeout: 1m\n  server_id: 1\n  server_list_file: /config/servers.json")
        compose("exec", "-T", "linkgrade", "linkgrade", "trigger")
        rejected_trigger("409 Conflict")
        wait_for("LibreSpeed measurement from the local fixture",
                 lambda: values('linkgrade_speed_last_attempt_success{provider="librespeed"}') == [1], timeout=70)
        assert_close(values('linkgrade_speed_server_info{provider="librespeed",server="Local fixture"}'), 1, "LibreSpeed server identity")
        for direction in ("download", "upload"):
            for metric, minimum in (("bits_per_second", 1e6), ("transferred_bytes_total", 0)):
                result = values(f'linkgrade_speed_{metric}{{provider="librespeed",direction="{direction}"}}')
                assert len(result) == 1 and result[0] > minimum, (direction, metric, result)

        ookla_path = config_dir / "ookla" / "speedtest"
        ookla_path.parent.mkdir(mode=0o755)
        ookla_path.write_text("""#!/bin/sh
set -eu
test "$*" = "--accept-license --accept-gdpr --format=json --progress=no --server-id=41337"
sleep 3
cat /config/ookla-result.json
""")
        ookla_path.chmod(0o755)
        shutil.copyfile(ROOT / "internal/speed/testdata/ookla-v1.2.0.json", config_dir / "ookla-result.json")
        config = "  provider: ookla\n  timeout: 10s\n  server_id: 41337\n  ookla: {accept_terms: %s}"
        configure_speed(config % "false")
        rejected_trigger("operator opt-in")
        wait_for("Ookla unconfigured metric", lambda: values('linkgrade_speed_ready{provider="ookla"}') == [0])
        configure_speed(config % "true")
        wait_for("Ookla readiness", lambda: values('linkgrade_speed_ready{provider="ookla"}') == [1])
        compose("exec", "-T", "linkgrade", "linkgrade", "trigger")
        rejected_trigger("409 Conflict")
        wait_for("Ookla fixture result", lambda: values('linkgrade_speed_last_attempt_success{provider="ookla"}') == [1])
        for metric, expected in (
            ('bits_per_second{provider="ookla",direction="download"}', 100e6),
            ('transferred_bytes_total{provider="ookla",direction="upload"}', 5e6),
            ('packet_loss_ratio{provider="ookla"}', .0125),
            ('loaded_latency_seconds{provider="ookla",direction="download"}', .0245),
            ('loaded_latency_seconds{provider="ookla",direction="upload"}', .083),
            ('loaded_jitter_seconds{provider="ookla",direction="upload"}', .007),
            ('server_info{provider="ookla",server_id="41337",server_address="speed.example.test:8080"}', 1),
        ):
            assert_close(values("linkgrade_speed_" + metric), expected, metric)
        print("Compose smoke test passed for all five dashboards, local probes, speed tests and data persistence.")
    except (AssertionError, subprocess.CalledProcessError, urllib.error.URLError):
        compose("ps", "-a")
        compose("logs", "--tail", "12", "fixture", "configure", "linkgrade", "blackbox", "node", "prometheus", "grafana")
        raise
    finally:
        # Only delete volumes belonging to this randomly named test project.
        compose("down", "-v", "--remove-orphans")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="linkgrade-smoke-") as directory:
        main(directory)
