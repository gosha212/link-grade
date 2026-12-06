# Link Grade roadmap

## Deployment validation

- Validate gateway discovery, host metrics and the Compose stack on a wired Raspberry Pi 4.
- Measure sustained resource use and compare test throughput against an independent wired client.

## Measurement development

- Add Ookla and iPerf3 providers while preserving the existing measurement units and missing-data semantics.
- Add loaded latency where the provider exposes it.
- Evaluate adaptive speed test scheduling, a quality grading engine and automated root cause analysis.

## Operations and product development

- Add Alertmanager and alerting policies.
- Evaluate multiple monitoring agents and aggregation.
- Evaluate a custom analytics API, custom frontend and SQLite for use cases that need embedded storage.
- Add CI/CD and GitHub Actions, image publishing and Kubernetes support when distribution needs justify them.
