// 唯一组合根：加载并校验 v0.1/v0.2 配置，连接 PostgreSQL（幂等迁移），装配 Ent
// 仓储与各管理用例，注入 REST 执行器、日志 sink 与关联 ID 供应商，把管理 UI、
// 管理 JSON API、/healthz 与多 Server MCP handler 挂到同一 mux，启动 HTTP 服务
// 并处理优雅关闭；本文件定义进程级退出码语义。
// 装配顺序与失败语义见 module-interfaces-v0.2.md §1.2：任一步失败即启动失败，
// 不退化为内存状态（NFR-0210-3/AC-0210-6）。

// Command gateway is the API2MCP Gateway composition root.
//
// It is the only place that imports the management use cases, the persistence
// adapter, the MCP runtime, the REST adapter and the execution-log sink
// together. Every behaviour lives in internal/**, so this file only loads and
// validates configuration, assembles the object graph, mounts the HTTP
// handlers and runs the server until SIGINT/SIGTERM (ADR-0002 /
// module-interfaces-v0.2.md §1.2).
//
// Boundary rules honoured here:
//   - management use cases and MCP/REST/logging implementations never import
//     each other; only this composition root wires them together.
//   - Configuration is validated exactly once by platform/config; this file
//     adds no second validation layer.
//   - Startup, warning and error output is redacted through platform/redact
//     and never contains unknown configuration keys, URL user-info, credentials
//     or stacks (T-0101-5, R-07/R-12).
//
// v0.2 wiring (CR-V02-0007, module-interfaces-v0.2.md §1.2): config →
// PostgreSQL connect → idempotent migration → Ent repositories/UoW →
// management use cases → shared REST executor/sink/correlation → mux mount
// (web UI + admin JSON API + health + path-routed MCP servers) → serve.
package main

