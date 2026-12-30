package control

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/engine"
	"github.com/Coff0xc/sahara/internal/investigation"
	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/siteprocess"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/traffic"
)

const Version = "3.0.1"

var ErrAlreadyServed = errors.New("control server has already been served")

type terminalSample struct {
	seen    time.Time
	metrics TerminalMetrics
}

type Server struct {
	management       managementRepository
	reviewer         reviewWorker
	library          indicatorLibrary
	learner          learningWorker
	swarm            swarmManager
	sceneBusySince   atomic.Int64
	regionalReview   *regional.ReviewAuthority
	regionalActivity *regional.ActivityAuthority
	Config           config.Config
	Store            *store.Store
	Registry         *nodes.Registry
	Investigation    *investigation.Investigation
	Engine           *engine.Engine
	Notifications    *notify.Manager
	Broker           *llm.Broker
	Handler          http.Handler

	caseSigningKey        ed25519.PrivateKey
	sourceContext         sourceContextLookup
	operatorSessions      operator.Sessions
	sso                   *staffsso.Client
	operatorLogins        *delivery.RateLimiter
	fleetLimit            *delivery.RateLimiter
	operatorGlobal        *delivery.RateLimiter
	operatorChecks        chan struct{}
	gate                  *api.Gate
	limiter               *delivery.RateLimiter
	ingressLimiter        *delivery.RateLimiter
	narratives            narrativeFlights
	timeline              atomic.Pointer[timelinePage]
	authFailed            atomic.Uint64
	storageFailures       atomic.Uint64
	investigationFailures atomic.Uint64
	narrativeFailures     atomic.Uint64
	storageCanceled       atomic.Uint64
	storageTimedOut       atomic.Uint64
	replicaRefusals       atomic.Uint64
	requests              atomic.Uint64
	throttled             atomic.Uint64
	lifecycleCapacity     atomic.Uint64
	eventCapacity         atomic.Uint64
	retentionPruneRuns    atomic.Uint64
	retentionPruneErrors  atomic.Uint64
	retentionPruneNanos   atomic.Uint64
	retentionPruneBatches atomic.Uint64
	retentionPruneRows    atomic.Uint64
	retentionReconciled   atomic.Uint64
	retentionBudgetStops  atomic.Uint64
	correlationVerified   atomic.Uint64
	correlationFallback   atomic.Uint64
	correlationMismatch   atomic.Uint64
	telemetryMeter        ingressMeter
	flow                  flowMeter
	queues                map[string]queueSample
	listenerSamples       map[string]listenerSample
	protocolSamples       map[string]protocolSample
	topologySamples       map[string]topologySample
	agentDeadSamples      map[string]agentDeadSample
	agentRejections       agentRejectionCache
	controlTraffic        traffic.Meter
	terminals             map[string]terminalSample
	workflows             map[string]workflowSample
	ScenarioProject       string
	ManagedLocal          bool
	terminalMu            sync.Mutex

	lifecycleMu       sync.Mutex
	httpServer        *http.Server
	certificate       certificateWindow
	served            bool
	maintenanceCancel context.CancelFunc
}

