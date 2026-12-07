package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDomainRouteValidation(t *testing.T) {
	console := "tnslab.eastasia.cloudapp.azure.com"
	bad := []DomainRoute{
		{Domain: "20.205.12.112", PathPrefix: "/", Upstream: "http://10.0.1.4:8080"},
		{Domain: console, PathPrefix: "/", Upstream: "http://10.0.1.4:8080"},
		{Domain: console, PathPrefix: "/api/custom", Upstream: "http://10.0.1.4:8080"},
		{Domain: "app.example.com", PathPrefix: "/", Upstream: "ftp://10.0.1.4:21"},
		{Domain: "not-a-domain", PathPrefix: "/", Upstream: "http://10.0.1.4:8080"},
	}
	for _, r := range bad {
		if err := validateDomainRoute(&r, console); err == nil {
			t.Fatalf("expected invalid route: %+v", r)
		}
	}

	good := []DomainRoute{
		{Domain: "app.example.com", PathPrefix: "/", Upstream: "http://10.0.1.4:8080"},
		{Domain: console, PathPrefix: "/grafana", Upstream: "http://10.0.1.4:3000"},
	}
	for _, r := range good {
		if err := validateDomainRoute(&r, console); err != nil {
			t.Fatalf("expected valid route %+v: %v", r, err)
		}
	}
}

func TestRouteDispatchAndStripPrefix(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("UPSTREAM:" + r.URL.Path + "|XFH=" + r.Header.Get("X-Forwarded-Host")))
	}))
	defer backend.Close()

	routesMu.Lock()
	routesList = []DomainRoute{
		{ID: "r1", Domain: "app.example.com", PathPrefix: "/", Upstream: backend.URL, Enabled: true},
		{ID: "r2", Domain: "tnslab.eastasia.cloudapp.azure.com", PathPrefix: "/demo", Upstream: backend.URL, Enabled: true, StripPrefix: true},
	}
	rebuildCompiledLocked()
	routesMu.Unlock()
	defer func() {
		routesMu.Lock()
		routesList = nil
		compiledRoutes = nil
		routesMu.Unlock()
	}()

	console := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("CONSOLE:" + r.URL.Path))
	})
	h := routeDispatch("tnslab.eastasia.cloudapp.azure.com", console)

	// 1. Custom domain routes to upstream
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "https://app.example.com/hello", nil)
	req.Host = "app.example.com"
	h.ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Result().Body)
	if string(body) != "UPSTREAM:/hello|XFH=app.example.com" {
		t.Fatalf("custom domain got %q", string(body))
	}

	// 2. Console subpath with stripPrefix routes to upstream
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "https://tnslab.eastasia.cloudapp.azure.com/demo/status", nil)
	req.Host = "tnslab.eastasia.cloudapp.azure.com"
	h.ServeHTTP(rec, req)
	body, _ = io.ReadAll(rec.Result().Body)
	if string(body) != "UPSTREAM:/status|XFH=tnslab.eastasia.cloudapp.azure.com" {
		t.Fatalf("subpath got %q", string(body))
	}

	// 3. Console root still goes to console
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "https://tnslab.eastasia.cloudapp.azure.com/", nil)
	req.Host = "tnslab.eastasia.cloudapp.azure.com"
	h.ServeHTTP(rec, req)
	body, _ = io.ReadAll(rec.Result().Body)
	if string(body) != "CONSOLE:/" {
		t.Fatalf("console root got %q", string(body))
	}

	// 4. isManagedHost allows both console domain and custom route domain, blocks IPs
	if !isManagedHost("tnslab.eastasia.cloudapp.azure.com", "app.example.com") {
		t.Fatalf("expected custom route domain to be managed")
	}
	if isManagedHost("tnslab.eastasia.cloudapp.azure.com", "20.205.12.112") {
		t.Fatalf("expected IP to be blocked")
	}
}
