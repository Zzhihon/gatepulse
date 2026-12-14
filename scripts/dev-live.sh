#!/bin/bash

set -euo pipefail

# Local <50ms Vite HMR dev loop against live read-only CCHP GatePulse metrics.
# Zero cluster writes: opens an ephemeral SSH tunnel only if needed, runs
# `kubectl port-forward svc/gatepulse-internal`, and starts Vite with
# VITE_API_TARGET pointing to the forwarded port.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
readonly SCRIPT_DIR
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
readonly REPO_ROOT

readonly CCHP_SSH_TARGET="${CCHP_SSH_TARGET:-root@130.78.219.243}"
readonly KUBE_API_LOCAL_PORT="${KUBE_API_LOCAL_PORT:-16443}"
readonly KUBE_API_REMOTE_ADDR="${KUBE_API_REMOTE_ADDR:-127.0.0.1:6443}"
readonly KUBE_CONTEXT="${KUBE_CONTEXT:-cchp-admin@cchp}"
readonly GATEPULSE_NAMESPACE="${GATEPULSE_NAMESPACE:-gatepulse}"
readonly GATEPULSE_SERVICE="${GATEPULSE_SERVICE:-gatepulse-internal}"
readonly LOCAL_API_PORT="${LOCAL_API_PORT:-18080}"
readonly REMOTE_API_PORT="${REMOTE_API_PORT:-8080}"
readonly VITE_PORT="${VITE_PORT:-5173}"
readonly DEV_LIVE_SKIP_TUNNEL="${DEV_LIVE_SKIP_TUNNEL:-0}"

tunnel_pid=""
pf_pid=""
pf_log=""
ssh_log=""
cleanup_done=0

log_info() {
    printf '[info] %s\n' "$*"
}

log_warn() {
    printf '[warning] %s\n' "$*" >&2
}

log_error() {
    printf '[error] %s\n' "$*" >&2
}

die() {
    log_error "$*"
    exit 1
}

usage() {
    cat <<EOF
Usage: $(basename "$0") [-h|--help]

Start a local Vite HMR dev server proxying /api to the live CCHP GatePulse
internal service (read-only port-forward, zero cluster mutations).

Environment variables:
  KUBECONFIG             Path to cchp-admin kubeconfig (falls back to ~/Downloads/cchp-admin.conf if present)
  KUBE_CONTEXT           Kubeconfig context name (default: ${KUBE_CONTEXT})
  CCHP_SSH_TARGET        SSH target for control-plane tunnel (default: ${CCHP_SSH_TARGET})
  KUBE_API_LOCAL_PORT    Local tunnel port for kube-apiserver (default: ${KUBE_API_LOCAL_PORT})
  KUBE_API_REMOTE_ADDR   Remote apiserver target behind SSH (default: ${KUBE_API_REMOTE_ADDR})
  GATEPULSE_NAMESPACE    Kubernetes namespace (default: ${GATEPULSE_NAMESPACE})
  GATEPULSE_SERVICE      Kubernetes Service name (default: ${GATEPULSE_SERVICE})
  LOCAL_API_PORT         Local port-forward bind port (default: ${LOCAL_API_PORT})
  REMOTE_API_PORT        Remote Service port (default: ${REMOTE_API_PORT})
  VITE_PORT              Local Vite dev server port (default: ${VITE_PORT})
  DEV_LIVE_SKIP_TUNNEL   Set to 1 to skip SSH tunnel check/creation (default: ${DEV_LIVE_SKIP_TUNNEL})
EOF
}

require_cmd() {
    local cmd="$1"
    if ! command -v "${cmd}" >/dev/null 2>&1; then
        die "Required command not found in PATH: ${cmd}"
    fi
}

is_local_port_open() {
    local port="$1"
    if command -v nc >/dev/null 2>&1; then
        nc -z 127.0.0.1 "${port}" >/dev/null 2>&1
        return $?
    fi
    (exec 3<>"/dev/tcp/127.0.0.1/${port}") >/dev/null 2>&1
}