func New(ctx context.Context, cfg config.Config) (*Server, error) {
	proxies, requiredProxies, err := api.ParseProxyConfiguration(cfg.TrustedProxyCIDRs, cfg.ManagedProxyCIDRs, cfg.RequiredProxyCIDRs)
	if err != nil {
		return nil, err
	}
	if err := cfg.RequireSecrets("control"); err != nil {
		return nil, err
	}
	contextEnabled := cfg.GeoIPCountryDB != "" || cfg.GeoIPASNDB != "" || cfg.SourceIndicatorsFile != ""
	if (cfg.NotificationMailFile != "" || cfg.NotificationHandoffFile != "") && sourcecontext.Managed(cfg.StateDir) {
		return nil, errors.New("private notification profiles require a standalone control directory")
	}
	if contextEnabled && sourcecontext.Managed(cfg.StateDir) {
		return nil, errors.New("offline source context requires a standalone control directory")
	}
	var sso *staffsso.Client
	if cfg.RequireOperatorOIDC && (cfg.OperatorOIDCFile == "" || cfg.NodeID != "" || sourcecontext.Managed(cfg.StateDir)) {
		return nil, staffsso.ErrSettings
	}
	if cfg.OperatorOIDCFile != "" {
		if cfg.ControlTLSCert == "" || cfg.ControlTLSKey == "" {
			return nil, staffsso.ErrSettings
		}
		settings, err := staffsso.Load(cfg.OperatorOIDCFile)
		if err != nil {
			return nil, err
		}
		sso = staffsso.New(settings)
		if cfg.RequireOperatorOIDC {
			cert, validity, err := controlTLS(cfg.ControlTLSCert, cfg.ControlTLSKey)
			if err != nil || operatorOriginTLS(sso, cert, validity) != nil {
				return nil, errLoginCertificate
			}
			if _, err := os.Lstat(filepath.Join(cfg.StateDir, "control.db")); err != nil {
				return nil, errLoginUnverified
			}
		}
	}
	var signingKey ed25519.PrivateKey
	if cfg.CaseSigningKeyFile != "" {
		seed, err := casework.ReadKey(cfg.CaseSigningKeyFile, ed25519.SeedSize)
		if err != nil {
			return nil, fmt.Errorf("case signing seed: %w", err)
		}
		signingKey = ed25519.NewKeyFromSeed(seed)
	}
	database, err := store.OpenWriter(ctx, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey, cfg.RecoveryReplica)
	if err != nil {
		return nil, err
	}
	registry, err := nodes.New(database, cfg.MaxNodes)
	if err != nil {
		database.Close()
		return nil, err
	}
	scene := persona.FromSettings(cfg.PrivacyKey, cfg.AuditKey, cfg.PersonaSeed, cfg.SSHPort, cfg.HTTPPort)
	project := ""
	if file := os.Getenv("TRAP_AIDECOY_GATEWAY"); file != "" {
		gateway, err := scenario.LoadGateway(file)
		if err != nil {
			database.Close()
			return nil, err
		}
		project = gateway.Spec.ID
		scene = scene.WithProject(project)
	}
	broker := llm.New(cfg, database)
	if err := broker.Validate(); err != nil {
		database.Close()
		return nil, err
	}
	notifications, err := notify.New(database, cfg.WebhookAllowedCIDRs)
	if err != nil {
		database.Close()
		return nil, err
	}
	if cfg.NotificationPerMinute > 0 {
		notifications.PerMinute = cfg.NotificationPerMinute
	}
	if err := notifications.ConfigureMail(ctx, cfg.NotificationMailFile); err != nil {
		database.Close()
		return nil, err
	}
	if err := notifications.ConfigureHandoffs(ctx, cfg.NotificationHandoffFile); err != nil {
		database.Close()
		return nil, err
	}
	value := &Server{Notifications: notifications,
		telemetryMeter: newIngressMeter(ctx),
		flow:           flowMeter{pending: flowSample{From: time.Now().Unix()}},
		Config:         cfg, Store: database, Registry: registry,
		ScenarioProject: project,
		Investigation:   investigation.NewWithSourceGuard(database, registry, cfg.PrivacyKey),
		Engine:          &engine.Engine{Store: database, MaxEvents: cfg.MaxEvents, Persona: scene},
		Broker:          broker,
		caseSigningKey:  signingKey,
		sso:             sso,
		operatorLogins:  delivery.NewRateLimiter(10),
		fleetLimit:      delivery.NewRateLimiter(30),
		operatorGlobal:  delivery.NewRateLimiter(60),
		operatorChecks:  make(chan struct{}, 2),
		gate:            api.NewGate(128),
		limiter:         delivery.NewRateLimiter(maxInt(cfg.RequestsPerMinute*4, 240)),
		ingressLimiter:  delivery.NewRateLimiter(maxInt(cfg.RequestsPerMinute*4, 240) * maxInt(cfg.MaxNodes, 1)),
		terminals:       map[string]terminalSample{},
		workflows:       map[string]workflowSample{},
	}
	if err := value.Store.CheckSharedTenantBinding(ctx, cfg.EnterpriseSite); err != nil {
		value.Close()
		return nil, err
	}
	if err := value.applyOperatorLogin(ctx); err != nil {
		value.Close()
		return nil, err
	}
	if contextEnabled {
		value.sourceContext = sourcecontext.OpenReferences(cfg.StateDir,
			sourcecontext.Reference{File: cfg.GeoIPCountryDB, SHA256: cfg.GeoIPCountrySHA256},
			sourcecontext.Reference{File: cfg.GeoIPASNDB, SHA256: cfg.GeoIPASNSHA256},
			cfg.SourceIndicatorsFile, cfg.SourceIndicatorsSHA256)
	}
	if err := value.loadSwarm(ctx); err != nil {
		value.Close()
		return nil, err
	}
	if err := value.initReviews(ctx); err != nil {
		value.Close()
		return nil, err
	}
	if err := value.initLibrary(ctx); err != nil {
		value.Close()
		return nil, err
	}
	if err := value.initLearning(ctx); err != nil {
		value.Close()
		return nil, err
	}
	if err := value.openRegionalReview(ctx); err != nil {
		value.Close()
		return nil, err
	}
	if err := value.openRegionalActivity(ctx); err != nil {
		value.Close()
		return nil, err
	}
	value.buildHandler(proxies, requiredProxies)
	return value, nil
}

