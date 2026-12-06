# Link Grade repository guide

Link Grade is a self-hosted Go and Docker Compose monitoring monorepo. Keep the production entry point `docker compose up -d --build` usable on Linux ARM64 and AMD64.

- `cmd/linkgrade` owns the service, CLI and host network counters.
- `internal/config` owns YAML validation, gateway discovery and rendering the monitoring configuration.
- `internal/speed` owns provider execution, scheduling, results and metric exposition.
- `config/linkgrade.yaml` is the operator configuration. Keep the example synchronized with code defaults.
- `deploy/grafana` contains provisioning and dashboard JSON. After editing `scripts/generate-dashboards.py`, regenerate all five dashboards.
- Keep metric units explicit. Preserve the distinction between a failed probe, a failed scrape, missing data, an unsupported measurement and a measured zero.
- Pin new dependencies and check Linux ARM64 and AMD64 availability. Keep automated probes and speed tests on local fixtures.
- Run `go test -race ./...`, `go vet ./...`, `python3 scripts/generate-dashboards.py --check` and `docker compose config --quiet`. Run `python3 tests/compose-smoke.py` when Compose, metric names, probe configuration or dashboards change.
- Keep deploys to the Raspberry Pi and remote Git pushes subject to explicit user approval.
