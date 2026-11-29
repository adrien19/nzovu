package webui

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	clusterstore "github.com/adrien19/nzovu/cmd/nzovu/web-ui/cluster"
	"github.com/adrien19/nzovu/cmd/nzovu/web-ui/handlers"
	"github.com/adrien19/nzovu/internal/runtimeenv"
	"github.com/adrien19/nzovu/pkg/log"
)

//go:embed templates/* static/*
var content embed.FS

// UIServer serves the Nzovu web-UI.
type UIServer struct {
	templates         *template.Template
	store             *clusterstore.Store
	logger            *log.Logger
	server            *http.Server
	publicOrigin      normalizedOrigin
	hasPublicOrigin   bool
	trustProxyHeaders bool
	auth              uiAuthConfig
	tls               uiTLSConfig
	allowedHosts      map[requestHost]struct{}
}

type uiAuthConfig struct {
	enabled  bool
	username string
	password string
}

type uiTLSConfig struct {
	enabled     bool
	certificate tls.Certificate
}

func (c uiTLSConfig) serverConfig() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{c.certificate},
	}
}

// NewUIServer creates a new UIServer, parses templates, and seeds the cluster store.
func NewUIServer(grpcAddr string, skipSSL bool, logger *log.Logger) (*UIServer, error) {
	tlsConfig, err := uiTLSConfigFromEnvironment()
	if err != nil {
		return nil, err
	}

	tmpl := template.New("").Funcs(templateFuncs())

	tmpl, err = tmpl.ParseFS(
		content,
		"templates/layouts/*.gohtml",
		"templates/partials/*.gohtml",
		"templates/pages/*.gohtml",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to parse templates: %w", err)
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("locate UI configuration: %w", err)
	}
	storePath, err := clusterConfigPath(configDir)
	if err != nil {
		return nil, err
	}
	store := clusterstore.NewStore(storePath)
	if err := store.Load(); err != nil {
		return nil, fmt.Errorf("load cluster store: %w", err)
	}
	store.Seed("Local", grpcAddr, skipSSL)

	var (
		publicOrigin    normalizedOrigin
		hasPublicOrigin bool
	)
	if rawPublicOrigin := strings.TrimSpace(runtimeenv.Get("NZOVU_UI_PUBLIC_ORIGIN")); rawPublicOrigin != "" {
		parsedOrigin, err := parseOrigin(rawPublicOrigin)
		if err != nil {
			return nil, fmt.Errorf("invalid NZOVU_UI_PUBLIC_ORIGIN: %w", err)
		}
		publicOrigin = parsedOrigin
		hasPublicOrigin = true
	}
	if !hasPublicOrigin {
		logger.Warn("NZOVU_UI_PUBLIC_ORIGIN is not set; all UI mutation requests will be rejected with 403")
	}

	trustProxyHeaders, err := runtimeenv.Bool("NZOVU_UI_TRUST_PROXY_HEADERS", false)
	if err != nil {
		return nil, err
	}
	authEnabled, err := runtimeenv.Bool("NZOVU_UI_AUTH_ENABLED", false)
	if err != nil {
		return nil, err
	}
	auth := uiAuthConfig{
		enabled:  authEnabled,
		username: runtimeenv.Get("NZOVU_UI_AUTH_USERNAME"),
		password: runtimeenv.Get("NZOVU_UI_AUTH_PASSWORD"),
	}
	if auth.enabled && (auth.username == "" || auth.password == "") {
		return nil, fmt.Errorf("web UI authentication enabled but username or password is missing")
	}

	return &UIServer{
		templates:         tmpl,
		store:             store,
		logger:            logger,
		publicOrigin:      publicOrigin,
		hasPublicOrigin:   hasPublicOrigin,
		trustProxyHeaders: trustProxyHeaders,
		auth:              auth,
		tls:               tlsConfig,
	}, nil
}

func clusterConfigPath(configDir string) (string, error) {
	current := filepath.Join(configDir, "nzovu", "web-ui-clusters.json")
	if _, err := os.Stat(current); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect cluster configuration: %w", err)
	}

	return current, nil
}