func (value *Server) Close() error {
	if value.sourceContext != nil {
		value.sourceContext.Close()
	}
	value.Notifications.Close()
	value.flushIngress()
	var err error
	if value.regionalActivity != nil {
		err = value.regionalActivity.Close()
	}
	if value.regionalReview != nil {
		err = errors.Join(err, value.regionalReview.Close())
	}
	return errors.Join(err, value.Store.Close())
}

// Serve exposes the control API with bounded HTTP resources and shuts down
// cleanly when the supplied context is canceled. A Server instance accepts one
// Serve call so that duplicate goroutines cannot race over the same database.
func (value *Server) Serve(ctx context.Context, address string) error {
	value.lifecycleMu.Lock()
	if value.served {
		value.lifecycleMu.Unlock()
		return ErrAlreadyServed
	}
	tlsConfig, validity, err := controlTLS(value.Config.ControlTLSCert, value.Config.ControlTLSKey)
	if err == nil && value.Config.RequireOperatorOIDC {
		err = operatorOriginTLS(value.sso, tlsConfig, validity)
	}
	if err != nil {
		value.lifecycleMu.Unlock()
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		value.lifecycleMu.Unlock()
		return err
	}
	listener, err = siteprocess.Bind(ctx, listener)
	if err != nil {
		value.lifecycleMu.Unlock()
		return err
	}
	listener = value.controlTraffic.Listener("control", listener)
	server := &http.Server{
		Handler:           value.Handler,
		ConnState:         traffic.HTTPState,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}
	maintenanceCtx, maintenanceCancel := context.WithCancel(ctx)
	value.served = true
	value.certificate = validity
	value.httpServer = server
	value.maintenanceCancel = maintenanceCancel
	value.lifecycleMu.Unlock()

	waitBackground := value.startBackground(maintenanceCtx)
	serverErr := make(chan error, 1)
	go func() {
		defer listener.Close() // ServeTLS can fail before taking ownership.
		var serveErr error
		if tlsConfig != nil {
			serveErr = server.ServeTLS(listener, "", "")
		} else {
			serveErr = server.Serve(listener)
		}
		serverErr <- serveErr
	}()

	var result error
	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		result = value.Shutdown(shutdownCtx)
	}
	maintenanceCancel()
	waitBackground()
	value.lifecycleMu.Lock()
	value.maintenanceCancel = nil
	value.lifecycleMu.Unlock()
	return result
}

// Both a standalone listener and a shared tenant listener own the same
// normal control workers. Wait for every worker before closing its store.
func (value *Server) startBackground(ctx context.Context) func() {
	notificationsDone := value.Notifications.Start(ctx)
	maintenanceDone := make(chan struct{})
	go func() {
		defer close(maintenanceDone)
		value.maintenance(ctx)
	}()
	reviewDone := make(chan struct{})
	go value.reviewLoop(ctx, reviewDone)
	sceneDone := make(chan struct{})
	go value.sceneLoop(ctx, sceneDone)
	libraryDone := make(chan struct{})
	go value.libraryLoop(ctx, libraryDone)
	learningDone := make(chan struct{})
	go value.learningLoop(ctx, learningDone)
	return func() {
		<-notificationsDone
		<-maintenanceDone
		<-reviewDone
		<-sceneDone
		<-libraryDone
		<-learningDone
	}
}

