#!/usr/bin/env bash
set -Eeuo pipefail

LEVEL="${1:-commit}"
REPORT_DIR="${REPORT_DIR:-artifacts/quality-gate}"
mkdir -p "$REPORT_DIR"
REPORT_FILE="$REPORT_DIR/${LEVEL}-$(date +%Y%m%d-%H%M%S).log"

run() {
  local label="$1"; shift
  echo "===== ${label} =====" | tee -a "$REPORT_FILE"
  echo "+ $*" | tee -a "$REPORT_FILE"
  set +e
  "$@" 2>&1 | tee -a "$REPORT_FILE"
  local status=${PIPESTATUS[0]}
  set -e
  echo "退出码：${status}" | tee -a "$REPORT_FILE"
  if [[ "$status" -ne 0 ]]; then
    echo "质量门禁失败：${label}" | tee -a "$REPORT_FILE"
    exit "$status"
  fi
}

if [[ ! -f go.mod ]]; then
  echo "错误：当前目录不存在 go.mod，请在 Go 项目根目录运行。" >&2
  exit 2
fi

run "Go 格式检查" bash -c 'files=$(gofmt -l $(git ls-files "*.go" 2>/dev/null || find . -name "*.go" -not -path "./vendor/*")); test -z "$files" || { echo "$files"; exit 1; }'
run "Go 编译检查" go build ./...
run "Go 单元测试" go test ./...

if [[ "$LEVEL" == "merge" || "$LEVEL" == "release" ]]; then
  run "静态检查" go vet ./...
  run "竞态检测" go test -race ./...
  if command -v govulncheck >/dev/null 2>&1; then
    run "依赖漏洞检查" govulncheck ./...
  else
    echo "govulncheck 未安装：该项未执行，不能视为通过。" | tee -a "$REPORT_FILE"
  fi
fi

if [[ "$LEVEL" == "release" ]]; then
  if [[ -n "${INTEGRATION_TEST_CMD:-}" ]]; then
    run "集成测试" bash -lc "$INTEGRATION_TEST_CMD"
  else
    echo "未设置 INTEGRATION_TEST_CMD：集成测试未执行。" | tee -a "$REPORT_FILE"
  fi
  if [[ -n "${E2E_TEST_CMD:-}" ]]; then
    run "端到端测试" bash -lc "$E2E_TEST_CMD"
  else
    echo "未设置 E2E_TEST_CMD：端到端测试未执行。" | tee -a "$REPORT_FILE"
  fi
fi

echo "质量门禁执行完毕。报告：$REPORT_FILE"
