#!/usr/bin/env bash

set -euo pipefail

if [[ $# -lt 2 || $# -gt 3 ]]; then
  echo "usage: $0 <android-sdk-checkout> <output-file> [expected-coordinate]" >&2
  exit 2
fi

readonly SDK_ROOT="$1"
readonly OUTPUT_FILE="$2"
readonly EXPECTED_COORDINATE="${3:-com.githubim:easysdk-android:1.0.5}"
readonly MAX_ATTEMPTS="${EASYSDK_GRADLE_MAX_ATTEMPTS:-3}"
readonly BASE_RETRY_DELAY="${EASYSDK_GRADLE_RETRY_DELAY_SECONDS:-10}"

mkdir -p "$(dirname "${OUTPUT_FILE}")"
stderr_log="$(mktemp "${OUTPUT_FILE}.stderr.XXXXXX")"
cleanup() {
  rm -f -- "${stderr_log}"
}
trap cleanup EXIT

is_transient_repo_error() {
  grep -Eiq \
    'status code (429|500|502|503|504)|Too Many Requests|Connection reset|Read timed out|Connect timed out|Temporary failure in name resolution' \
    "$1"
}

attempt=1
delay="${BASE_RETRY_DELAY}"
while true; do
  : >"${OUTPUT_FILE}"
  : >"${stderr_log}"
  status=0
  "${SDK_ROOT}/gradlew" -p "${SDK_ROOT}" \
    --no-daemon \
    -Dorg.gradle.internal.http.connectionTimeout=60000 \
    -Dorg.gradle.internal.http.socketTimeout=60000 \
    -Dorg.gradle.internal.repository.max.tentatives=5 \
    -Dorg.gradle.internal.repository.initial.backoff=2000 \
    :example:dependencies \
    --configuration debugRuntimeClasspath \
    >"${OUTPUT_FILE}" 2>"${stderr_log}" || status=$?
  cat "${stderr_log}" >&2
  if [[ "${status}" -eq 0 ]]; then
    break
  fi

  if [[ "${attempt}" -ge "${MAX_ATTEMPTS}" ]] || ! is_transient_repo_error "${stderr_log}"; then
    cat "${OUTPUT_FILE}" >&2 || true
    exit "${status}"
  fi

  echo "Transient Maven repository error on attempt ${attempt}/${MAX_ATTEMPTS}; retrying in ${delay}s..." >&2
  if [[ "${delay}" -gt 0 ]]; then
    sleep "${delay}"
  fi
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done

grep -F "${EXPECTED_COORDINATE}" "${OUTPUT_FILE}"
