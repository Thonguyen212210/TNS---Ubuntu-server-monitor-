// TNS — lightweight server monitor & control panel.
package main

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme/autocert"
)

//go:embed web
var webFS embed.FS

const appVersion = "1.5.0"

var (
	flagAddr      = flag.String("addr", ":1611", "listen address")
	flagData      = flag.String("data", "", "data directory (default /var/lib/tns as root, ~/.tns otherwise)")
	flagTLS       = flag.Bool("tls", false, "serve HTTPS with an auto-generated self-signed certificate")
	flagDemo      = flag.Bool("demo", false, "demo mode: synthetic data for subsystems not available on this machine")
	flagNoGeo     = flag.Bool("nogeo", false, "disable online IP geolocation (ip-api.com)")
	flagResetPw   = flag.Bool("reset-password", false, "clear the admin password; it can be set again on next visit")
	flagAgentKey  = flag.String("agent-key", "", "shared cluster secret for hub-to-agent peer requests")
	flagAllowHost = flag.String("allow-host", "", "only allow requests matching this domain (blocks direct IP access)")
	flagAutocert  = flag.Bool("autocert", false, "obtain and auto-renew a Let's Encrypt TLS certificate on :443/:80 for -allow-host")
	flagPushAI    = flag.String("push-ai", "", "push local Claude CLI project/token usage snapshot to hub URL and exit")
	flagAIDaemon  = flag.String("ai-daemon", "", "run background Mac AI project/token sync agent connected to hub URL")
	flagPushKey   = flag.String("push-key", "", "scoped X-TNS-Ingest-Key used with -push-ai/-ai-daemon (or TNS_INGEST_KEY)")
)

var dataDir string

