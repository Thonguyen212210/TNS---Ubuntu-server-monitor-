package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupTestBrowser(t *testing.T) {
	t.Helper()
	dataDir = t.TempDir()
	bm.mu.Lock()
	bm.cmd = nil
	bm.cdpWS = nil
	bm.tabs = map[string]*BrowserTabInfo{}
	bm.sessions = map[string]string{}
	bm.sessionToTgt = map[string]string{}
	bm.activeDL = map[string]*BrowserDownloadItem{}
	bm.directDL = map[string]*BrowserDownloadItem{}
	bm.mu.Unlock()
	bm.ensureRuntimeDirs()
}

func TestValidateBrowserURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "about:blank", false},
		{"about:blank", "about:blank", false},
		{"github.com/torvalds", "https://github.com/torvalds", false},
		{"http://127.0.0.1:8080/ui", "http://127.0.0.1:8080/ui", false},
		{"file:///etc/passwd", "", true},
		{"javascript:alert(1)", "", true},
		{"chrome://settings", "", true},
		{"data:text/html,hi", "", true},
	}
	for _, tc := range cases {
		got, err := validateBrowserURL(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("expected error for %q, got %q", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("validateBrowserURL(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestSanitizeDownloadFilenameAndUnique(t *testing.T) {
	if got := sanitizeDownloadFilename("../../etc/passwd"); got != "passwd" {
		t.Fatalf("expected sanitized basename 'passwd', got %q", got)
	}
	dir := t.TempDir()
	p1 := uniqueDownloadPath(dir, "test.zip")
	if filepath.Base(p1) != "test.zip" {
		t.Fatalf("expected test.zip, got %s", p1)
	}
	_ = os.WriteFile(p1, []byte("1"), 0o600)
	p2 := uniqueDownloadPath(dir, "test.zip")
	if filepath.Base(p2) != "test (1).zip" {
		t.Fatalf("expected test (1).zip, got %s", p2)
	}
}

func TestBrowserDirectFetchDownloadAndDelete(t *testing.T) {
	setupTestBrowser(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="sample.txt"`)
		_, _ = w.Write([]byte("hello contabo browser"))
	}))
	defer srv.Close()

	body, _ := json.Marshal(map[string]string{"url": srv.URL + "/dl"})
	rec := httptest.NewRecorder()
	handleBrowserFetchURL(rec, httptest.NewRequest(http.MethodPost, "/api/browser/fetch-url", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("fetch-url failed: %d %s", rec.Code, rec.Body.String())
	}

	bm.mu.Lock()
	dlDir := bm.downloadsDir
	bm.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	var savedPath string
	for time.Now().Before(deadline) {
		cand := filepath.Join(dlDir, "sample.txt")
		if b, err := os.ReadFile(cand); err == nil && string(b) == "hello contabo browser" {
			savedPath = cand
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if savedPath == "" {
		t.Fatalf("downloaded file not written cleanly in %s", dlDir)
	}

	// Serve back to Mac
	dlRec := httptest.NewRecorder()
	handleBrowserDownloadFile(dlRec, httptest.NewRequest(http.MethodGet, "/api/browser/download?file=../../sample.txt", nil))
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != "hello contabo browser" {
		t.Fatalf("unexpected download serve: %d %q", dlRec.Code, dlRec.Body.String())
	}
	if !strings.Contains(dlRec.Header().Get("Content-Disposition"), "sample.txt") {
		t.Fatalf("expected attachment filename header, got %q", dlRec.Header().Get("Content-Disposition"))
	}

	// Delete file
	delBody, _ := json.Marshal(map[string]string{"name": "sample.txt"})
	delRec := httptest.NewRecorder()
	handleBrowserDeleteFile(delRec, httptest.NewRequest(http.MethodPost, "/api/browser/downloads/delete", bytes.NewReader(delBody)))
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	if _, err := os.Stat(savedPath); !os.IsNotExist(err) {
		t.Fatalf("expected file removed after delete")
	}
}

func TestBrowserCDPDownloadRenameCompletion(t *testing.T) {
	setupTestBrowser(t)

	guid := "guid-dl-1"
	bm.handleCDPEvent(cdpMsg{
		Method: "Browser.downloadWillBegin",
		Params: json.RawMessage(`{"guid":"` + guid + `","url":"https://example.com/report.pdf","suggestedFilename":"../report.pdf"}`),
	})
	_ = os.WriteFile(filepath.Join(bm.downloadsDir, guid), []byte("PDFDATA"), 0o640)
	bm.handleCDPEvent(cdpMsg{
		Method: "Browser.downloadProgress",
		Params: json.RawMessage(`{"guid":"` + guid + `","totalBytes":7,"receivedBytes":7,"state":"completed"}`),
	})

	b, err := os.ReadFile(filepath.Join(bm.downloadsDir, "report.pdf"))
	if err != nil || string(b) != "PDFDATA" {
		t.Fatalf("expected guid file renamed to report.pdf, err=%v", err)
	}
}