// Shutdown stops accepting requests and waits for active handlers. Database
// close remains a separate operation delegated to the process owner.
func (value *Server) Shutdown(ctx context.Context) error {
	value.lifecycleMu.Lock()
	server := value.httpServer
	cancel := value.maintenanceCancel
	value.lifecycleMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if server == nil {
		return nil
	}
	err := server.Shutdown(ctx)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (value *Server) buildHandler(proxies, requiredProxies api.TrustedProxies) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", value.health)
	mux.HandleFunc("GET /readyz", value.ready)
	value.operatorRoutes(mux)
	value.oidcRoutes(mux)
	value.evidenceApprovalRoutes(mux)
	mux.Handle("GET /api/v1/health", value.integration(serviceaccount.Monitor, value.operationalHealth))
	mux.Handle("GET /metrics", value.integration(serviceaccount.Monitor, value.metrics))

	mux.Handle("POST /internal/v1/interact", value.node(http.HandlerFunc(value.interact)))
	mux.Handle("POST /internal/v2/activity", value.node(http.HandlerFunc(value.ingestEnterpriseActivity)))
	mux.Handle("POST /internal/v1/heartbeat", value.node(http.HandlerFunc(value.heartbeat)))
	mux.Handle("GET /internal/v1/policy", value.node(http.HandlerFunc(value.nodePolicy)))
	mux.Handle("GET /internal/v1/directives", value.node(http.HandlerFunc(value.directives)))
	mux.Handle("POST /internal/v1/agent-actions", value.node(http.HandlerFunc(value.recordAgentAction)))
	mux.Handle("POST /internal/v1/agent-actions/preflight", value.node(http.HandlerFunc(value.preflightAgentAction)))
	mux.Handle("POST /internal/v1/delivery", value.node(http.HandlerFunc(value.recordDelivery)))
	mux.Handle("POST /internal/v1/swarm/read-results", value.node(http.HandlerFunc(value.recordSwarmReads)))

	mux.Handle("GET /api/v1/overview", value.admin(http.HandlerFunc(value.overview)))
	mux.Handle(assistantModelRoute, value.admin(http.HandlerFunc(value.assistantModel)))
	mux.Handle(assistantReasonRoute, value.admin(http.HandlerFunc(value.assistantReason)))
	mux.Handle("POST /api/v1/training", value.admin(http.HandlerFunc(value.training)))
	mux.Handle("GET /api/v1/telemetry", value.admin(http.HandlerFunc(value.telemetry)))
	mux.Handle("POST /api/v1/telemetry/aggregate", value.admin(http.HandlerFunc(value.aggregateTelemetry)))
	value.caseRoutes(mux)
	value.regressionRoutes(mux)
	value.caseAssignmentRoutes(mux)
	value.eventSearchRoutes(mux)
	value.opsReportRoutes(mux)
	value.externalObservationRoutes(mux)
	mux.Handle("GET /api/v1/workflow-timeline", value.admin(http.HandlerFunc(value.workflowTimeline)))
	mux.Handle("GET /api/v1/sessions", value.admin(http.HandlerFunc(value.sessions)))
	mux.Handle("GET /api/v1/sessions/{session_id}", value.admin(http.HandlerFunc(value.session)))
	mux.Handle(sessionPathRoute, value.admin(http.HandlerFunc(value.sessionPath)))
	mux.Handle("GET /api/v1/events/{event_id}/chain", value.admin(http.HandlerFunc(value.credentialChain)))
	mux.Handle("GET /api/v1/gateway/rules", value.admin(http.HandlerFunc(value.listGatewayRules)))
	mux.Handle("POST /api/v1/gateway/rules", value.admin(http.HandlerFunc(value.saveGatewayRule)))
	mux.Handle("DELETE /api/v1/gateway/rules/{id}", value.admin(http.HandlerFunc(value.deleteGatewayRule)))
	mux.Handle("GET /api/v1/gateway/decisions", value.admin(http.HandlerFunc(value.gatewayDecisions)))
	mux.Handle("GET /api/v1/sessions/{session_id}/analysis", value.admin(http.HandlerFunc(value.analysis)))
	mux.Handle(workflowReplayRoute, value.admin(http.HandlerFunc(value.workflowReplay)))
	mux.Handle("POST /api/v1/sessions/{session_id}/source-identity", value.admin(http.HandlerFunc(value.sourceIdentity)))
	mux.Handle("POST /api/v1/sessions/{session_id}/evidence", value.admin(http.HandlerFunc(value.evidence)))
	mux.Handle("POST /api/v1/sessions/{session_id}/report", value.admin(http.HandlerFunc(value.report)))
	mux.Handle("POST /api/v1/sessions/{session_id}/containment", value.admin(http.HandlerFunc(value.contain)))
	mux.Handle("DELETE /api/v1/sessions/{session_id}/containment", value.admin(http.HandlerFunc(value.release)))
	mux.Handle("GET /api/v1/alerts", value.admin(http.HandlerFunc(value.alerts)))
	mux.Handle("PATCH /api/v1/alerts/{alert_id}", value.admin(http.HandlerFunc(value.alert)))
	mux.Handle("GET /api/v1/policy", value.admin(http.HandlerFunc(value.policy)))
	mux.Handle("PUT /api/v1/policy", value.admin(http.HandlerFunc(value.changePolicy)))
	mux.Handle("GET /api/v1/nodes", value.admin(http.HandlerFunc(value.listNodes)))
	mux.Handle("POST /api/v1/automation/learning", value.admin(http.HandlerFunc(value.changeLearning)))
	mux.Handle("POST /api/v1/automation/library", value.admin(http.HandlerFunc(value.changeLibrary)))
	mux.Handle("GET /api/v1/automation", value.admin(http.HandlerFunc(value.reviewStatus)))
	mux.Handle("POST /api/v1/automation/feedback", value.admin(http.HandlerFunc(value.reviewFeedback)))
	mux.Handle("POST /api/v1/automation/compare", value.admin(http.HandlerFunc(value.compareReviewTasks)))
	mux.Handle("POST /api/v1/automation/advisory", value.admin(http.HandlerFunc(value.assessAdvisory)))
	mux.Handle("PUT /api/v1/automation", value.admin(http.HandlerFunc(value.saveReviewRule)))
	mux.Handle(manualReviewRoute, value.admin(http.HandlerFunc(value.manualReview)))
	value.enterprisePolicyRoutes(mux)
	mux.Handle(dutyRead, value.namedOperator(http.HandlerFunc(value.enterpriseDuty)))
	mux.Handle(dutyWrite, value.namedOperator(http.HandlerFunc(value.enterpriseDuty)))
	mux.Handle(overviewRoute, value.namedOperator(http.HandlerFunc(value.enterpriseOverview)))
	mux.Handle(reviewPlacementRoute, value.namedOperator(http.HandlerFunc(value.placementRelease)))
	mux.Handle(publishPlacementRoute, value.namedOperator(http.HandlerFunc(value.placementRelease)))
	mux.Handle("GET /api/v1/enterprise/events/{event_id}", value.admin(http.HandlerFunc(value.enterpriseEvent)))
	mux.Handle(activityAuthorizationRoute, value.namedOperator(http.HandlerFunc(value.authorizeEnterpriseActivity)))
	mux.Handle("POST /api/v1/enterprise/plan/preview", value.admin(http.HandlerFunc(value.enterprisePlanPreview)))
	mux.Handle("GET /api/v1/enterprise/inventory", value.admin(http.HandlerFunc(value.enterpriseInventory)))
	mux.Handle("POST /api/v1/enterprise/inventory/preview", value.admin(http.HandlerFunc(value.enterpriseInventory)))
	mux.Handle("PUT /api/v1/enterprise/inventory", value.admin(http.HandlerFunc(value.enterpriseInventory)))
	mux.Handle("GET /api/v1/swarm", value.admin(http.HandlerFunc(value.swarmStatus)))
	mux.Handle(swarmAdviceRoute, value.admin(http.HandlerFunc(value.swarmAdvice)))
	mux.Handle(sceneReadRoute, value.admin(http.HandlerFunc(value.scenes)))
	mux.Handle(sceneWriteRoute, value.admin(http.HandlerFunc(value.scenes)))
	mux.Handle(sceneGenerateRoute, value.admin(http.HandlerFunc(value.scenes)))
	mux.Handle("PUT /api/v1/swarm", value.admin(http.HandlerFunc(value.publishSwarm)))
	mux.Handle("GET /api/v1/site-topology", value.admin(http.HandlerFunc(value.siteTopology)))
	mux.Handle("POST /api/v1/nodes", value.admin(http.HandlerFunc(value.createNode)))
	mux.Handle(nodeLabelReadRoute, value.namedOperator(http.HandlerFunc(value.nodeLabel)))
	mux.Handle(nodeLabelWriteRoute, value.namedOperator(http.HandlerFunc(value.nodeLabel)))
	for _, action := range []string{"prepare", "activate", "status", "witness", "recover"} {
		mux.Handle("POST /api/v1/fleet/"+action, value.admin(http.HandlerFunc(value.fleetOperation)))
	}
	mux.Handle("POST /api/v1/nodes/{node_id}/credentials", value.admin(http.HandlerFunc(value.rotateNode)))
	mux.Handle("POST /api/v1/nodes/{node_id}/evidence-key", value.admin(http.HandlerFunc(value.rotateNodeEvidenceKey)))
	mux.Handle("DELETE /api/v1/nodes/{node_id}/credentials", value.admin(http.HandlerFunc(value.revokeNode)))
	mux.Handle("GET /api/v1/nodes/{node_id}/policy", value.admin(http.HandlerFunc(value.nodePolicyAdmin)))
	mux.Handle("PUT /api/v1/nodes/{node_id}/policy", value.admin(http.HandlerFunc(value.changeNodePolicy)))
	mux.Handle("DELETE /api/v1/nodes/{node_id}/policy", value.admin(http.HandlerFunc(value.resetNodePolicy)))
	mux.Handle("GET /api/v1/events/export", value.admin(http.HandlerFunc(value.exportEvents)))
	mux.Handle("GET /api/v1/events/siem", value.integration(serviceaccount.SIEM, value.exportSIEM))
	mux.Handle("GET /api/v1/agent-baselines", value.admin(http.HandlerFunc(value.listAgentBaselines)))
	mux.Handle("PUT /api/v1/agent-baselines/{agent_id}", value.admin(http.HandlerFunc(value.changeAgentBaseline)))
	mux.Handle("PUT /api/v1/agent-baselines/refs/{agent_ref}", value.admin(http.HandlerFunc(value.changeAgentBaselineByRef)))
	mux.Handle("GET /api/v1/agent-events", value.admin(http.HandlerFunc(value.listAgentEvents)))
	mux.Handle("POST /api/v1/agent-events/{event_id}/evidence", value.admin(http.HandlerFunc(value.agentEventEvidence)))
	mux.Handle("GET /api/v1/audit", value.admin(http.HandlerFunc(value.audit)))
	value.operationsRoutes(mux)
	value.scenarioDeploymentRoutes(mux)
	mux.Handle(simulationRoute, value.admin(http.HandlerFunc(value.simulationStatus)))
	value.sourceRulesRoutes(mux)
	mux.Handle("GET /api/v1/activity-groups", value.admin(http.HandlerFunc(value.activityGroups)))
	value.sshLifecycleRoutes(mux)
	value.aiDecoyRoutes(mux)
	value.aiTrialRoutes(mux)
	mux.Handle("POST /api/v1/ai-trials/fact-review", value.admin(http.HandlerFunc(value.reviewFactTrace)))
	mux.Handle("POST /api/v1/ai-trials/fact-benchmark", value.admin(http.HandlerFunc(value.runFactBenchmark)))
	mux.HandleFunc("GET /", value.index)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", uiHandler()))

	value.Handler = api.SecureHeaders(proxies.WrapRequired(value.bounded(mux), requiredProxies))
}

