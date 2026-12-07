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
    (config_dir / "ookla-fixture").write_text("""#!/bin/sh
set -eu
if [ "${1:-}" = /opt ]; then
    if [ -e /config/ookla-install-fail ]; then
        echo "simulated Ookla download failure" >&2
        exit 1
    fi
    install -m 0755 "$0" /opt/ookla/speedtest
    exit
fi
test "$*" = "--accept-license --accept-gdpr --format=json --progress=no --server-id=41337"
cat /config/ookla-result.json
""")
    shutil.copyfile(ROOT / "internal/speed/testdata/ookla-v1.2.0.json", config_dir / "ookla-result.json")
    script = temp / "scripts" / "install-ookla.sh"
    script.parent.mkdir()
    shutil.copyfile(ROOT / "scripts/install-ookla.sh", script)
    env_file = temp / ".env"
    env_file.write_text("")
    env = dict(os.environ, LINKGRADE_CONFIG_DIR=str(config_dir), LINKGRADE_PORT="0",
               LINKGRADE_BIND_ADDRESS="127.0.0.1", LINKGRADE_SMOKE_TLS_DIR=str(tls),
               LINKGRADE_SMOKE_UID=str(os.getuid()), LINKGRADE_SMOKE_GID=str(os.getgid()))
    env.pop("LINKGRADE_OOKLA_ACCEPT_TERMS", None)
    project = "linkgrade-smoke-" + secrets.token_hex(4)
    stack = ["docker", "compose", "--env-file", str(env_file), "-p", project,
             "-f", "compose.yaml", "-f", "tests/compose.yaml"]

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

    def configure_speed(settings, *, force_recreate=True):
        path = config_dir / "linkgrade.yaml"
        before, _, rest = path.read_text().partition("\nspeed:\n")
        _, _, after = rest.partition("\nstorage:\n")
        path.write_text(before + "\nspeed:\n" + settings + "\nstorage:\n" + after)
        recreate = ["--force-recreate"] if force_recreate else []
        compose("up", "-d", *recreate, "--wait", "--wait-timeout", "90", "linkgrade")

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
        assert_close(values('linkgrade_speed_ready{provider="ookla"}'), 0, "Ookla requires local opt-in")
        assert not values("linkgrade_speed_running"), "first boot must not run a fallback speed test"
        compose("exec", "-T", "linkgrade", "test", "!", "-e", "/opt/ookla/speedtest")
        rejected_trigger("operator opt-in")
        assert not values("linkgrade_speed_sample_bits_per_second"), "unexpected speed data before the first test"
        configure_speed("  provider: mock")
        wait_for("explicit mock provider readiness", lambda: values('linkgrade_speed_ready{provider="mock"}') == [1])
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

        configure_speed("  provider: librespeed\n  timeout: 1m\n  run_on_start: true\n  server_id: 1\n  server_list_file: /config/servers.json")
        wait_for("explicit LibreSpeed run on startup",
                 lambda: values('linkgrade_speed_running{provider="librespeed"}') == [1])
        compose("exec", "-T", "linkgrade", "test", "!", "-e", "/opt/ookla/speedtest")
        rejected_trigger("409 Conflict")
        wait_for("LibreSpeed measurement from the local fixture",
                 lambda: values('linkgrade_speed_last_attempt_success{provider="librespeed"}') == [1], timeout=70)
        assert_close(values('linkgrade_speed_server_info{provider="librespeed",server="Local fixture"}'), 1, "LibreSpeed server identity")
        for direction in ("download", "upload"):
            for metric, minimum in (("bits_per_second", 1e6), ("transferred_bytes_total", 0)):
                result = values(f'linkgrade_speed_{metric}{{provider="librespeed",direction="{direction}"}}')
                assert len(result) == 1 and result[0] > minimum, (direction, metric, result)

        ookla = "  timeout: 10s\n  server_id: 41337\n  run_on_start: true\n  ookla: {accept_terms: true}"
        failed_install = config_dir / "ookla-install-fail"
        failed_install.touch()
        configure_speed("  provider: auto\n" + ookla + "\n  server_list_file: /config/servers.json")
        wait_for("Ookla stays unavailable after setup failure",
                 lambda: values('linkgrade_speed_ready{provider="ookla"}') == [0])
        assert not values("linkgrade_speed_running"), "setup failure must not start LibreSpeed"
        rejected_trigger("Ookla CLI unavailable")
        compose("exec", "-T", "linkgrade", "test", "!", "-e", "/opt/ookla/speedtest")
        assert "simulated Ookla download failure" in compose("logs", "ookla-setup", capture=True)
        overview = grafana_api("/api/dashboards/uid/linkgrade-connection")["dashboard"]
        for p in overview["panels"]:
            if p["title"] in ("Download", "Upload", "Latest successful speed test age"):
                expr = p["targets"][0]["expr"].replace("$__range", "5m")
                assert not values(expr), f"overview reused a different provider for {p['title']}"
        failed_install.unlink()
        initial_env = "# Keep local settings\nLINKGRADE_SMOKE_SENTINEL=untouched\nLINKGRADE_OOKLA_ACCEPT_TERMS=false\n"
        env_file.write_text(initial_env)
        confirm = ["sh", str(script), "--accept-terms"]
        declined = subprocess.run(confirm, input="no\n", capture_output=True, text=True)
        assert declined.returncode == 1 and env_file.read_text() == initial_env
        for _ in range(2):
            run(confirm, input="yes\n", capture_output=True)
        assert env_file.read_text() == initial_env.replace("false", "true")
        configure_speed(ookla.replace("accept_terms: true", "accept_terms: false"), force_recreate=False)
        wait_for("Ookla readiness", lambda: values('linkgrade_speed_ready{provider="ookla"}') == [1])
        compose("exec", "-T", "linkgrade", "test", "-x", "/opt/ookla/speedtest")
        wait_for("Ookla fixture result from startup",
                 lambda: values('linkgrade_speed_last_attempt_success{provider="ookla"}') == [1])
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
        compose("logs", "--tail", "12", "fixture", "configure", "ookla-setup", "linkgrade", "blackbox", "node", "prometheus", "grafana")
        raise
    finally:
        # Only delete volumes belonging to this randomly named test project.
        compose("down", "-v", "--remove-orphans")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="linkgrade-smoke-") as directory:
        main(directory)
