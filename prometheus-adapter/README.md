# Prometheus Adapter

This directory builds a custom Docker image of `prometheus-adapter`.

The adapter reads its configuration only at startup. When the rules change, the operator writes a checksum of the
configuration to the pod template, and the Deployment rolls out new pods with the new rules.

`entrypoint.sh` runs the `prometheus-adapter` binary with `exec`, so the adapter receives SIGTERM and shuts down
gracefully during a rollout.