cleanup() {
    if [[ "${cleanup_done}" -eq 1 ]]; then
        return 0
    fi
    cleanup_done=1

    if [[ -n "${pf_pid}" ]] && kill -0 "${pf_pid}" >/dev/null 2>&1; then
        log_info "Stopping kubectl port-forward (pid=${pf_pid})"
        kill "${pf_pid}" >/dev/null 2>&1 || true
        wait "${pf_pid}" >/dev/null 2>&1 || true
    fi

    if [[ -n "${tunnel_pid}" ]] && kill -0 "${tunnel_pid}" >/dev/null 2>&1; then
        log_info "Closing ephemeral SSH tunnel (pid=${tunnel_pid})"
        kill "${tunnel_pid}" >/dev/null 2>&1 || true
        wait "${tunnel_pid}" >/dev/null 2>&1 || true
    fi

    if [[ -n "${pf_log}" && -f "${pf_log}" ]]; then
        rm -f -- "${pf_log}"
    fi
    if [[ -n "${ssh_log}" && -f "${ssh_log}" ]]; then
        rm -f -- "${ssh_log}"
    fi
}

on_signal() {
    cleanup
    exit 130
}

resolve_kubeconfig() {
    local candidate="${KUBECONFIG:-}"
    if [[ -z "${candidate}" && -f "${HOME}/Downloads/cchp-admin.conf" ]]; then
        candidate="${HOME}/Downloads/cchp-admin.conf"
    fi
    if [[ -z "${candidate}" ]]; then
        die "KUBECONFIG is not set (and ~/Downloads/cchp-admin.conf was not found). Export KUBECONFIG=/path/to/cchp-admin.conf and retry."
    fi
    if [[ ! -r "${candidate}" ]]; then
        die "KUBECONFIG file is not readable: ${candidate}"
    fi
    printf '%s\n' "${candidate}"
}

ensure_ssh_tunnel() {
    if [[ "${DEV_LIVE_SKIP_TUNNEL}" == "1" ]]; then
        log_info "DEV_LIVE_SKIP_TUNNEL=1; skipping SSH tunnel check"
        return 0
    fi

    if is_local_port_open "${KUBE_API_LOCAL_PORT}"; then
        log_info "Reusing existing SSH tunnel on 127.0.0.1:${KUBE_API_LOCAL_PORT}"
        return 0
    fi

    require_cmd ssh
    ssh_log="$(mktemp "${TMPDIR:-/tmp}/gatepulse-dev-live-ssh.XXXXXX")"
    log_info "Opening single-attempt ephemeral SSH tunnel 127.0.0.1:${KUBE_API_LOCAL_PORT} -> ${KUBE_API_REMOTE_ADDR} via ${CCHP_SSH_TARGET}"

    # Never loop reconnects and never disable host-key verification.
    ssh -N -T \
        -o BatchMode=yes \
        -o ExitOnForwardFailure=yes \
        -o ServerAliveInterval=30 \
        -o ServerAliveCountMax=3 \
        -o ConnectTimeout=15 \
        -L "127.0.0.1:${KUBE_API_LOCAL_PORT}:${KUBE_API_REMOTE_ADDR}" \
        "${CCHP_SSH_TARGET}" >"${ssh_log}" 2>&1 &
    tunnel_pid=$!

    local attempt=0
    local max_attempts=50
    while [[ "${attempt}" -lt "${max_attempts}" ]]; do
        if is_local_port_open "${KUBE_API_LOCAL_PORT}"; then
            log_info "Ephemeral SSH tunnel ready (pid=${tunnel_pid})"
            return 0
        fi
        if ! kill -0 "${tunnel_pid}" >/dev/null 2>&1; then
            log_error "SSH tunnel exited before opening 127.0.0.1:${KUBE_API_LOCAL_PORT}"
            if [[ -s "${ssh_log}" ]]; then
                cat "${ssh_log}" >&2
            fi
            die "If your SSH key requires a passphrase or host-key confirmation, open the tunnel once manually: ssh -f -N -o ServerAliveInterval=30 -L ${KUBE_API_LOCAL_PORT}:${KUBE_API_REMOTE_ADDR} ${CCHP_SSH_TARGET}"
        fi
        sleep 0.3
        attempt=$((attempt + 1))
    done

    die "Timed out waiting for SSH tunnel on 127.0.0.1:${KUBE_API_LOCAL_PORT}"
}