func (value *Server) bounded(next *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		value.requests.Add(1)
		if request.URL.Path != "/healthz" && request.URL.Path != "/readyz" && !isStatic(request.URL.Path) {
			limiter := value.limiter
			if strings.HasPrefix(request.URL.Path, "/internal/") {
				// Ingress proxies share a TCP peer. Apply fleet-sized abuse protection
				// here and isolate each authenticated node's allowance below.
				limiter = value.ingressLimiter
			}
			if !limiter.Allow(api.Peer(request) + ":" + request.URL.Path) {
				value.throttled.Add(1)
				value.controlTraffic.Limit("control")
				writer.Header().Set("Retry-After", "60")
				api.Error(writer, http.StatusTooManyRequests, "rate_limited")
				return
			}
		}
		timeout := 18 * time.Second
		if request.Method == http.MethodPost {
			_, route := next.Handler(request)
			switch route {
			case manualReviewRoute, assistantReasonRoute, swarmAdviceRoute, sceneGenerateRoute:
				// Keep the ordinary listener limits for all other routes. This
				// also covers tenant listeners, after the host has been selected.
				timeout = max(timeout, value.Config.ReviewCallTimeout()+10*time.Second)
				if err := http.NewResponseController(writer).SetWriteDeadline(time.Now().Add(timeout + 5*time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
					api.Error(writer, http.StatusServiceUnavailable, "write_deadline_unavailable")
					return
				}
			}
		}
		ctx, cancel := context.WithTimeout(request.Context(), timeout)
		defer cancel()
		value.gate.Wrap(next).ServeHTTP(writer, request.WithContext(ctx))
	})
}