func uiTLSConfigFromEnvironment() (uiTLSConfig, error) {
	certFile := strings.TrimSpace(runtimeenv.Get("NZOVU_UI_TLS_CERT_FILE"))
	keyFile := strings.TrimSpace(runtimeenv.Get("NZOVU_UI_TLS_KEY_FILE"))
	if (certFile == "") != (keyFile == "") {
		return uiTLSConfig{}, fmt.Errorf("web UI TLS certificate and key must be configured together")
	}
	if certFile == "" {
		return uiTLSConfig{}, nil
	}

	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return uiTLSConfig{}, fmt.Errorf("load web UI TLS certificate: %w", err)
	}
	return uiTLSConfig{enabled: true, certificate: certificate}, nil
}

// Start registers routes and starts the HTTP server.
func (s *UIServer) Start(addr string) error {
	if err := validateUIListenAddress(addr, s.tls.enabled, s.auth.enabled); err != nil {
		return err
	}

	s.allowedHosts = allowedRequestHosts(addr, s.publicOrigin, s.hasPublicOrigin)
	handler, err := s.httpHandler()
	if err != nil {
		return err
	}

	s.server = s.newHTTPServer(addr, handler)
	if s.tls.enabled {
		s.server.TLSConfig = s.tls.serverConfig()
		return s.server.ListenAndServeTLS("", "")
	}

	return s.server.ListenAndServe()
}

func (s *UIServer) newHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      0,
		IdleTimeout:       60 * time.Second,
	}
}

func validateUIListenAddress(addr string, tlsEnabled, authEnabled bool) error {
	if !isLoopbackListenAddress(addr) && (!tlsEnabled || !authEnabled) {
		return fmt.Errorf("web UI TLS and authentication are required when binding to a non-loopback address")
	}
	return nil
}

// URLScheme returns the transport scheme used by the UI listener.
func (s *UIServer) URLScheme() string {
	if s.tls.enabled {
		return "https"
	}
	return "http"
}