func main() {
	flag.Parse()
	if *flagPushAI != "" {
		k := resolveIngestKey(*flagPushKey)
		if err := runAIPushCLI(*flagPushAI, k); err != nil {
			log.Fatalf("ai sync failed: %v", err)
		}
		return
	}
	if *flagAIDaemon != "" {
		k := resolveIngestKey(*flagPushKey)
		if err := runAIDaemonCLI(*flagAIDaemon, k); err != nil {
			log.Fatalf("ai daemon failed: %v", err)
		}
		return
	}
	dataDir = *flagData
	if dataDir == "" {
		if os.Geteuid() == 0 {
			dataDir = "/var/lib/tns"
		} else {
			home, _ := os.UserHomeDir()
			dataDir = filepath.Join(home, ".tns")
		}
		// one-time migration from the old "orbit" name
		old := filepath.Join(filepath.Dir(dataDir), strings.Replace(filepath.Base(dataDir), "tns", "orbit", 1))
		if _, err := os.Stat(dataDir); os.IsNotExist(err) {
			if _, err := os.Stat(old); err == nil {
				if os.Rename(old, dataDir) == nil {
					log.Printf("migrated data dir %s -> %s", old, dataDir)
				}
			}
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Fatalf("cannot create data dir: %v", err)
	}
	loadStore()
	if *flagResetPw {
		store.reset()
		fmt.Println("Password cleared. Open the panel to set a new one.")
		return
	}

	startCollector()
	startLogins()
	loadNodes()
	loadRoutes()
	loadAIRouter()
	initAzure()
	initServerMeta()
	initBrowser()
	startAIUsageCollector()
	if *flagDemo {
		initDemo()
	}

	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/vendor/") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		static.ServeHTTP(w, r)
	})

	// auth
	mux.HandleFunc("GET /api/auth/state", handleAuthState)
	mux.HandleFunc("POST /api/auth/setup", handleSetup)
	mux.HandleFunc("POST /api/auth/login", handleLogin)
	mux.HandleFunc("POST /api/auth/logout", handleLogout)
	mux.HandleFunc("POST /api/auth/password", auth(handleChangePassword))
	mux.HandleFunc("GET /api/auth/passkey", auth(handlePasskeyList))
	mux.HandleFunc("POST /api/auth/passkey/register/begin", auth(handlePasskeyRegBegin))
	mux.HandleFunc("POST /api/auth/passkey/register/finish", auth(handlePasskeyRegFinish))
	mux.HandleFunc("POST /api/auth/passkey/delete", auth(handlePasskeyDelete))
	mux.HandleFunc("POST /api/auth/passkey/mode", auth(handlePasskeyMode))
	mux.HandleFunc("POST /api/auth/passkey/login/begin", handlePasskeyLoginBegin)
	mux.HandleFunc("POST /api/auth/passkey/login/finish", handlePasskeyLoginFinish)

	// nodes & Azure infrastructure (always handled by hub)
	mux.HandleFunc("GET /api/nodes", auth(handleNodesList))
	mux.HandleFunc("POST /api/nodes", auth(handleNodeUpsert))
	mux.HandleFunc("POST /api/nodes/delete", auth(handleNodeDelete))
	mux.HandleFunc("GET /api/azure/overview", auth(handleAzureOverview))
	mux.HandleFunc("POST /api/azure/nsg/rule", auth(handleAzureNSGRule))
	mux.HandleFunc("POST /api/azure/route", auth(handleAzureRoute))
	mux.HandleFunc("POST /api/azure/subnet", auth(handleAzureSubnet))
	mux.HandleFunc("POST /api/azure/nic/forwarding", auth(handleAzureNICForwarding))
	mux.HandleFunc("POST /api/azure/vm/action", auth(handleAzureVMAction))
	mux.HandleFunc("POST /api/azure/gateway", auth(handleAzureGateway))

	// built-in domain reverse proxy router (always handled by hub)
	mux.HandleFunc("GET /api/routes", auth(handleRoutesList))
	mux.HandleFunc("POST /api/routes", auth(handleRouteUpsert))
	mux.HandleFunc("POST /api/routes/toggle", auth(handleRouteToggle))
	mux.HandleFunc("POST /api/routes/delete", auth(handleRouteDelete))
	mux.HandleFunc("POST /api/routes/test", auth(handleRouteTest))

	// system (node-aware)
	mux.HandleFunc("GET /api/sys/info", auth(nodeProxy(handleSysInfo)))
	mux.HandleFunc("GET /api/sys/stats", auth(nodeProxy(handleSysStats)))
	mux.HandleFunc("GET /api/sys/processes", auth(nodeProxy(handleProcesses)))
	mux.HandleFunc("POST /api/sys/kill", auth(nodeProxy(handleKill)))
	mux.HandleFunc("GET /api/sys/ports", auth(nodeProxy(handlePorts)))

	// security (node-aware)
	mux.HandleFunc("GET /api/logins", auth(nodeProxy(handleLogins)))
	mux.HandleFunc("GET /api/firewall", auth(nodeProxy(handleFirewall)))
	mux.HandleFunc("POST /api/firewall", auth(nodeProxy(handleFirewallAction)))
	mux.HandleFunc("GET /api/tailscale/status", auth(nodeProxy(handleTailscaleStatus)))
	mux.HandleFunc("POST /api/tailscale/action", auth(nodeProxy(handleTailscaleAction)))

	// apps (node-aware)
	mux.HandleFunc("GET /api/docker", auth(nodeProxy(handleDockerList)))
	mux.HandleFunc("POST /api/docker/action", auth(nodeProxy(handleDockerAction)))
	mux.HandleFunc("GET /api/docker/logs", auth(nodeProxy(handleDockerLogs)))
	mux.HandleFunc("GET /api/services", auth(nodeProxy(handleServices)))
	mux.HandleFunc("POST /api/services/action", auth(nodeProxy(handleServiceAction)))
	mux.HandleFunc("GET /api/services/logs", auth(nodeProxy(handleServiceLogs)))
	mux.HandleFunc("GET /api/sites", auth(nodeProxy(handleSites)))
	mux.HandleFunc("GET /api/sites/file", auth(nodeProxy(handleSiteFile)))
	mux.HandleFunc("POST /api/sites/action", auth(nodeProxy(handleSiteAction)))

	// AI CLIs quota & cost tracking (node-aware; ingest/sync-signal accept scoped X-TNS-Ingest-Key)
	mux.HandleFunc("GET /api/ai/usage", auth(nodeProxy(handleAIUsage)))
	mux.HandleFunc("POST /api/ai/billing", auth(nodeProxy(handleAIBillingSave)))
	mux.HandleFunc("POST /api/ai/ingest", handleAIIngest)
	mux.HandleFunc("GET /api/ai/macs", auth(nodeProxy(handleAIMacsStatus)))
	mux.HandleFunc("POST /api/ai/sync-macs", auth(nodeProxy(handleAISyncMacs)))
	mux.HandleFunc("GET /api/ai/sync-signal", handleAISyncSignal)
	mux.HandleFunc("GET /api/ai/mac-install.sh", handleAIMacInstallScript)
	mux.HandleFunc("GET /api/ai/mac-binary", handleAIMacBinary)

	// Built-in 9Router-style AI Router (always handled by hub; /v1/* authenticates via Router API keys)
	mux.HandleFunc("GET /api/ai-router/state", auth(handleAIRouterState))
	mux.HandleFunc("POST /api/ai-router/settings", auth(handleAIRouterSettingsSave))
	mux.HandleFunc("POST /api/ai-router/accounts", auth(handleAIRouterAccountUpsert))
	mux.HandleFunc("POST /api/ai-router/accounts/toggle", auth(handleAIRouterAccountToggle))
	mux.HandleFunc("POST /api/ai-router/accounts/delete", auth(handleAIRouterAccountDelete))
	mux.HandleFunc("POST /api/ai-router/accounts/clear-cooldown", auth(handleAIRouterClearCooldown))
	mux.HandleFunc("POST /api/ai-router/accounts/test", auth(handleAIRouterAccountTest))
	mux.HandleFunc("POST /api/ai-router/accounts/import-local", auth(handleAIRouterImportLocal))
	mux.HandleFunc("POST /api/ai-router/accounts/import-bulk", auth(handleAIRouterImportBulk))
	mux.HandleFunc("POST /api/ai-router/oauth/start", auth(handleAIRouterOAuthStart))
	mux.HandleFunc("POST /api/ai-router/oauth/exchange", auth(handleAIRouterOAuthExchange))
	mux.HandleFunc("GET /api/ai-router/oauth/status", auth(handleAIRouterOAuthStatus))
	mux.HandleFunc("GET /api/ai-router/oauth/callback", handleAIRouterOAuthCallback)
	mux.HandleFunc("POST /api/ai-router/google-oauth-app", auth(handleAIRouterGoogleAppSave))
	mux.HandleFunc("POST /api/ai/oauth-relay", handleAIRouterOAuthRelay)
	mux.HandleFunc("POST /api/ai-router/keys", auth(handleAIRouterKeyUpsert))
	mux.HandleFunc("POST /api/ai-router/keys/toggle", auth(handleAIRouterKeyToggle))
	mux.HandleFunc("POST /api/ai-router/keys/delete", auth(handleAIRouterKeyDelete))
	mux.HandleFunc("POST /api/ai-router/combos", auth(handleAIRouterComboUpsert))
	mux.HandleFunc("POST /api/ai-router/combos/delete", auth(handleAIRouterComboDelete))
	mux.HandleFunc("POST /api/ai-router/test-chat", auth(handleAIRouterTestChat))
	mux.HandleFunc("POST /api/ai-router/logs/clear", auth(handleAIRouterLogsClear))

	// OpenAI & Anthropic compatible AI Router proxy endpoints
	mux.HandleFunc("GET /v1/models", handleAIRouterModels)
	mux.HandleFunc("POST /v1/chat/completions", handleAIRouterChatCompletions)
	mux.HandleFunc("POST /v1/messages", handleAIRouterAnthropicMessages)
	mux.HandleFunc("POST /v1/messages/count_tokens", handleAIRouterAnthropicCountTokens)
	mux.HandleFunc("POST /v1/responses", handleAIRouterResponses)
	mux.HandleFunc("OPTIONS /v1/{path...}", handleAIRouterOptions)
	mux.HandleFunc("GET /ai/v1/models", handleAIRouterModels)
	mux.HandleFunc("POST /ai/v1/chat/completions", handleAIRouterChatCompletions)
	mux.HandleFunc("POST /ai/v1/messages", handleAIRouterAnthropicMessages)
	mux.HandleFunc("POST /ai/v1/messages/count_tokens", handleAIRouterAnthropicCountTokens)
	mux.HandleFunc("POST /ai/v1/responses", handleAIRouterResponses)
	mux.HandleFunc("OPTIONS /ai/v1/{path...}", handleAIRouterOptions)

	// files (node-aware)
	mux.HandleFunc("GET /api/files/list", auth(nodeProxy(handleFilesList)))
	mux.HandleFunc("GET /api/files/raw", auth(nodeProxy(handleFilesRaw)))
	mux.HandleFunc("GET /api/files/text", auth(nodeProxy(handleFilesText)))
	mux.HandleFunc("POST /api/files/save", auth(nodeProxy(handleFilesSave)))
	mux.HandleFunc("POST /api/files/upload", auth(nodeProxy(handleFilesUpload)))
	mux.HandleFunc("POST /api/files/op", auth(nodeProxy(handleFilesOp)))

	// Cloud Browser (on-demand sandboxed Chromium + Direct URL Downloader)
	mux.HandleFunc("GET /api/browser/state", auth(handleBrowserState))
	mux.HandleFunc("POST /api/browser/start", auth(handleBrowserStart))
	mux.HandleFunc("POST /api/browser/stop", auth(handleBrowserStop))
	mux.HandleFunc("POST /api/browser/fetch-url", auth(handleBrowserFetchURL))
	mux.HandleFunc("GET /api/browser/download", auth(handleBrowserDownloadFile))
	mux.HandleFunc("POST /api/browser/downloads/delete", auth(handleBrowserDeleteFile))
	mux.HandleFunc("GET /ws/browser", auth(handleBrowserWS))

	// terminal (node-aware via proxyTerminalWS)
	mux.HandleFunc("GET /ws/term", auth(handleTerminal))

	allowHost := strings.ToLower(strings.TrimSpace(*flagAllowHost))
	handler := routeDispatch(allowHost, hostGuard(allowHost, securityHeaders(mux)))

	srv := &http.Server{
		Addr:              *flagAddr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
	}
	scheme := "http"
	if *flagTLS || *flagAutocert {
		scheme = "https"
	}
	log.Printf("TNS %s listening on %s://%s  (data: %s, demo: %v, allowHost: %q, autocert: %v)",
		appVersion, scheme, displayAddr(*flagAddr), dataDir, *flagDemo, allowHost, *flagAutocert)
	if !store.hasPassword() {
		tok := ensureSetupToken()
		log.Printf("First run: open the panel in a browser to set the admin password.")
		log.Printf("Setup token (required when not connecting from localhost): %s  [stored in %s]", tok, setupTokenPath())
	}
	var err error
	if *flagAutocert {
		if allowHost == "" {
			log.Fatal("-autocert requires -allow-host <domain>")
		}
		certDir := filepath.Join(dataDir, "autocert")
		_ = os.MkdirAll(certDir, 0o700)
		m := &autocert.Manager{
			Prompt: autocert.AcceptTOS,
			Cache:  autocert.DirCache(certDir),
			HostPolicy: func(ctx context.Context, host string) error {
				if isManagedHost(allowHost, host) {
					return nil
				}
				return fmt.Errorf("acme/autocert: host %q not configured", host)
			},
		}
		// HTTP :80 serves ACME HTTP-01 challenges and redirects ONLY managed domains to HTTPS;
		// direct IP requests on :80 are rejected with 403.
		httpSrv := &http.Server{
			Addr:              ":80",
			ReadHeaderTimeout: 10 * time.Second,
			Handler: m.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reqHost := requestHostOnly(r.Host)
				if !isManagedHost(allowHost, reqHost) {
					http.Error(w, "Direct IP access is disabled.", http.StatusForbidden)
					return
				}
				target := "https://" + reqHost + r.URL.RequestURI()
				http.Redirect(w, r, target, http.StatusMovedPermanently)
			})),
		}
		go func() {
			log.Printf("ACME HTTP-01 & HTTPS redirect server listening on :80 (console: %s + dynamic routes)", allowHost)
			if herr := httpSrv.ListenAndServe(); herr != nil {
				log.Printf("http :80 server error: %v", herr)
			}
		}()
		tlsCfg := m.TLSConfig()
		tlsCfg.MinVersion = tls.VersionTLS12
		origGetCert := tlsCfg.GetCertificate
		tlsCfg.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if !isManagedHost(allowHost, hello.ServerName) {
				return nil, fmt.Errorf("tls: direct IP / unknown SNI %q blocked", hello.ServerName)
			}
			return origGetCert(hello)
		}
		srv.TLSConfig = tlsCfg
		err = srv.ListenAndServeTLS("", "")
	} else if *flagTLS {
		cert, key, cerr := ensureSelfSignedCert(dataDir)
		if cerr != nil {
			log.Fatalf("tls: %v", cerr)
		}
		if allowHost != "" {
			loaded, lerr := tls.LoadX509KeyPair(cert, key)
			if lerr != nil {
				log.Fatalf("tls load: %v", lerr)
			}
			srv.TLSConfig = &tls.Config{
				MinVersion: tls.VersionTLS12,
				GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
					if !isManagedHost(allowHost, hello.ServerName) {
						return nil, fmt.Errorf("tls: host %q blocked", hello.ServerName)
					}
					return &loaded, nil
				},
			}
			err = srv.ListenAndServeTLS("", "")
		} else {
			err = srv.ListenAndServeTLS(cert, key)
		}
	} else {
		err = srv.ListenAndServe()
	}
	log.Fatal(err)
}

func requestHostOnly(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.ToLower(strings.Trim(h, "[]"))
	}
	return strings.ToLower(strings.Trim(hostport, "[]"))
}

func hostAllowed(allowHost string, r *http.Request) bool {
	if allowHost == "" {
		return true
	}
	if isLoopback(r) || validPeerKey(r) {
		return true
	}
	h := requestHostOnly(r.Host)
	if h == "" || net.ParseIP(h) != nil {
		return false
	}
	return h == allowHost
}

func hostGuard(allowHost string, next http.Handler) http.Handler {
	if allowHost == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(allowHost, r) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("Direct IP access is disabled.\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func displayAddr(a string) string {
	if strings.HasPrefix(a, ":") {
		return "0.0.0.0" + a
	}
	return a
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/api/files/raw") {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		}
		h.ServeHTTP(w, r)
	})
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 16<<20))
	return dec.Decode(v)
}

// runCmd executes a program (never through a shell) with a timeout and returns combined output.
func runCmd(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func hasCmd(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func isRoot() bool { return os.Geteuid() == 0 }