func (value *Server) admin(next http.Handler) http.Handler {
	named := value.namedOperator(next)
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if value.Config.RequireOperatorOIDC {
			named.ServeHTTP(writer, request)
			return
		}
		token, valid := api.BearerToken(request)
		if valid && operator.IsSession(token) && !api.TokenEqual(token, value.Config.AdminToken) {
			named.ServeHTTP(writer, request)
			return
		}
		if !valid || len(request.Header.Values("Authorization")) != 1 || !api.TokenEqual(token, value.Config.AdminToken) {
			value.authFailed.Add(1)
			writer.Header().Set("WWW-Authenticate", "Bearer")
			api.Error(writer, http.StatusUnauthorized, "unauthorized")
			return
		}
		ctx := store.WithActor(request.Context(), "legacy:admin", "admin", "")
		if !value.enterpriseLegacyAllowed(writer, request.WithContext(ctx)) {
			return
		}
		if value.Config.RequireEvidenceApproval {
			resource, _ := scopeForEvidence(request)
			if resource != "" || request.Pattern == "POST /api/v1/sessions/{session_id}/report" {
				if err := value.operatorAudit(ctx, "operator_denied", request.Pattern); err != nil {
					value.storageError(writer, err)
					return
				}
				api.Error(writer, http.StatusForbidden, "named_evidence_required")
				return
			}
		}
		next.ServeHTTP(writer, request.WithContext(ctx))
	})
}