start_port_forward() {
    local kubeconfig_path="$1"

    if is_local_port_open "${LOCAL_API_PORT}"; then
        die "Local port 127.0.0.1:${LOCAL_API_PORT} is already in use. Stop the conflicting process or pass LOCAL_API_PORT=18081."
    fi

    log_info "Checking read-only access to ${GATEPULSE_NAMESPACE}/svc/${GATEPULSE_SERVICE} (context=${KUBE_CONTEXT})"
    if ! kubectl --kubeconfig "${kubeconfig_path}" \
        --context "${KUBE_CONTEXT}" \
        --request-timeout=10s \
        -n "${GATEPULSE_NAMESPACE}" \
        get svc "${GATEPULSE_SERVICE}" >/dev/null; then
        die "Cannot reach ${GATEPULSE_NAMESPACE}/svc/${GATEPULSE_SERVICE}. Verify KUBECONFIG, KUBE_CONTEXT, and SSH tunnel."
    fi

    pf_log="$(mktemp "${TMPDIR:-/tmp}/gatepulse-dev-live-pf.XXXXXX")"
    log_info "Starting read-only port-forward 127.0.0.1:${LOCAL_API_PORT} -> ${GATEPULSE_NAMESPACE}/svc/${GATEPULSE_SERVICE}:${REMOTE_API_PORT}"
    kubectl --kubeconfig "${kubeconfig_path}" \
        --context "${KUBE_CONTEXT}" \
        -n "${GATEPULSE_NAMESPACE}" \
        port-forward \
        --address 127.0.0.1 \
        "svc/${GATEPULSE_SERVICE}" \
        "${LOCAL_API_PORT}:${REMOTE_API_PORT}" >"${pf_log}" 2>&1 &
    pf_pid=$!

    local attempt=0
    local max_attempts=50
    while [[ "${attempt}" -lt "${max_attempts}" ]]; do
        if curl --silent --fail --connect-timeout 2 --max-time 3 \
            "http://127.0.0.1:${LOCAL_API_PORT}/healthz" >/dev/null 2>&1; then
            log_info "Live GatePulse API ready at http://127.0.0.1:${LOCAL_API_PORT}"
            return 0
        fi
        if ! kill -0 "${pf_pid}" >/dev/null 2>&1; then
            log_error "kubectl port-forward exited unexpectedly:"
            if [[ -s "${pf_log}" ]]; then
                cat "${pf_log}" >&2
            fi
            exit 1
        fi
        sleep 0.3
        attempt=$((attempt + 1))
    done

    log_error "Timed out waiting for http://127.0.0.1:${LOCAL_API_PORT}/healthz"
    if [[ -s "${pf_log}" ]]; then
        cat "${pf_log}" >&2
    fi
    exit 1
}

main() {
    case "${1:-}" in
        -h|--help)
            usage
            exit 0
            ;;
        "")
            ;;
        *)
            usage >&2
            die "Unknown argument: $1"
            ;;
    esac

    require_cmd kubectl
    require_cmd pnpm
    require_cmd curl

    local kubeconfig_path
    kubeconfig_path="$(resolve_kubeconfig)"

    trap cleanup EXIT
    trap on_signal INT TERM

    ensure_ssh_tunnel
    start_port_forward "${kubeconfig_path}"

    if [[ ! -d "${REPO_ROOT}/web/node_modules" ]]; then
        log_info "Installing frontend dependencies in ${REPO_ROOT}/web"
        pnpm --dir "${REPO_ROOT}/web" install --frozen-lockfile
    fi

    local api_target="http://127.0.0.1:${LOCAL_API_PORT}"
    log_info "Launching Vite HMR dev server at http://127.0.0.1:${VITE_PORT} (proxying /api -> ${api_target})"
    log_info "Press Ctrl-C to stop Vite, port-forward, and any ephemeral SSH tunnel."

    VITE_API_TARGET="${api_target}" \
        pnpm --dir "${REPO_ROOT}/web" dev --host 127.0.0.1 --port "${VITE_PORT}"
}

main "$@"
