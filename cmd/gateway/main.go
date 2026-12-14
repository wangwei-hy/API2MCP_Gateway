// 唯一组合根：加载并校验 14 项配置，导入本地 OpenAPI，构建只读 ToolCatalog，
// 注入 REST 执行器、日志 sink 与关联 ID 供应商，装配 MCP 与 /healthz handler，
// 启动 HTTP 服务并处理优雅关闭；本文件定义进程级退出码语义。

// Command gateway is the v0.1 API2MCP Gateway composition root (T-IMPL-13).
//
// It is the only place that imports the REQ-0102/0105/0106/0107 implementations
// together: the local OpenAPI import pipeline, the MCP runtime, the REST
// adapter and the execution-log sink. Every behaviour lives in internal/**, so
// this file only loads and validates configuration, assembles the object
// graph, mounts the two HTTP handlers and runs the server until SIGINT/SIGTERM
// (ADR-0002 / module-interfaces-v0.1.md §1.2).
//
// Boundary rules honoured here:
//   - 0105/0106/0107 implementations never import each other; only main does.
//   - Configuration is validated exactly once by platform/config; this file
//     adds no second validation layer.
//   - Startup, warning and error output is redacted through platform/redact
//     and never contains unknown configuration keys, URL user-info, credentials
//     or stacks (T-0101-5, R-07/R-12).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	adapterlog "github.com/api2mcp/gateway/internal/adapter/logging"
	"github.com/api2mcp/gateway/internal/adapter/mcp"
	"github.com/api2mcp/gateway/internal/adapter/openapi"
	"github.com/api2mcp/gateway/internal/adapter/rest"
	"github.com/api2mcp/gateway/internal/application/importpipeline"
	"github.com/api2mcp/gateway/internal/application/schemaconv"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/config"
	"github.com/api2mcp/gateway/internal/platform/correlation"
	platformlog "github.com/api2mcp/gateway/internal/platform/logging"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

const (
	// nonLoopbackWarningField is the EffectiveLog field that carries the
	// R-12 warning text (empty for a loopback listen address).
	nonLoopbackWarningField = "non_loopback_warning"

	// startupEvent, startupWarningEvent and warningEvent are the stable
	// event names of the startup records.
	startupEvent        = "startup"
	startupWarningEvent = "startup_warning"

	// shutdownTimeout bounds the graceful HTTP shutdown initiated by a
	// signal or parent-context cancellation.
	shutdownTimeout = 5 * time.Second

	// readHeaderTimeout and idleTimeout bound slow-client resource use on
	// the two v0.1 endpoints.
	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 60 * time.Second
)

// main 是进程入口：调用 runWithOptions 取得退出码并交给操作系统，
// 所有启动错误已在内部收敛为固定前缀的错误文案。
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// startupOptions carries test-only injection hooks. Production always calls run
// with the zero value; nothing here is exported.
type startupOptions struct {
	// listener replaces the config-driven net.Listen call when non-nil.
	// Same-package tests use it to pre-bind a socket.
	listener net.Listener
	// onReady is called once the listener is bound, the startup records are
	// written and the serve goroutine has started. It receives the real bound
	// address so a test can reach a "127.0.0.1:0" ephemeral port.
	onReady func(net.Addr)
}

// run is the testable entry point. It returns the process exit code:
//
//	0 — normal shutdown (signal/context cancellation or ErrServerClosed)
//	1 — configuration, import, assembly, listen or serve failure
//	2 — argument parsing failure
//
// It never panics for operator input.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runWithOptions(ctx, args, stdout, stderr, startupOptions{})
}