func (s *UIServer) httpHandler() (http.Handler, error) {
	mux := http.NewServeMux()

	// Static assets from the embedded filesystem
	staticFS, err := fs.Sub(content, "static")
	if err != nil {
		return nil, fmt.Errorf("failed to create static sub-fs: %w", err)
	}
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))

	// Handlers
	dashboard := handlers.NewDashboardHandler(s.templates, s.store, s.logger)
	queues := handlers.NewQueuesHandler(s.templates, s.store, s.logger)
	workers := handlers.NewWorkersHandler(s.templates, s.store, s.logger)
	leaseMonitor := handlers.NewLeaseMonitorHandler(s.templates, s.store, s.logger)
	schedules := handlers.NewSchedulesHandler(s.templates, s.store, s.logger)
	schemas := handlers.NewSchemasHandler(s.templates, s.store, s.logger)
	settings := handlers.NewSettingsHandler(s.templates, s.store, s.logger)
	protectMutation := s.protectMutationRoute

	// Console pages
	mux.HandleFunc("GET /", dashboard.Index)
	mux.HandleFunc("GET /queues", queues.List)
	mux.HandleFunc("GET /queues/new", queues.New)
	mux.HandleFunc("GET /queues/{name}", queues.Detail)
	mux.HandleFunc("GET /queues/{name}/messages", queues.MessageDetail)
	mux.HandleFunc("GET /queues/{name}/messages/new", queues.NewMessage)
	mux.HandleFunc("GET /queues/{name}/messages/bulk", queues.NewBulkMessages)
	mux.HandleFunc("POST /queues/{name}/requeue-all", protectMutation(queues.RequeueAll))
	mux.HandleFunc("POST /queues/{name}/purge", protectMutation(queues.Purge))
	mux.HandleFunc("POST /queues/{name}/delete", protectMutation(queues.Delete))
	mux.HandleFunc("POST /api/queues/{name}/messages/{messageId}/cancel", protectMutation(queues.CancelMessage))
	mux.HandleFunc("POST /api/queues/{name}/messages/{messageId}/requeue", protectMutation(queues.RequeueMessage))
	mux.HandleFunc("POST /api/queues/{name}/messages/{messageId}/dlq-delete", protectMutation(queues.DeleteDLQMessage))
	mux.HandleFunc("GET /workers", workers.List)
	mux.HandleFunc("GET /lease-monitor", leaseMonitor.List)
	mux.HandleFunc("GET /schedules", schedules.List)
	mux.HandleFunc("GET /schedules/new", schedules.New)
	mux.HandleFunc("GET /schedules/{id}", schedules.Detail)
	mux.HandleFunc("GET /schemas", schemas.List)
	mux.HandleFunc("GET /schemas/new", schemas.New)
	mux.HandleFunc("GET /schemas/{schemaId}", schemas.Detail)

	// HTMX / API endpoints
	mux.HandleFunc("POST /api/queues/create", protectMutation(queues.Create))
	mux.HandleFunc("POST /api/queues/{name}/messages", protectMutation(queues.PostMessage))
	mux.HandleFunc("POST /api/queues/{name}/messages/bulk", protectMutation(queues.PostBulkMessages))
	mux.HandleFunc("POST /api/queues/{name}/messages/validate", protectMutation(queues.ValidateMessage))
	mux.HandleFunc("POST /api/schedules/create", protectMutation(schedules.Create))
	mux.HandleFunc("POST /api/schedules/calendar/validate", protectMutation(schedules.ValidateCalendar))
	mux.HandleFunc("POST /api/schedules/calendar/preview", protectMutation(schedules.PreviewCalendar))
	mux.HandleFunc("POST /api/schedules/toggle", protectMutation(schedules.Toggle))
	mux.HandleFunc("DELETE /api/schedules/{id}", protectMutation(schedules.Delete))
	mux.HandleFunc("POST /api/schemas/register", protectMutation(schemas.Create))
	mux.HandleFunc("POST /api/schemas/{schemaId}/validate", protectMutation(schemas.Validate))
	mux.HandleFunc("POST /api/schemas/{schemaId}/versions/{version}/delete", protectMutation(schemas.Delete))
	mux.HandleFunc("POST /api/schemas/{schemaId}/deactivate", protectMutation(schemas.DeactivateAll))
	mux.HandleFunc("GET /fragments/live-overview", dashboard.LiveOverview)
	mux.HandleFunc("GET /fragments/dashboard-stats", dashboard.DashboardStats)
	mux.HandleFunc("GET /fragments/lease-table", leaseMonitor.Table)

	// Settings
	mux.HandleFunc("GET /settings/clusters", settings.Clusters)
	mux.HandleFunc("GET /settings/clusters/new", settings.ClusterNew)
	mux.HandleFunc("GET /settings/clusters/{slug}", settings.ClusterDetail)
	mux.HandleFunc("POST /api/clusters", protectMutation(settings.ClusterCreate))
	mux.HandleFunc("POST /api/clusters/{slug}", protectMutation(settings.ClusterUpdate))
	mux.HandleFunc("POST /api/clusters/{slug}/switch", protectMutation(settings.ClusterSwitch))
	mux.HandleFunc("POST /api/clusters/{slug}/delete", protectMutation(settings.ClusterDelete))
	mux.HandleFunc("GET /settings/members", settings.Members)
	mux.HandleFunc("GET /settings/members/{slug}", settings.MemberDetail)
	mux.HandleFunc("GET /settings/groups", settings.Groups)
	mux.HandleFunc("GET /settings/groups/{slug}", settings.GroupDetail)
	mux.HandleFunc("GET /settings/sso", settings.SSO)
	mux.HandleFunc("GET /settings/audit-log", settings.AuditLog)
	mux.HandleFunc("GET /settings/integrations", settings.Integrations)
	mux.HandleFunc("GET /settings/public-api-keys", settings.APIKeys)
	mux.HandleFunc("GET /settings/profile", settings.Profile)
	mux.HandleFunc("GET /settings/", settings.Placeholder)

	// Health check
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write([]byte("OK")); err != nil {
			s.logger.Error("Failed to write health check response", "error", err)
		}
	})

	return uiSecurityHeaders(s.tls.enabled, hostAllowlistMiddleware(s.allowedHosts, s.trustProxyHeaders, s.logger, uiAuthMiddleware(s.auth, mux))), nil
}

type requestHost struct {
	Host string
	Port string
}

