#!/usr/bin/env bash
set -euo pipefail

root=${TATICA_DEPLOY_ROOT:-/home/virgilio/tatica-production}
repository=carlinn1/TCC-01
mkdir -p "$root/releases"
cd "$root"
exec 9>"$root/deploy.lock"
flock -n 9 || exit 0

deployed=$(readlink "$root/current" 2>/dev/null || true)
if [[ ${1:-} == --bootstrap ]]; then
    revision=${2:?informe o identificador da versão local}
    [[ $revision =~ ^[0-9a-f]{40}$ ]]
else
    remote="https://github.com/$repository.git"
    revision=$(git ls-remote --exit-code "$remote" refs/heads/main | cut -f1)
    [[ $revision =~ ^[0-9a-f]{40}$ ]]
    [[ $deployed != "releases/$revision" ]] || exit 0

    workflow="https://api.github.com/repos/$repository/actions/workflows/tatica-production.yml/runs"
    if ! curl -fsS --max-time 20 "$workflow?branch=main&event=push&head_sha=$revision&per_page=1" |
        python3 -c 'import json,sys; runs=json.load(sys.stdin)["workflow_runs"]; sys.exit(not any(r["head_sha"] == sys.argv[1] and r["conclusion"] == "success" for r in runs))' "$revision"; then
        exit 0
    fi

    if [[ ! -d "$root/releases/$revision" ]]; then
        staging=$(mktemp -d "$root/releases/.download.XXXXXX")
        trap 'rm -rf -- "$staging"' EXIT
        curl -fsSL --max-time 120 "https://codeload.github.com/$repository/tar.gz/$revision" |
            tar -xz --strip-components=1 -C "$staging" --wildcards '*/Codigo/sistema/*'
        mv "$staging" "$root/releases/$revision"
    fi
fi

compose() {
    local version=$1
    shift
    local source="$root/releases/$version/Codigo/sistema"
    TATICA_RELEASE="$version" docker compose --project-name tatica \
        --env-file "$root/runtime.env" \
        -f "$source/docker-compose.yml" -f "$source/docker-compose.production.yml" "$@"
}

prod_has_service() {
    local version=$1 service=$2
    local overlay="$root/releases/$version/Codigo/sistema/docker-compose.production.yml"
    grep -Eq "^  ${service}:[[:space:]]*$" "$overlay"
}

verify() {
    local version=$1
    compose "$version" exec -T proxy sh -ec '
        wget -q -O /dev/null http://127.0.0.1:8080/healthz
        wget -q -O /dev/null http://127.0.0.1:8080/login
    '
    # Check production overlay only (pre-#3 docker-compose.yml declared unused socat/ai-agent).
    if prod_has_service "$version" ai-agent; then
        compose "$version" exec -T core-pm wget -q -O /dev/null http://ai-agent:8090/healthz
    fi
    if prod_has_service "$version" llm-egress-proxy; then
        compose "$version" exec -T llm-egress-proxy wget -q -O /dev/null http://127.0.0.1:8443/healthz
    fi
}

compose "$revision" build migrate core-pm sim-worker llm-egress-proxy ai-agent web
# migrate executes exactly once via depends_on (service_completed_successfully).
# Migration 009 is forward-only and additive, keeping rollback compatible with previous revisions.
if compose "$revision" up -d --no-build --wait --wait-timeout 120 postgres migrate llm-egress-proxy ai-agent core-pm sim-worker web proxy &&
    verify "$revision"; then
    ln -sfn "releases/$revision" "$root/current"
    printf 'Tática ativa na revisão %s\n' "$revision"
else
    if [[ -n $deployed && $deployed != "releases/$revision" ]]; then
        previous=${deployed##*/}
        prev_svcs=(postgres)
        for svc in llm-egress-proxy ai-agent core-pm sim-worker web proxy; do
            if prod_has_service "$previous" "$svc"; then
                prev_svcs+=("$svc")
            fi
        done
        compose "$previous" up -d --no-build --wait --wait-timeout 120 "${prev_svcs[@]}"
        verify "$previous"
    fi
    exit 1
fi