func (value *Server) node(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		token, ok := api.BearerToken(request)
		if !ok {
			value.authFailed.Add(1)
			writer.Header().Set("WWW-Authenticate", "Bearer")
			api.Error(writer, http.StatusUnauthorized, "unauthorized")
			return
		}
		identity, found, err := value.Registry.Authenticate(request.Context(), token)
		if err != nil {
			value.storageError(writer, err)
			return
		}
		if found {
			if !value.allowNodeRequest(writer, request, identity.ID) {
				return
			}
			request = request.WithContext(withIdentity(request.Context(), identity))
			next.ServeHTTP(writer, request)
			return
		}
		if value.Config.AllowLegacy && api.TokenEqual(token, value.Config.SensorToken) {
			if !value.allowNodeRequest(writer, request, "legacy:"+api.Peer(request)) {
				return
			}
			next.ServeHTTP(writer, request)
			return
		}
		value.authFailed.Add(1)
		api.Error(writer, http.StatusUnauthorized, "unauthorized")
	})
}

func (value *Server) allowNodeRequest(writer http.ResponseWriter, request *http.Request, nodeID string) bool {
	if value.limiter.Allow("node:" + nodeID + ":" + request.URL.Path) {
		return true
	}
	value.throttled.Add(1)
	writer.Header().Set("Retry-After", "60")
	api.Error(writer, http.StatusTooManyRequests, "rate_limited")
	return false
}