// runWithOptions 执行完整启动流程：参数解析、配置加载校验、组合根装配、
// 监听与健康检查，并返回进程退出码（0/1/2）。
func runWithOptions(ctx context.Context, args []string, stdout, stderr io.Writer, opts startupOptions) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	configPath, exitCode, ok := parseFlags(args, stderr)
	if !ok {
		return exitCode
	}

	// 1. Load and validate the single contractual configuration source.
	//    Validation is owned by platform/config; no second layer is added.
	cfg, err := config.Load(ctx, configPath)
	if err != nil {
		return fatal(stderr, err)
	}
	if err := cfg.Validate(); err != nil {
		return fatal(stderr, err)
	}

	// 2. Local-only import chain: import -> extract -> convert -> summary.
	//    The importer is injected so the application layer keeps no reverse
	//    dependency on internal/adapter/openapi.
	importLimits := openapi.ImportLimits{
		MaxBytes: cfg.SpecMaxBytes,
		MaxDepth: cfg.SchemaMaxDepth,
		MaxNodes: cfg.SchemaMaxNodes,
	}
	importer := openapi.NewAdapter(importLimits, nil)
	pipeline := importpipeline.New(func(importCtx context.Context, path string) (*domain.SpecDocument, error) {
		return importer.Import(importCtx, path, importLimits)
	}, nil)
	outcome, warnings, err := pipeline.RunWithDiagnostics(ctx, importpipeline.Config{
		SpecFilePath: cfg.SpecFilePath,
		ConvertLimits: schemaconv.ConvertLimits{
			MaxDepth: cfg.SchemaMaxDepth,
			MaxNodes: cfg.SchemaMaxNodes,
		},
	})
	if err != nil {
		return fatal(stderr, err)
	}

	// 3. Immutable tool catalog (unsupported operations are filtered out).
	catalog, err := toolcall.BuildCatalog(outcome.Operations, outcome.Conversions)
	if err != nil {
		return fatal(stderr, err)
	}

	// 4. REST adapter as ports.ToolExecutor.
	executor, err := rest.NewExecutor(rest.Config{
		BaseURL:          cfg.UpstreamBaseURL,
		ConnectTimeout:   cfg.ConnectTimeout,
		RequestTimeout:   cfg.RequestTimeout,
		MaxResponseBytes: cfg.UpstreamMaxResponseBytes,
	})
	if err != nil {
		return fatal(stderr, err)
	}

	// 5. Execution-event sink as ports.ExecutionEventSink.
	level, err := platformlog.ParseLevel(cfg.LogLevel)
	if err != nil {
		return fatal(stderr, err)
	}
	jsonWriter := platformlog.NewJSONWriter(stdout)
	sink, err := adapterlog.NewSink(jsonWriter, platformlog.SystemClock{}, level)
	if err != nil {
		return fatal(stderr, err)
	}

	// 6. MCP use case (0105) wired to the REST executor and log sink through
	//    ports. Only this composition root references all three.
	useCase, err := toolcall.NewUseCase(
		catalog,
		outcome.Operations,
		cfg.UpstreamBaseURL,
		executor,
		sink,
		correlation.Supplier{},
	)
	if err != nil {
		return fatal(stderr, err)
	}

	// 7. Transport handlers, both returning (value, error).
	server, err := mcp.NewServer(cfg.MCPEndpoint, useCase, cfg.MCPMaxRequestBytes)
	if err != nil {
		return fatal(stderr, err)
	}
	health, err := mcp.NewHealth(cfg.HealthEndpoint)
	if err != nil {
		return fatal(stderr, err)
	}

	// 8. Duplicate endpoints are an assembly error caught before mux.Handle,
	//    which panics on a repeated pattern.
	if server.Path() == health.Path() {
		return fatal(stderr, errors.New("assembly error: mcp_endpoint and health_endpoint must be different"))
	}

	mux := http.NewServeMux()
	if err := registerHandler(mux, health.Path(), health.Handler()); err != nil {
		return fatal(stderr, err)
	}
	if err := registerHandler(mux, server.Path(), server.Handler()); err != nil {
		return fatal(stderr, err)
	}

	// 9. Bind the configured address.
	listener := opts.listener
	if listener == nil {
		listener, err = net.Listen("tcp", cfg.ListenAddress)
		if err != nil {
			// config-v0.1.md §6 classifies a port that cannot be bound as a
			// startup configuration failure. The underlying message carries
			// the local address only (no credentials or stacks).
			return fatal(stderr, fmt.Errorf("%s: cannot listen on the configured address: %w", config.CodeInvalidConfig, err))
		}
	}
	defer func() { _ = listener.Close() }()

	// 10. Startup records: one info line with the 14 effective configuration
	//     items (each redacted), then the R-12 warning line for a non-loopback
	//     address regardless of the configured log level.
	startup, warning := buildStartupRecord(cfg, level, len(outcome.Operations), catalog.Len(), len(warnings))
	_ = jsonWriter.Write(startup)
	if warning != "" {
		_ = jsonWriter.Write(buildWarningRecord(cfg))
	}

	httpServer := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(listener)
	}()

	if opts.onReady != nil {
		opts.onReady(listener.Addr())
	}

	select {
	case err := <-serveErr:
		if err == nil || errors.Is(err, http.ErrServerClosed) {
			return 0
		}
		return fatal(stderr, err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fatal(stderr, fmt.Errorf("graceful shutdown failed: %w", err))
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fatal(stderr, err)
		}
		return 0
	}
}

