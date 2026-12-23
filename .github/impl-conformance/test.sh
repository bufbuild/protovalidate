#!/usr/bin/env bash

# Tests how compare.jq classifies one test case's outcomes, given one outcome
# per harness call, in order, in each of the head and base runs, and checks
# that report.jq renders the results.

set -euo pipefail

DIR="$(CDPATH= cd "$(dirname "${0}")" && pwd)"
cd "${DIR}"

# name|head|base|expected kinds (failure, pass, not-run, or none), each with
# the number of calls the expected failures list has the test case in. "-" is
# a test case missing from a call's report.
CASES=(
  "new failure|failed|passed|failure:0"
  "new failure in an added test case|failed|-|failure:0"
  "new failure the list has|failed-as-expected|passed|failure:1"
  "new failure the list has in one of two calls|failed failed-as-expected|passed passed|failure:1"
  "new failure in one of several calls|passed failed|passed passed|failure:0"
  "failure at head and base|failed|failed|none"
  "expected failure at head and base|failed-as-expected|failed-as-expected|none"
  "expected failure that failed unexpectedly at base|failed-as-expected|failed|none"
  "new pass|passed|failed|pass:0"
  "new pass the list has|passed-unexpectedly|failed-as-expected|pass:1"
  "pass at head and base|passed|passed|none"
  "pass in an added test case|passed|-|none"
  "couldn't run at head|not-run|passed|not-run:0"
  "couldn't run at base|failed|not-run|not-run:0"
  "failure in one call and not run in another|failed not-run|passed passed|failure:0,not-run:0"
)

# Prints a report's tests for a test case with the given outcomes, one for
# each call.
tests_json() {
  local outcomes="${1}"
  jq -cn --arg outcomes "${outcomes}" \
    '$outcomes | split(" ") | map(select(. != "")) | to_entries
    | map(select(.value != "-") | {suite: "suite", case: "case", outcome: .value, call: .key})'
}

compare() {
  local head="${1}"
  local base="${2}"
  jq -n \
    --arg implementation impl --arg target target --arg commit commit \
    --arg status ok --arg statusSide "" --argjson knownFailingList true \
    --argjson head "[$(tests_json "${head}")]" \
    --argjson base "[$(tests_json "${base}")]" \
    -f compare.jq
}

kinds() {
  jq -r '[
      (.newFailures[] | "failure:\(.listed)"), (.newPasses[] | "pass:\(.listed)"),
      (.notRun[] | "not-run:\(.listed)")
    ] | if length == 0 then "none" else join(",") end'
}

failures=0
results=()
for test_case in "${CASES[@]}"; do
  IFS="|" read -r name head base expected <<<"${test_case}"
  result="$(compare "${head}" "${base}")"
  results+=("${result}")
  actual="$(kinds <<<"${result}")"
  if [ "${actual}" != "${expected}" ]; then
    echo "FAIL: ${name}: got ${actual}, want ${expected}" >&2
    failures=$((failures + 1))
  fi
done

# Every result renders as a job summary and, together, as a comment.
for result in "${results[@]}"; do
  jq -r --arg mode summary -f report.jq <<<"${result}" >/dev/null
done
if ! printf '%s\n' "${results[@]}" | jq -n --arg mode comment --slurpfile results /dev/stdin \
  --argjson changes '[{"protosChanged": true, "skipped": []}]' --argjson failedJobs '[]' \
  --arg sha 0123456789abcdef --arg runUrl https://example.com -f report.jq |
  jq -e '.conclusion == "neutral" and (.body | contains("**1 implementation has newly failing tests."))' >/dev/null; then
  echo "FAIL: comment doesn't report the new failures" >&2
  failures=$((failures + 1))
fi

# Runs a command that calls the harness with MODE set to a, to b, and unset,
# through "impl-conformance.sh run" with the given arguments. The fake harness
# fails at head and passes at base, so the result's new failures name the
# modes of the calls that ran.
failing_modes() (
  local tmp="${1}"
  shift
  export CONFORMANCE_DIR="${tmp}/conformance" RESULTS_DIR="${tmp}/results" GITHUB_STEP_SUMMARY=/dev/null
  ./impl-conformance.sh run impl target "${@}" \
    bash -c 'MODE=a "${0}"; MODE=b "${0}"; "${0}"' "${tmp}/bin/protovalidate-conformance" >/dev/null 2>&1 || return
  jq -r '[.newFailures[].case] | sort | join(" ")' "${RESULTS_DIR}/impl-target.json"
)

only_tmp="$(mktemp -d)"
trap 'rm -rf "${only_tmp}"' EXIT
for side in head base; do
  outcome="passed"
  if [ "${side}" = "head" ]; then
    outcome="failed"
  fi
  mkdir -p "${only_tmp}/conformance/${side}"
  cat >"${only_tmp}/conformance/${side}/protovalidate-conformance" <<EOF
#!/usr/bin/env bash
if [ "\${1}" = "--help" ]; then
  echo "--report_json"
  exit 0
fi
jq -n --arg mode "\${MODE:-unset}" '{tests: [{suite: "suite", case: \$mode, outcome: "${outcome}"}]}' >"\${2}"
EOF
done
CONFORMANCE_DIR="${only_tmp}/conformance" ./impl-conformance.sh install "${only_tmp}/bin/protovalidate-conformance"

# name|run arguments|expected modes, or "error" if run must fail
ONLY_CASES=(
  "no --only runs every call||a b unset"
  "--only runs the matching calls|--only MODE=a|a"
  "--only with an empty value runs the calls without the variable|--only MODE=|unset"
  "--only with an invalid name fails|--only 1MODE=a|error"
)
for test_case in "${ONLY_CASES[@]}"; do
  IFS="|" read -r name args expected <<<"${test_case}"
  read -r -a run_args <<<"${args}"
  if ! actual="$(failing_modes "${only_tmp}" ${run_args[@]+"${run_args[@]}"})"; then
    actual="error"
  fi
  if [ "${actual}" != "${expected}" ]; then
    echo "FAIL: ${name}: got ${actual}, want ${expected}" >&2
    failures=$((failures + 1))
  fi
done

if [ "${failures}" -gt 0 ]; then
  exit 1
fi
echo "All $((${#CASES[@]} + ${#ONLY_CASES[@]})) cases passed."