func (value *Server) maintenance(ctx context.Context) {
	if value.Config.RetentionArchiveRequired {
		slog.Warn("retention_archive_required", "component", "control", "automatic_prune", false)
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := value.sampleCapacity(ctx, now); err != nil && ctx.Err() == nil {
				slog.Warn("capacity sample unavailable")
			}
			value.maintenanceTick(ctx, now)
		}
	}
}

const (
	maintenanceRetentionRows    = 2048
	maintenanceRetentionBatches = 32
	maintenanceRetentionBudget  = 30 * time.Second
)

func (value *Server) maintenanceTick(ctx context.Context, now time.Time) {
	// Clock reviews are short-lived hints kept only in RAM. Their lifetime
	// is independent of the site's archive policy for accepted evidence.
	value.agentRejections.sweep(now)
	if value.Config.RetentionArchiveRequired {
		return
	}
	started := time.Now()
	budget, cancel := context.WithTimeout(ctx, maintenanceRetentionBudget)
	result, err := value.Store.PruneOnline(budget, now, value.Config.RetentionDays, maintenanceRetentionRows, maintenanceRetentionBatches)
	cancel()
	value.retentionPruneNanos.Add(uint64(time.Since(started)))
	value.retentionPruneRuns.Add(1)
	value.retentionPruneBatches.Add(uint64(result.Batches))
	value.retentionPruneRows.Add(uint64(result.RemovedRows))
	value.retentionReconciled.Add(uint64(result.Reconciled))
	// Earlier confirmed transactions remain valid even if a later batch
	// is interrupted or fails verification. Their audit receipts persist.
	value.flow.pruned.Add(result.RemovedEvents)
	if err != nil {
		value.retentionPruneErrors.Add(1)
		slog.Error("maintenance_failed", "component", "control", "error_class", "storage")
	} else if !result.Complete {
		value.retentionBudgetStops.Add(1)
	}
	value.maintainExternalObservations(ctx, now)
}

func (value *Server) storageInterrupted(err error) bool {
	// A canceled context (for example, a tab closing during a read) does
	// not establish that the underlying store is unavailable. Keep the
	// existing retryable response and never imply whether a write committed.
	// Only unwrap single errors. Joined errors can also carry a store fault.
	cause := err
	for inner := errors.Unwrap(cause); inner != nil; inner = errors.Unwrap(cause) {
		cause = inner
	}
	switch cause {
	case context.Canceled:
		value.storageCanceled.Add(1)
	case context.DeadlineExceeded:
		value.storageTimedOut.Add(1)
	default:
		return false
	}
	return true
}

func (value *Server) storageError(writer http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrEvidenceApproval) {
		api.Error(writer, http.StatusForbidden, "evidence_approval_required")
		return
	}
	if errors.Is(err, store.ErrWriteQueueFull) {
		writer.Header().Set("Retry-After", "1")
		api.Error(writer, http.StatusServiceUnavailable, "write_queue_full")
		return
	}
	if value.storageInterrupted(err) {
		api.Error(writer, http.StatusServiceUnavailable, "storage_interrupted")
		return
	}
	value.storageFailures.Add(1)
	if errors.Is(err, store.ErrReplica) {
		count := value.replicaRefusals.Add(1)
		if count&(count-1) == 0 {
			slog.Warn("control_replica_unavailable", "component", "control", "refusals", count)
		}
		writeReplicaUnavailable(writer)
		return
	}
	slog.Error("storage_unavailable", "component", "control")
	api.Error(writer, http.StatusServiceUnavailable, "storage_unavailable")
}

func maxInt(left, right int) int {
	return int(math.Max(float64(left), float64(right)))
}