import (
	"context"
	"database/sql"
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

	entruntime "entgo.io/ent/dialect/sql"
	_ "github.com/lib/pq"

	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/internal/adapter/httpapi"
	adapterlog "github.com/api2mcp/gateway/internal/adapter/logging"
	"github.com/api2mcp/gateway/internal/adapter/mcp"
	"github.com/api2mcp/gateway/internal/adapter/openapi"
	pent "github.com/api2mcp/gateway/internal/adapter/persistence/ent"
	"github.com/api2mcp/gateway/internal/adapter/rest"
	"github.com/api2mcp/gateway/internal/adapter/web"
	"github.com/api2mcp/gateway/internal/application/adminauth"
	"github.com/api2mcp/gateway/internal/application/adminquery"
	"github.com/api2mcp/gateway/internal/application/audit"
	"github.com/api2mcp/gateway/internal/application/browsing"
	"github.com/api2mcp/gateway/internal/application/clientauth"
	"github.com/api2mcp/gateway/internal/application/credential"
	"github.com/api2mcp/gateway/internal/application/design"
	"github.com/api2mcp/gateway/internal/application/importpipeline"
	"github.com/api2mcp/gateway/internal/application/mapping"
	"github.com/api2mcp/gateway/internal/application/migration"
	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/publish"
	"github.com/api2mcp/gateway/internal/application/ratelimit"
	"github.com/api2mcp/gateway/internal/application/rbac"
	"github.com/api2mcp/gateway/internal/application/schemaconv"
	"github.com/api2mcp/gateway/internal/application/servermgmt"
	"github.com/api2mcp/gateway/internal/application/service"
	"github.com/api2mcp/gateway/internal/application/testworkbench"
	"github.com/api2mcp/gateway/internal/application/toolcall"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/clock"
	"github.com/api2mcp/gateway/internal/platform/config"
	"github.com/api2mcp/gateway/internal/platform/correlation"
	platformcrypto "github.com/api2mcp/gateway/internal/platform/crypto"
	"github.com/api2mcp/gateway/internal/platform/jwtverify"
	platformlog "github.com/api2mcp/gateway/internal/platform/logging"
	"github.com/api2mcp/gateway/internal/platform/ratelimitstore"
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
	// skipV03 disables the v0.3 static JWT / master-key fail-fast gate. It is
	// used only by v0.1/v0.2 regression tests that do not exercise v0.3.
	skipV03 bool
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

	// 1b. v0.3 fail-fast gate: master key + static JWT config are validated
	//     before any database work. Missing/invalid material fails startup
	//     (ADR-0028, jwt-static-v0.3.md §2).
	var v03 *config.V03Config
	var cipher *platformcrypto.Cipher
	if !opts.skipV03 {
		loaded, err := config.LoadV03(ctx, configPath)
		if err != nil {
			return fatal(stderr, err)
		}
		v03 = loaded
		if v03.CredentialMasterKey != nil {
			c, err := platformcrypto.NewCipher(v03.CredentialMasterKey)
			if err != nil {
				return fatal(stderr, fmt.Errorf("%s: credential master key is invalid", config.CodeInvalidConfig))
			}
			cipher = c
		}
	}
	_ = cipher

	// 2. Local-only import chain: import -> extract -> convert -> summary.
	//    The startup spec (spec_file_path) seeds the v0.1 compatibility catalog;
	//    management-created services/Specs persist through PostgreSQL instead.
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

	// 4. REST adapter as ports.ToolExecutor. The v0.1 executor is bound to the
	//    startup upstream_base_url; v0.2 management calls execute through the
	//    multi-server use case, which passes each Tool's own service BaseURL in
	//    the execution request (the executor asserts destination per request).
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

	// 6. v0.2 persistence: connect PostgreSQL, apply the idempotent migration
	//    and assemble the Ent repository bundle. Any failure is a startup
	//    failure (NFR-0210-3); the process never degrades to memory state.
	client, err := openEntClient(cfg)
	if err != nil {
		return fatal(stderr, err)
	}
	defer func() { _ = client.Close() }()
	if err := pent.MigrateIfEnabled(ctx, cfg.MigrateOnStart, client); err != nil {
		return fatal(stderr, err)
	}
	repos := pent.NewRepositories(client)
	uow := pent.NewUnitOfWork(client)

	// 6b. v0.3 startup migration: permission/role seeds, bootstrap
	//     administrator (only when the DB has none), v0.2 default ToolPolicy
	//     generation, then the fixed migration-default warning
	//     (T-V03-07 / REQ-0301-3, REQ-0307-10).
	var migrationPolicyCount int
	if v03 != nil {
		auditWriter, err := audit.NewWriter(repos.AuditEvents, audit.Options{
			Redactor: redact.Containment{},
			Clock:    clock.System{},
		})
		if err != nil {
			return fatal(stderr, err)
		}
		migrator, err := migration.New(uow, migration.Options{
			BootstrapUsername: v03.BootstrapAdminUsername,
			BootstrapPassword: v03.BootstrapAdminPassword,
			Clock:             clock.System{},
			PasswordHasher:    &argon2Hasher{params: argon2ParamsFrom(v03)},
			Audit:             auditWriter,
		})
		if err != nil {
			return fatal(stderr, err)
		}
		result, err := migrator.Run(ctx)
		if err != nil {
			return fatal(stderr, err)
		}
		migrationPolicyCount = result.MigrationPolicyCount
	}

	// 7. Management use cases (module-interfaces-v0.2.md §1.2). Each factory
	//    validates its own dependencies; a failure is an assembly error.
	specService, err := service.NewUseCase(repos, importerAdapter(importer, importLimits), service.WithOperationLog(sink))
	if err != nil {
		return fatal(stderr, err)
	}
	browsingUseCase, err := browsing.NewUseCase(repos)
	if err != nil {
		return fatal(stderr, err)
	}
	serverMgmt, err := servermgmt.NewUseCase(repos, servermgmt.WithOperationLog(sink))
	if err != nil {
		return fatal(stderr, err)
	}
	adminUseCase, err := adminquery.NewUseCase(repos)
	if err != nil {
		return fatal(stderr, err)
	}
	designUseCase := design.NewUseCase(uow)
	mappingUseCase := mapping.NewUseCase(uow, mapping.WithOperationLog(sink))
	publishUseCase := publish.NewUseCase(uow, publish.WithOperationLog(sink))
	if v03 != nil {
		if w := auditWriterFor(repos); w != nil {
			// tool.published is security-critical: written inside the publish
			// transaction and rolled back on audit failure (T-V03-14).
			publishUseCase = publish.NewUseCase(uow, publish.WithOperationLog(sink), publish.WithAudit(w))
		}
	}

	// 7b. v0.3 management use cases (T-V03-15). They are wired only when the
	//     v0.3 configuration loaded; otherwise the admin API keeps its legacy
	//     v0.2 behavior without the default-protection middleware.
	var adminAuthUC *adminauth.UseCase
	var rbacUC *rbac.UseCase
	var clientAuthUC *clientauth.UseCase
	var credentialUC *credential.UseCase
	var policyUC *policy.UseCase
	var ratelimitUC *ratelimit.UseCase
	var auditReader *audit.Reader
	var v03Hasher *argon2Hasher
	if v03 != nil {
		v03Hasher = &argon2Hasher{params: argon2ParamsFrom(v03)}
		systemClock := clock.System{}
		v03Audit := auditWriterFor(repos)
		if v03Audit == nil {
			return fatal(stderr, errors.New("assembly error: v0.3 audit writer is unavailable"))
		}
		adminVerifier, err := jwtverify.NewVerifier(v03.AdminJWT, true)
		if err != nil {
			return fatal(stderr, fmt.Errorf("%s: admin_jwt config is invalid", config.CodeInvalidConfig))
		}
		clientVerifier, err := jwtverify.NewVerifier(v03.ClientJWT, false)
		if err != nil {
			return fatal(stderr, fmt.Errorf("%s: client_jwt config is invalid", config.CodeInvalidConfig))
		}
		adminAuthUC, err = adminauth.New(adminauth.Options{
			Repository:     repos,
			PasswordHasher: v03Hasher,
			Signer: adminauth.NewTokenSigner(adminauth.NewTokenSignerOption{
				SignFunc: func(signCtx context.Context, subject string, ver int64) (adminauth.SignedToken, error) {
					token, expiresIn, signErr := signAdminJWT(adminVerifier, v03.AdminJWTTTLSeconds, subject, ver)
					return adminauth.SignedToken{Token: token, ExpiresIn: expiresIn}, signErr
				},
				VerifyFunc: func(verifyCtx context.Context, rawToken string) (ports.TokenClaims, error) {
					return verifyAdminJWT(adminVerifier, rawToken)
				},
			}),
			Limiter: adminauth.NewFailureLimiter(adminauth.FailureLimiterOptions{
				Clock:            systemClock,
				AccountThreshold: v03.LoginAccountFailThreshold,
				AccountWindow:    time.Duration(v03.LoginAccountWindowSeconds) * time.Second,
				AccountLock:      time.Duration(v03.LoginAccountLockSeconds) * time.Second,
				IPThreshold:      v03.LoginIPFailThreshold,
				IPWindow:         time.Duration(v03.LoginIPWindowSeconds) * time.Second,
				IPBackoff:        time.Duration(v03.LoginIPBackoffSeconds) * time.Second,
			}),
			Audit:             v03Audit,
			Clock:             systemClock,
			AbsoluteTTL:       time.Duration(v03.SessionAbsoluteSeconds) * time.Second,
			IdleTTL:           time.Duration(v03.SessionIdleSeconds) * time.Second,
			SessionCookieName: v03.SessionCookieName,
			CSRFCookieName:    v03.CSRFCookieName,
			CSRFHeaderName:    v03.CSRFHeaderName,
		})
		if err != nil {
			return fatal(stderr, err)
		}
		rbacUC, err = rbac.New(rbac.Options{
			Repository: repos, Hasher: v03Hasher, Audit: v03Audit, Clock: systemClock,
			Sessions: sessionInvalidator{sessions: repos.AdminSessions},
		})
		if err != nil {
			return fatal(stderr, err)
		}
		clientAuthUC, err = clientauth.New(clientauth.Options{
			Repository: repos,
			JWT:        clientJWTVerifier{v: clientVerifier},
			Limiter: clientauth.NewFailureLimiter(systemClock, v03.APIKeyFailThreshold,
				time.Duration(v03.APIKeyFailWindowSecond)*time.Second,
				time.Duration(v03.APIKeyFailBackoffSecs)*time.Second),
			Audit: v03Audit, Clock: systemClock,
		})
		if err != nil {
			return fatal(stderr, err)
		}
		if cipher != nil {
			credentialUC, err = credential.New(credential.Options{
				Repository: repos, Cipher: cipher, Audit: v03Audit, Clock: systemClock,
			})
			if err != nil {
				return fatal(stderr, err)
			}
		}
		policyUC, err = policy.New(policy.Options{
			Policies: repos.ToolPolicies, Roles: repos.Roles, Clients: repos.Clients,
			Audit: v03Audit, Clock: systemClock,
		})
		if err != nil {
			return fatal(stderr, err)
		}
		counter := ratelimitstore.New(func() time.Time { return systemClock.Now() })
		ratelimitUC, err = ratelimit.New(ratelimit.Options{
			Counter: counter, Audit: v03Audit, Clock: systemClock,
			DefaultLimit: v03.DefaultRateLimitPerMinute,
			Window:       time.Duration(v03.RateLimitWindowSeconds) * time.Second,
		})
		if err != nil {
			return fatal(stderr, err)
		}
		w, err := audit.NewWriter(repos.AuditEvents, audit.Options{Redactor: redact.Containment{}, Clock: systemClock})
		if err != nil {
			return fatal(stderr, err)
		}
		auditReader, err = audit.NewReader(repos.AuditEvents, w, systemClock)
		if err != nil {
			return fatal(stderr, err)
		}
	}

	// 8. Multi-server runtime (REQ-0208/0209): the shared production call
	//    chain plus the test-workbench caller, both over the same repositories
	//    and executor/sink/correlation as the v0.1 catalog path.
	serverUseCase, err := toolcall.NewServerUseCase(repos, executor, sink, correlation.Supplier{})
	if err != nil {
		return fatal(stderr, err)
	}
	// v0.3 runtime credential injection: only wired when the master key is
	// available (cipher != nil). Without it, an active credential fails closed
	// with CREDENTIAL_UNAVAILABLE rather than being silently omitted.
	if cipher != nil {
		credentialUseCase, err := credential.New(credential.Options{
			Repository: repos,
			Cipher:     cipher,
			Audit:      auditWriterFor(repos),
			Clock:      clock.System{},
		})
		if err != nil {
			return fatal(stderr, err)
		}
		serverUseCase.SetCredentialResolver(credentialUseCase)
	}
	workbench, err := testworkbench.NewUseCase(repos, serverUseCase, ports.NoopAuthorizationPolicy{})
	if err != nil {
		return fatal(stderr, err)
	}
	// v0.3 runtime chain: policy ①-④ + rate limit ⑤ shared by the MCP
	// transport surface and the test workbench (T-V03-17). workbenchV03Gate
	// is nil in legacy (v0.2-only) assembly.
	var workbenchV03Gate func(ctx context.Context, draftID, adminUserID, sourceIP, correlationID string) error
	if ratelimitUC != nil && policyUC != nil {
		serverUseCase.SetV03Runtime(&toolcall.V03Runtime{Policy: policyUC, RateLimit: ratelimitUC})
		workbenchV03Gate = func(ctx context.Context, draftID, adminUserID, sourceIP, correlationID string) error {
			return v03TestbenchGate(ctx, testbenchGateDeps{
				Tools: repos.Tools, Servers: repos.Servers, Specs: repos.Specs, Services: repos.Services,
				Policy: policyUC, RateLimit: ratelimitUC,
			}, draftID, adminUserID, sourceIP, correlationID)
		}
	}

	// 9. Transport handlers. health keeps its v0.1 contract; the MCP handler
	//    is the path-routed multi-server variant (A2-ARCH-03); the management
	//    JSON API and the embedded admin UI share the same mux and port.
	health, err := mcp.NewHealth(cfg.HealthEndpoint)
	if err != nil {
		return fatal(stderr, err)
	}
	router, err := mcp.NewRouter(repos)
	if err != nil {
		return fatal(stderr, err)
	}
	var mcpServer *mcp.Server
	if clientAuthUC != nil {
		// v0.3 MCP surface: HTTP-layer Client authentication, the single
		// error contract and tools/list destructiveHint (T-V03-16).
		mcpServer, err = mcp.NewV03MultiServerServer(router, serverUseCase, clientAuthUC, cfg.MCPMaxRequestBytes)
	} else {
		mcpServer, err = mcp.NewMultiServerServer(router, serverUseCase, cfg.MCPMaxRequestBytes)
	}
	if err != nil {
		return fatal(stderr, err)
	}
	adminAPI := httpapi.NewAPI(httpapi.Dependencies{
		Services:  specService,
		Browsing:  browsingUseCase,
		Servers:   serverMgmt,
		Admin:     adminUseCase,
		Design:    designUseCase,
		Mapping:   mappingUseCase,
		Publish:   publishUseCase,
		Workbench: workbench,
		// v0.3 management surfaces: wired only when the v0.3 configuration
		// loaded; otherwise the legacy v0.2 middleware-less behavior holds.
		AdminAuth:          adminAuthRoutes(adminAuthUC),
		RBAC:               rbacRoutes(rbacUC),
		ClientAuth:         clientAuthRoutes(clientAuthUC),
		Credentials:        credentialRoutes(credentialUC),
		Policies:           policyRoutes(policyUC),
		Audit:              auditRoutes(auditReader),
		ServiceCredentials: serviceCredentialRoutes(specService),
		Testbench: func(ctx context.Context, draftID, adminUserID, sourceIP, correlationID string) error {
			if workbenchV03Gate == nil {
				return nil
			}
			return workbenchV03Gate(ctx, draftID, adminUserID, sourceIP, correlationID)
		},
		BasePath:     cfg.APIBasePath,
		MaxBodyBytes: cfg.AdminMaxRequestBytes,
	})
	uiHandler, err := web.NewHandler(cfg.UIBasePath)
	if err != nil {
		return fatal(stderr, err)
	}

	// 10. Duplicate endpoints are an assembly error caught before mux.Handle,
	//     which panics on a repeated pattern.
	if cfg.MCPEndpoint == cfg.HealthEndpoint {
		return fatal(stderr, errors.New("assembly error: mcp_endpoint and health_endpoint must be different"))
	}
	if err := checkReservedPathCollisions(cfg, adminAPI.BasePath(), uiHandler.BasePath()); err != nil {
		return fatal(stderr, err)
	}

	mux := http.NewServeMux()
	// The multi-server MCP handler resolves any persisted Server endpoint by
	// path, so it is mounted as the fallback under the configured prefix.
	if err := registerHandler(mux, cfg.MCPPathPrefix+"/", mcpServer.Handler()); err != nil {
		return fatal(stderr, err)
	}
	if err := registerHandler(mux, health.Path(), health.Handler()); err != nil {
		return fatal(stderr, err)
	}
	if err := registerHandler(mux, cfg.APIBasePath+"/", adminAPI.Routes()); err != nil {
		return fatal(stderr, err)
	}
	if err := registerHandler(mux, uiHandler.BasePath()+"/", uiHandler.Routes()); err != nil {
		return fatal(stderr, err)
	}
	if err := registerHandler(mux, "/assets/", uiHandler.Routes()); err != nil {
		return fatal(stderr, err)
	}
	if err := registerHandler(mux, "/", uiHandler.Routes()); err != nil {
		return fatal(stderr, err)
	}

	// 11. Bind the configured address.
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

	// 12. Startup records: one info line with every effective configuration
	//     item (each redacted, database_url masked), then the fixed warning
	//     line for a non-loopback address regardless of the configured log
	//     level.
	startup, warning := buildStartupRecord(cfg, level, len(outcome.Operations), catalog.Len(), len(warnings))
	_ = jsonWriter.Write(startup)
	warningSink := platformlog.NewWarningSink(jsonWriter)
	if !opts.skipV03 {
		// v0.3 fixed warnings are written regardless of log_level
		// (config-logging-v0.3.md §1, ADR-0028). The v0.2 "no auth" wording is
		// replaced by the authentication-without-TLS wording.
		_, _ = warningSink.EmitNonLoopback(cfg, time.Now().UTC())
		_, _ = warningSink.EmitMigrationDefault(migrationPolicyCount, time.Now().UTC())
	} else if warning != "" {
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
		_, _ = fmt.Fprintf(stderr, "All configuration items can also be supplied through API2MCP_* environment variables.\n\n")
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

// sessionInvalidator adapts the repository session revoke to
// rbac.SessionInvalidator (T-V03-15 composition root).
type sessionInvalidator struct{ sessions ports.AdminSessionRepository }

// InvalidateAllSessions revokes every server-side session of the user.
func (s sessionInvalidator) InvalidateAllSessions(ctx context.Context, adminUserID string) error {
	return s.sessions.RevokeAllForUser(ctx, adminUserID)
}

// clientJWTVerifier adapts jwtverify.Verifier to clientauth.JWTVerifier.
type clientJWTVerifier struct{ v *jwtverify.Verifier }

// Verify validates a raw client JWT and maps claims to ports.TokenClaims.
func (f clientJWTVerifier) Verify(_ context.Context, rawToken string) (ports.TokenClaims, error) {
	claims, err := f.v.Verify(rawToken)
	if err != nil {
		return ports.TokenClaims{}, err
	}
	return ports.TokenClaims{
		Issuer:    claims.Issuer,
		Audience:  claims.Audience,
		Subject:   claims.Subject,
		KeyID:     claims.KeyID,
		ExpiresAt: claims.ExpiresAt,
		NotBefore: claims.NotBefore,
	}, nil
}

// signAdminJWT signs an administrator JWT with the configured static config
// and TTL, returning the token and the remaining seconds.
func signAdminJWT(v *jwtverify.Verifier, ttlSeconds int, subject string, ver int64) (string, int, error) {
	now := time.Now().UTC()
	token, err := v.Signing(jwtverify.SigningOptions{
		Subject:   subject,
		Version:   ver,
		IssuedAt:  now,
		ExpiresAt: now.Add(time.Duration(ttlSeconds) * time.Second),
	})
	if err != nil {
		return "", 0, err
	}
	return token, ttlSeconds, nil
}

// verifyAdminJWT validates a raw admin JWT and maps claims to ports.TokenClaims.
func verifyAdminJWT(v *jwtverify.Verifier, rawToken string) (ports.TokenClaims, error) {
	claims, err := v.Verify(rawToken)
	if err != nil {
		return ports.TokenClaims{}, err
	}
	return ports.TokenClaims{
		Issuer:    claims.Issuer,
		Audience:  claims.Audience,
		Subject:   claims.Subject,
		KeyID:     claims.KeyID,
		Version:   claims.Version,
		ExpiresAt: claims.ExpiresAt,
		NotBefore: claims.NotBefore,
	}, nil
}

// adapter types for the httpapi route interfaces; nil-safe so a partially
// wired composition root keeps the legacy v0.2 behavior.
func adminAuthRoutes(uc *adminauth.UseCase) httpapi.AdminAuthRoutes {
	if uc == nil {
		return nil
	}
	return uc
}

func rbacRoutes(uc *rbac.UseCase) httpapi.RBACRoutes {
	if uc == nil {
		return nil
	}
	return uc
}

func clientAuthRoutes(uc *clientauth.UseCase) httpapi.ClientAuthRoutes {
	if uc == nil {
		return nil
	}
	return uc
}

func credentialRoutes(uc *credential.UseCase) httpapi.CredentialRoutes {
	if uc == nil {
		return nil
	}
	return uc
}

func policyRoutes(uc *policy.UseCase) httpapi.PolicyRoutes {
	if uc == nil {
		return nil
	}
	return uc
}

func auditRoutes(r *audit.Reader) httpapi.AuditRoutes {
	if r == nil {
		return nil
	}
	return r
}

func serviceCredentialRoutes(uc *service.UseCase) httpapi.ServiceCredentialRoutes {
	return uc
}

// auditWriterFor builds the insert-only audit writer for v0.3 subsystems.
func auditWriterFor(repos ports.Repositories) ports.AuditWriter {
	w, err := audit.NewWriter(repos.AuditEvents, audit.Options{Redactor: redact.Containment{}, Clock: clock.System{}})
	if err != nil {
		return nil
	}
	return w
}

// argon2Hasher adapts platform/crypto Argon2id to ports.PasswordHasher.
type argon2Hasher struct {
	params platformcrypto.Argon2Params
}

// Hash derives an Argon2id encoded hash.
func (h *argon2Hasher) Hash(_ context.Context, password string) (string, error) {
	return platformcrypto.HashPassword(password, h.params)
}

// Verify checks a password against an Argon2id encoded hash.
func (h *argon2Hasher) Verify(_ context.Context, encodedHash, password string) (bool, error) {
	return platformcrypto.VerifyPassword(encodedHash, password)
}

// argon2ParamsFrom maps validated v0.3 configuration to Argon2id parameters.
func argon2ParamsFrom(v *config.V03Config) platformcrypto.Argon2Params {
	if v == nil {
		return platformcrypto.DefaultArgon2Params()
	}
	return platformcrypto.Argon2Params{
		MemoryKiB:   v.Argon2MemoryKiB,
		Iterations:  v.Argon2Iterations,
		Parallelism: v.Argon2Parallelism,
	}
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

// buildWarningRecord assembles the fixed warning line for the skipV03 legacy
// path. v0.3 uses logging.WarningSink (warnings_v03.go); the marker and text
// are the v0.3 contract values (config-logging-v0.3.md §1/§2).
const warningMarker = config.WarningNonLoopbackAuthNoTLS

func buildWarningRecord(cfg *config.Config) map[string]any {
	return map[string]any{
		"ts":             redact.Value("ts", time.Now().UTC().Format(time.RFC3339Nano)),
		"level":          "warn",
		"event":          startupWarningEvent,
		"warning":        warningMarker,
		"message":        redact.Value("message", config.NonLoopbackAuthNoTLSWarningText),
		"listen_address": redact.Value("listen_address", cfg.ListenAddress),
	}
}

// openEntClient connects to PostgreSQL through database/sql + lib/pq and wraps
// the handle into an Ent client. The configured pool and connect-timeout
// limits (config-v0.2.md §3) are applied before any query runs; the DSN itself
// is never logged (EffectiveLog already masks it).
func openEntClient(cfg *config.Config) (*generated.Client, error) {
	if cfg == nil {
		return nil, errors.New("assembly error: configuration is missing")
	}
	db, err := sql.Open("postgres", cfg.DatabaseURL)
	if err != nil {
		// sql.Open only validates the driver/DSN shape; error text never
		// contains the credential because lib/pq does not echo the DSN.
		return nil, fmt.Errorf("%s: database_url is not usable: %w", config.CodeInvalidConfig, err)
	}
	db.SetMaxOpenConns(cfg.DBMaxConns)
	db.SetMaxIdleConns(cfg.DBMaxConns)
	db.SetConnMaxLifetime(0)
	if cfg.DBConnectTimeout > 0 {
		db.SetConnMaxIdleTime(cfg.DBConnectTimeout)
	}
	// Fail fast when the server is unreachable: one bounded ping instead of
	// the first failing query deep inside a management call.
	pingCtx, cancel := context.WithTimeout(context.Background(), cfg.DBConnectTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("%s: database is unreachable: %s", config.CodeInvalidConfig, redact.Error(err.Error()))
	}
	drv := entruntime.OpenDB(dialectPostgres, db)
	return generated.NewClient(generated.Driver(drv)), nil
}

// dialectPostgres is the Ent dialect name for PostgreSQL (lib/pq driver).
const dialectPostgres = "postgres"

// importerAdapter adapts the local OpenAPI importer to the service use case's
// SpecImporter port so spec imports stay local-only and bounded.
func importerAdapter(adapter *openapi.Adapter, limits openapi.ImportLimits) service.SpecImporter {
	return service.SpecImporterFunc(func(ctx context.Context, path string, serviceLimits service.SpecImportLimits) (*domain.SpecDocument, error) {
		effective := limits
		if serviceLimits.MaxBytes > 0 {
			effective.MaxBytes = serviceLimits.MaxBytes
		}
		if serviceLimits.MaxDepth > 0 {
			effective.MaxDepth = serviceLimits.MaxDepth
		}
		if serviceLimits.MaxNodes > 0 {
			effective.MaxNodes = serviceLimits.MaxNodes
		}
		return adapter.Import(ctx, path, effective)
	})
}

// checkReservedPathCollisions rejects a configuration whose fixed endpoints
// collide with each other or with the reserved path set (config-v0.2.md §7,
// servermgmt RESERVED_PATHS). Only the local configuration is inspected here;
// per-Server endpoint conflicts are validated by the servermgmt use case.
func checkReservedPathCollisions(cfg *config.Config, apiBasePath, uiBasePath string) error {
	reserved := map[string]string{
		"/healthz": "health_endpoint",
		"/api/v1":  "api_base_path",
		"/ui":      "ui_base_path",
		"/assets":  "reserved static assets path",
		"/mcp":     "mcp_path_prefix",
	}
	paths := []struct {
		path  string
		field string
	}{
		{cfg.HealthEndpoint, "health_endpoint"},
		{apiBasePath, "api_base_path"},
		{uiBasePath, "ui_base_path"},
		{cfg.MCPPathPrefix, "mcp_path_prefix"},
	}
	for _, entry := range paths {
		for reservedPath, origin := range reserved {
			if entry.path == reservedPath && entry.field != origin {
				return fmt.Errorf("assembly error: %s collides with the reserved path %s", entry.field, reservedPath)
			}
		}
	}
	return nil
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