// allowedRequestHosts lists the hosts the UI answers to. After DNS rebinding a
// browser sends the attacker's hostname, so answering only known hosts keeps a
// malicious site from reading an unauthenticated loopback UI.
func allowedRequestHosts(addr string, publicOrigin normalizedOrigin, hasPublicOrigin bool) map[requestHost]struct{} {
	hosts := make(map[requestHost]struct{})
	if hasPublicOrigin {
		hosts[requestHost{Host: publicOrigin.Host, Port: publicOrigin.Port}] = struct{}{}
	}
	if isLoopbackListenAddress(addr) {
		if _, port, err := net.SplitHostPort(addr); err == nil && port != "" && port != "0" {
			for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
				hosts[requestHost{Host: host, Port: port}] = struct{}{}
			}
		}
	}
	return hosts
}

// hostAllowlistMiddleware rejects requests for unknown hosts. Without a public
// origin, a non-loopback bind has no allowlist and relies on the mandatory
// authentication instead.
func hostAllowlistMiddleware(allowed map[requestHost]struct{}, trustProxyHeaders bool, logger *log.Logger, next http.Handler) http.Handler {
	if len(allowed) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		target, err := requestTargetOrigin(r, trustProxyHeaders)
		if err == nil {
			if _, ok := allowed[requestHost{Host: target.Host, Port: target.Port}]; ok {
				next.ServeHTTP(w, r)
				return
			}
		}
		logger.WarnWithFields("Rejected request for unrecognized host", "host", r.Host, "path", r.URL.Path)
		http.Error(w, "Misdirected Request", http.StatusMisdirectedRequest)
	})
}