// parseFlags parses the single optional flag. The returned ok is false when the
// caller should return exitCode immediately.
func parseFlags(args []string, stderr io.Writer) (configPath string, exitCode int, ok bool) {
	flags := flag.NewFlagSet("gateway", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&configPath, "config", "", "path to a YAML/JSON configuration file (optional; environment variables only when empty)")
	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: gateway [-config path]\n\n")
		_, _ = fmt.Fprintf(stderr, "All 14 configuration items can also be supplied through API2MCP_* environment variables.\n\n")
		flags.PrintDefaults()
	}

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			// Explicit -h/-help prints usage and exits successfully.
			return "", 0, false
		}
		return "", 2, false
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintln(stderr, "fatal: unexpected argument")
		flags.Usage()
		return "", 2, false
	}
	return configPath, 0, true
}

// buildStartupRecord assembles the startup info record. Every configuration
// value passes through redact.Value; the empty non_loopback_warning field is
// omitted, matching config-v0.1.md §5. The second result is the R-12 warning
// text (empty for a loopback address).
//
// operation_count, tool_count and warning_count are derived integers, not
// configuration keys: warning messages themselves are never echoed, only their
// count is recorded.
func buildStartupRecord(cfg *config.Config, level platformlog.Level, operationCount, toolCount, warningCount int) (map[string]any, string) {
	record := map[string]any{
		"ts":    redact.Value("ts", time.Now().UTC().Format(time.RFC3339Nano)),
		"level": redact.Value("level", level.String()),
		"event": startupEvent,
	}

	warning := ""
	for _, field := range cfg.EffectiveLog() {
		if field.Name == nonLoopbackWarningField {
			if field.Value == "" {
				continue
			}
			warning = field.Value
		}
		record[field.Name] = redact.Value(field.Name, field.Value)
	}

	record["operation_count"] = operationCount
	record["tool_count"] = toolCount
	record["warning_count"] = warningCount
	return record, warning
}

// buildWarningRecord assembles the R-12 warning line. It is written directly to
// the JSON writer, so it is emitted even when log_level is "error".
func buildWarningRecord(cfg *config.Config) map[string]any {
	return map[string]any{
		"ts":             redact.Value("ts", time.Now().UTC().Format(time.RFC3339Nano)),
		"level":          "warn",
		"event":          startupWarningEvent,
		"warning":        redact.Value("warning", config.NonLoopbackWarningText),
		"listen_address": redact.Value("listen_address", cfg.ListenAddress),
	}
}

// registerHandler mounts one endpoint, converting a stdlib pattern panic (for
// example an invalid wildcard in an operator-supplied path) into an assembly
// error. The pattern itself is never echoed.
func registerHandler(mux *http.ServeMux, pattern string, handler http.Handler) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = errors.New("assembly error: endpoint path cannot be registered")
		}
	}()
	mux.Handle(pattern, handler)
	return nil
}

// fatal writes one redacted "fatal: ..." line to stderr and returns exit code 1.
func fatal(stderr io.Writer, err error) int {
	message := "unknown error"
	if err != nil {
		message = err.Error()
	}
	_, _ = fmt.Fprintf(stderr, "fatal: %s\n", redact.Error(message))
	return 1
}
