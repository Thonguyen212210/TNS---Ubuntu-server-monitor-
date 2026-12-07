package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Built-in Nginx-like Domain & Path Reverse Proxy with automatic Let's Encrypt TLS.
// Persisted in <dataDir>/routes.json and hot-reloaded in memory with zero downtime.

type DomainRoute struct {
	ID           string    `json:"id"`
	Domain       string    `json:"domain"`                 // e.g. "app.example.com" or console domain for subpath
	PathPrefix   string    `json:"pathPrefix"`             // e.g. "/" or "/api"
	Upstream     string    `json:"upstream"`               // e.g. "http://10.0.1.4:8080" or "http://127.0.0.1:3000"
	Enabled      bool      `json:"enabled"`                // active toggle
	StripPrefix  bool      `json:"stripPrefix,omitempty"`  // strip pathPrefix before forwarding
	PreserveHost bool      `json:"preserveHost,omitempty"` // keep incoming Host header instead of upstream host
	InsecureTLS  bool      `json:"insecureTls,omitempty"`  // skip TLS cert verification for self-signed HTTPS upstream
	Note         string    `json:"note,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type routeStat struct {
	hits       atomic.Int64
	lastStatus atomic.Int32
	lastHitMs  atomic.Int64
}

type compiledRoute struct {
	cfg   DomainRoute
	proxy *httputil.ReverseProxy
	stat  *routeStat
}

var (
	routesMu       sync.RWMutex
	routesList     []DomainRoute
	compiledRoutes []compiledRoute
	routeStats     = map[string]*routeStat{}
	reDomainHost   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

	routeTrSecure = &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	routeTrInsecure = &http.Transport{
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
		DialContext:           (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
)

func routesPath() string { return filepath.Join(dataDir, "routes.json") }

func loadRoutes() {
	b, err := os.ReadFile(routesPath())
	if err != nil {
		return
	}
	var list []DomainRoute
	if err := json.Unmarshal(b, &list); err != nil {
		log.Printf("routes: parse %s: %v", routesPath(), err)
		return
	}
	routesMu.Lock()
	routesList = list
	rebuildCompiledLocked()
	routesMu.Unlock()
}

func saveRoutesLocked() error {
	b, err := json.MarshalIndent(routesList, "", "  ")
	if err != nil {
		return err
	}
	tmp := routesPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, routesPath())
}

func normalizePathPrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	return p
}

func rebuildCompiledLocked() {
	out := make([]compiledRoute, 0, len(routesList))
	for _, cfg := range routesList {
		if !cfg.Enabled {
			continue
		}
		target, err := url.Parse(cfg.Upstream)
		if err != nil {
			continue
		}
		st := routeStats[cfg.ID]
		if st == nil {
			st = &routeStat{}
			routeStats[cfg.ID] = st
		}
		c := cfg
		rp := buildReverseProxy(c, target, st)
		out = append(out, compiledRoute{cfg: c, proxy: rp, stat: st})
	}
	// Longest pathPrefix first so /api matches before /
	sort.Slice(out, func(i, j int) bool {
		if out[i].cfg.Domain != out[j].cfg.Domain {
			return out[i].cfg.Domain < out[j].cfg.Domain
		}
		return len(out[i].cfg.PathPrefix) > len(out[j].cfg.PathPrefix)
	})
	compiledRoutes = out
}

func buildReverseProxy(cfg DomainRoute, target *url.URL, st *routeStat) *httputil.ReverseProxy {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			in := pr.In
			pr.SetURL(target)
			if cfg.StripPrefix && cfg.PathPrefix != "/" {
				stripped := strings.TrimPrefix(in.URL.Path, cfg.PathPrefix)
				if stripped == "" {
					stripped = "/"
				} else if !strings.HasPrefix(stripped, "/") {
					stripped = "/" + stripped
				}
				base := strings.TrimRight(target.Path, "/")
				pr.Out.URL.Path = base + stripped
				pr.Out.URL.RawPath = ""
			}
			if cfg.PreserveHost {
				pr.Out.Host = in.Host
			}
			pr.SetXForwarded()
			if ip := clientIP(in); ip != "" {
				pr.Out.Header.Set("X-Real-IP", ip)
			}
		},
		Transport: routeTrSecure,
		ModifyResponse: func(resp *http.Response) error {
			st.lastStatus.Store(int32(resp.StatusCode))
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			st.lastStatus.Store(http.StatusBadGateway)
			log.Printf("route %s (%s%s -> %s): %v", cfg.ID, cfg.Domain, cfg.PathPrefix, cfg.Upstream, err)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprintf(w, "502 Bad Gateway — upstream %s unreachable: %v\n", cfg.Upstream, err)
		},
	}
	if cfg.InsecureTLS {
		rp.Transport = routeTrInsecure
	}
	return rp
}

func pathMatchesPrefix(reqPath, prefix string) bool {
	if prefix == "/" {
		return true
	}
	if reqPath == prefix {
		return true
	}
	return strings.HasPrefix(reqPath, prefix+"/")
}

// isManagedHost reports whether a hostname is allowed for TLS SNI / ACME / HTTP->HTTPS redirect:
// either the primary console domain (allowHost) or any enabled custom route domain.
func isManagedHost(allowHost, host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || net.ParseIP(h) != nil {
		return false
	}
	if allowHost != "" && h == allowHost {
		return true
	}
	routesMu.RLock()
	defer routesMu.RUnlock()
	for _, r := range compiledRoutes {
		if r.cfg.Domain == h {
			return true
		}
	}
	return false
}

func matchRoute(host, reqPath string) (*compiledRoute, bool) {
	h := strings.ToLower(strings.TrimSpace(host))
	routesMu.RLock()
	defer routesMu.RUnlock()
	hasDomain := false
	for i := range compiledRoutes {
		cr := &compiledRoutes[i]
		if cr.cfg.Domain != h {
			continue
		}
		hasDomain = true
		if pathMatchesPrefix(reqPath, cr.cfg.PathPrefix) {
			return cr, true
		}
	}
	return nil, hasDomain
}

// routeDispatch intercepts incoming requests matching a configured DomainRoute
// (like an embedded Nginx reverse proxy), while keeping the console protected on allowHost.
func routeDispatch(allowHost string, console http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := requestHostOnly(r.Host)
		cr, domainKnown := matchRoute(h, r.URL.Path)
		if cr != nil {
			cr.stat.hits.Add(1)
			cr.stat.lastHitMs.Store(time.Now().UnixMilli())
			cr.proxy.ServeHTTP(w, r)
			return
		}
		// Never expose the admin console on a custom routed domain that didn't match a path prefix.
		if domainKnown && (allowHost == "" || h != allowHost) && !isLoopback(r) {
			http.NotFound(w, r)
			return
		}
		console.ServeHTTP(w, r)
	})
}

var reservedConsolePaths = []string{
	"/api", "/v1", "/ai", "/ws", "/vendor", "/index.html", "/app.css", "/app.js",
	"/pages.js", "/azure.js", "/tailscale.js", "/routes.js", "/ai.js", "/ai_router.js",
}

func validateDomainRoute(q *DomainRoute, consoleHost string) error {
	q.Domain = strings.ToLower(strings.TrimSpace(q.Domain))
	if !reDomainHost.MatchString(q.Domain) || net.ParseIP(q.Domain) != nil {
		return fmt.Errorf("invalid domain name (must be a valid FQDN like app.example.com, not an IP)")
	}
	q.PathPrefix = normalizePathPrefix(q.PathPrefix)
	if strings.Contains(q.PathPrefix, "..") || strings.ContainsAny(q.PathPrefix, " \t\r\n?#") {
		return fmt.Errorf("invalid path prefix")
	}
	if consoleHost != "" && q.Domain == consoleHost {
		if q.PathPrefix == "/" {
			return fmt.Errorf("cannot override '/' on the console domain %s — use a subpath like /app or a separate domain", consoleHost)
		}
		for _, rsv := range reservedConsolePaths {
			if q.PathPrefix == rsv || strings.HasPrefix(q.PathPrefix, rsv+"/") {
				return fmt.Errorf("path %s is reserved by the console on %s", rsv, consoleHost)
			}
		}
	}
	q.Upstream = strings.TrimSpace(q.Upstream)
	u, err := url.Parse(q.Upstream)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("upstream must be a valid http:// or https:// URL (e.g. http://10.0.1.4:8080)")
	}
	// Guard against obvious self-proxy loops
	upHost := strings.ToLower(u.Hostname())
	upPort := u.Port()
	if upPort == "" {
		if u.Scheme == "https" {
			upPort = "443"
		} else {
			upPort = "80"
		}
	}
	if (upHost == "127.0.0.1" || upHost == "localhost" || (consoleHost != "" && upHost == consoleHost)) &&
		(upPort == panelPort() || (*flagAutocert && (upPort == "443" || upPort == "80"))) {
		return fmt.Errorf("upstream %s would loop back to this proxy", q.Upstream)
	}
	q.Note = strings.TrimSpace(q.Note)
	if len(q.Note) > 120 {
		q.Note = q.Note[:120]
	}
	return nil
}

func newRouteID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "rt-" + hex.EncodeToString(b)
}

// ---------- API handlers ----------

func handleRoutesList(w http.ResponseWriter, r *http.Request) {
	consoleHost := strings.ToLower(strings.TrimSpace(*flagAllowHost))
	pubIP, fqdn := getLocalAzurePublicNet()

	routesMu.RLock()
	type routeRow struct {
		DomainRoute
		Hits       int64 `json:"hits"`
		LastStatus int32 `json:"lastStatus,omitempty"`
		LastHitMs  int64 `json:"lastHitMs,omitempty"`
	}
	rows := make([]routeRow, 0, len(routesList))
	for _, rt := range routesList {
		row := routeRow{DomainRoute: rt}
		if st := routeStats[rt.ID]; st != nil {
			row.Hits = st.hits.Load()
			row.LastStatus = st.lastStatus.Load()
			row.LastHitMs = st.lastHitMs.Load()
		}
		rows = append(rows, row)
	}
	routesMu.RUnlock()

	writeJSON(w, map[string]any{
		"routes":      rows,
		"consoleHost": consoleHost,
		"autocert":    *flagAutocert,
		"publicIp":    pubIP,
		"fqdn":        fqdn,
	})
}

func handleRouteUpsert(w http.ResponseWriter, r *http.Request) {
	var q DomainRoute
	if err := readJSON(r, &q); err != nil {
		httpErr(w, 400, "bad request")
		return
	}
	consoleHost := strings.ToLower(strings.TrimSpace(*flagAllowHost))
	if err := validateDomainRoute(&q, consoleHost); err != nil {
		httpErr(w, 400, err.Error())
		return
	}

	now := time.Now()
	routesMu.Lock()
	// Prevent duplicate (domain, pathPrefix) on a different route ID
	for _, existing := range routesList {
		if existing.Domain == q.Domain && existing.PathPrefix == q.PathPrefix && existing.ID != q.ID {
			routesMu.Unlock()
			httpErr(w, 409, fmt.Sprintf("route for %s%s already exists", q.Domain, q.PathPrefix))
			return
		}
	}
	if q.ID == "" {
		q.ID = newRouteID()
		q.CreatedAt = now
		q.UpdatedAt = now
		routesList = append(routesList, q)
	} else {
		updated := false
		for i := range routesList {
			if routesList[i].ID == q.ID {
				q.CreatedAt = routesList[i].CreatedAt
				q.UpdatedAt = now
				routesList[i] = q
				updated = true
				break
			}
		}
		if !updated {
			q.CreatedAt = now
			q.UpdatedAt = now
			routesList = append(routesList, q)
		}
	}
	err := saveRoutesLocked()
	rebuildCompiledLocked()
	routesMu.Unlock()

	if err != nil {
		httpErr(w, 500, "failed to save routes.json: "+err.Error())
		return
	}
	log.Printf("route saved: %s %s%s -> %s (enabled=%v)", q.ID, q.Domain, q.PathPrefix, q.Upstream, q.Enabled)
	writeJSON(w, map[string]any{"ok": true, "route": q})
}

func handleRouteToggle(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := readJSON(r, &q); err != nil || q.ID == "" {
		httpErr(w, 400, "invalid route ID")
		return
	}
	routesMu.Lock()
	found := false
	for i := range routesList {
		if routesList[i].ID == q.ID {
			routesList[i].Enabled = q.Enabled
			routesList[i].UpdatedAt = time.Now()
			found = true
			break
		}
	}
	if !found {
		routesMu.Unlock()
		httpErr(w, 404, "route not found")
		return
	}
	err := saveRoutesLocked()
	rebuildCompiledLocked()
	routesMu.Unlock()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func handleRouteDelete(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &q); err != nil || q.ID == "" {
		httpErr(w, 400, "invalid route ID")
		return
	}
	routesMu.Lock()
	out := routesList[:0]
	found := false
	for _, rt := range routesList {
		if rt.ID == q.ID {
			found = true
			continue
		}
		out = append(out, rt)
	}
	routesList = out
	delete(routeStats, q.ID)
	var err error
	if found {
		err = saveRoutesLocked()
		rebuildCompiledLocked()
	}
	routesMu.Unlock()
	if !found {
		httpErr(w, 404, "route not found")
		return
	}
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func handleRouteTest(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Upstream    string `json:"upstream"`
		InsecureTLS bool   `json:"insecureTls"`
	}
	if err := readJSON(r, &q); err != nil {
		httpErr(w, 400, "bad request")
		return
	}
	u, err := url.Parse(strings.TrimSpace(q.Upstream))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		httpErr(w, 400, "invalid upstream URL")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	tr := routeTrSecure
	if q.InsecureTLS {
		tr = routeTrInsecure
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	t0 := time.Now()
	resp, err := client.Do(req)
	ms := time.Since(t0).Milliseconds()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "latencyMs": ms, "error": err.Error()})
		return
	}
	_ = resp.Body.Close()
	writeJSON(w, map[string]any{
		"ok":        true,
		"status":    resp.StatusCode,
		"statusTxt": resp.Status,
		"latencyMs": ms,
	})
}