func isLoopbackListenAddress(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func uiAuthMiddleware(config uiAuthConfig, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !config.enabled || r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}

		username, password, ok := r.BasicAuth()
		authorized := ok && len(username) == len(config.username) && len(password) == len(config.password) &&
			subtle.ConstantTimeCompare([]byte(username), []byte(config.username)) == 1 &&
			subtle.ConstantTimeCompare([]byte(password), []byte(config.password)) == 1
		if !authorized {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("WWW-Authenticate", `Basic realm="Nzovu", charset="UTF-8"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}

		next.ServeHTTP(w, r)
	})
}

const uiContentSecurityPolicy = "default-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'; img-src 'self' data:; font-src 'self'; script-src 'self' 'sha256-IUOv9nmQrfTDlLJauGABujh0XbcvcUmLJX6WZmaEdzc='; style-src 'self'; connect-src 'self'"

func uiSecurityHeaders(tlsEnabled bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", uiContentSecurityPolicy)
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if tlsEnabled {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// Stop gracefully shuts down the server and closes all cluster clients.
func (s *UIServer) Stop(ctx context.Context) error {
	if s.server != nil {
		if err := s.server.Shutdown(ctx); err != nil {
			return err
		}
	}
	s.store.CloseAll()
	return nil
}

// templateFuncs returns template functions available to all gohtml templates.
func templateFuncs() template.FuncMap {
	return template.FuncMap{
		"statusClass": handlers.StatusClass,
		"statusTone":  handlers.StatusTone,
		"json":        handlers.ToJSON,
		"join":        strings.Join,
		"lower":       strings.ToLower,
		"formatTime": func(t time.Time) string {
			return t.Format("2006-01-02 15:04:05")
		},
		"derefTime": func(t *time.Time) time.Time {
			if t == nil {
				return time.Time{}
			}
			return *t
		},
		"formatDuration": func(d time.Duration) string {
			if d < time.Minute {
				return fmt.Sprintf("%ds", int(d.Seconds()))
			}
			if d < time.Hour {
				return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
			}
			return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
		},
		"add": func(a, b int) int { return a + b },
		"sub": func(a, b int) int { return a - b },
		// domID sanitizes a string for safe use in HTML id attributes and CSS selectors
		// by replacing any character that is not alphanumeric or a hyphen with a hyphen.
		"domID": func(s string) string {
			var b strings.Builder
			for _, r := range s {
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
					b.WriteRune(r)
				} else {
					b.WriteRune('-')
				}
			}
			return b.String()
		},
	}
}

func (s *UIServer) protectMutationRoute(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := validateMutationOrigin(r, s.publicOrigin, s.hasPublicOrigin, s.trustProxyHeaders); err != nil {
			s.logger.WarnWithFields("Rejected potential cross-site mutation request", "error", err, "method", r.Method, "path", r.URL.Path)
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func validateMutationOrigin(
	r *http.Request,
	configuredOrigin normalizedOrigin,
	hasConfiguredOrigin bool,
	trustProxyHeaders bool,
) error {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "cross-site", "none":
		return fmt.Errorf("sec-fetch-site=%s", r.Header.Get("Sec-Fetch-Site"))
	}

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return fmt.Errorf("missing origin header")
	}

	requestOrigin, err := parseOrigin(origin)
	if err != nil {
		return fmt.Errorf("invalid origin header: %w", err)
	}

	if !hasConfiguredOrigin {
		return fmt.Errorf("NZOVU_UI_PUBLIC_ORIGIN is not configured")
	}
	if requestOrigin != configuredOrigin {
		return fmt.Errorf("origin mismatch: %s != %s", requestOrigin, configuredOrigin)
	}

	effectiveTargetOrigin, err := requestTargetOrigin(r, trustProxyHeaders)
	if err != nil {
		return fmt.Errorf("invalid request target origin: %w", err)
	}
	if effectiveTargetOrigin != configuredOrigin {
		return fmt.Errorf("target origin mismatch: %s != %s", effectiveTargetOrigin, configuredOrigin)
	}

	return nil
}

type normalizedOrigin struct {
	Scheme string
	Host   string
	Port   string
}

func (o normalizedOrigin) String() string {
	return o.Scheme + "://" + net.JoinHostPort(o.Host, o.Port)
}

func parseOrigin(raw string) (normalizedOrigin, error) {
	originURL, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return normalizedOrigin{}, err
	}
	if originURL.Scheme == "" {
		return normalizedOrigin{}, fmt.Errorf("scheme is required")
	}
	host := originURL.Hostname()
	if host == "" {
		return normalizedOrigin{}, fmt.Errorf("host is required")
	}
	port := normalizePort(originURL.Scheme, originURL.Port())
	if port == "" {
		return normalizedOrigin{}, fmt.Errorf("unsupported scheme %q", originURL.Scheme)
	}

	return normalizedOrigin{
		Scheme: strings.ToLower(originURL.Scheme),
		Host:   strings.ToLower(host),
		Port:   port,
	}, nil
}

func requestTargetOrigin(r *http.Request, trustProxyHeaders bool) (normalizedOrigin, error) {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	hostPort := r.Host

	if trustProxyHeaders {
		if forwardedProto := firstHeaderValue(r.Header.Get("X-Forwarded-Proto")); forwardedProto != "" {
			scheme = strings.ToLower(forwardedProto)
		}
		if forwardedHost := firstHeaderValue(r.Header.Get("X-Forwarded-Host")); forwardedHost != "" {
			hostPort = forwardedHost
		}
	}

	hostPort = strings.TrimSpace(hostPort)
	if hostPort == "" {
		return normalizedOrigin{}, fmt.Errorf("host is required")
	}

	host := hostPort
	port := ""
	if parsedHost, parsedPort, err := net.SplitHostPort(hostPort); err == nil {
		host = parsedHost
		port = parsedPort
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return normalizedOrigin{}, fmt.Errorf("host is required")
	}

	normalizedPort := normalizePort(scheme, port)
	if normalizedPort == "" {
		return normalizedOrigin{}, fmt.Errorf("unsupported scheme %q", scheme)
	}

	return normalizedOrigin{
		Scheme: strings.ToLower(scheme),
		Host:   host,
		Port:   normalizedPort,
	}, nil
}

func normalizePort(scheme string, port string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "http":
		if strings.TrimSpace(port) == "" {
			return "80"
		}
		return strings.TrimSpace(port)
	case "https":
		if strings.TrimSpace(port) == "" {
			return "443"
		}
		return strings.TrimSpace(port)
	default:
		return ""
	}
}

func firstHeaderValue(raw string) string {
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	if len(parts) == 0 {
		return ""
	}
	return strings.TrimSpace(parts[0])
}
