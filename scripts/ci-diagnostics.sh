#!/usr/bin/env bash
# Collects what helps find the cause of a failed e2e run, without secrets.
# Writes into .cache/ci-diagnostics/ for upload as a workflow artifact.

set -u

out=".cache/ci-diagnostics"
mkdir -p "$out"

export KUBECONFIG="$PWD/.cache/local-env/kubeconfig"

make --no-print-directory env-status >"$out/env-status.txt" 2>&1
kubectl get pods -A -o wide >"$out/pods.txt" 2>&1

# The run creates one project, whose namespace is its name (e2e-<stamp>-<pid>).
project=$(kubectl get namespaces -o name | grep -o 'e2e-[0-9-]*$' | head -n 1 || true)
if [ -n "$project" ]; then
	{ echo "project $project still exists"; kubectl -n "$project" get pods -o wide; } >"$out/project.txt" 2>&1
	while read -r pod; do
		file="$out/log-$(echo "$pod" | tr / _).txt"
		kubectl -n "$project" logs "$pod" --all-containers --tail=500 >"$file" 2>&1
	done < <(kubectl -n "$project" get pods -o name)
else
	{ echo "no project namespace left; recent events:"; kubectl get events -A --sort-by=.lastTimestamp | tail -n 100; } >"$out/project.txt" 2>&1
fi

du -sh "$out"
