package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// On-demand, isolated Headless Chromium Cloud Browser & Direct URL Downloader.
// Spawns Chromium under an unprivileged "browser" user (on Linux when available) so
// /var/lib/tns secrets remain unreachable, streams JPEG screencast frames as raw binary
// over /ws/browser, auto-sleeps after 15 minutes of inactivity to free 100% RAM,
// and stores both browser-triggered and direct URL downloads safely for VPS/Mac access.

const (
	browserIdleTimeout    = 15 * time.Minute
	browserFrameMsgBinary = byte(0x01)
)

type BrowserTabInfo struct {
	TargetID string `json:"targetId"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Active   bool   `json:"active"`
}

type BrowserDownloadItem struct {
	GUID          string `json:"guid"`
	Filename      string `json:"filename"`
	URL           string `json:"url,omitempty"`
	Source        string `json:"source"` // browser | direct
	TotalBytes    int64  `json:"totalBytes"`
	ReceivedBytes int64  `json:"receivedBytes"`
	State         string `json:"state"` // inProgress | completed | canceled
	Error         string `json:"error,omitempty"`
	UpdatedAt     string `json:"updatedAt"`
}

type BrowserSavedFile struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	ModTime    string `json:"modTime"`
	Path       string `json:"path"`
	InProgress bool   `json:"inProgress,omitempty"`
}

type browserWSClient struct {
	conn   *websocket.Conn
	sendMu sync.Mutex
}

func (c *browserWSClient) sendJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, b)
}

func (c *browserWSClient) sendFrame(jpeg []byte) error {
	pkt := make([]byte, 1+len(jpeg))
	pkt[0] = browserFrameMsgBinary
	copy(pkt[1:], jpeg)
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.conn.WriteMessage(websocket.BinaryMessage, pkt)
}

type cdpMsg struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type browserManager struct {
	mu           sync.Mutex
	cmd          *exec.Cmd
	pgid         int
	debugPort    int
	cdpWS        *websocket.Conn
	cdpWriteMu   sync.Mutex
	cdpSeq       atomic.Int64
	pendingMu    sync.Mutex
	pending      map[int64]chan cdpMsg
	viewers      map[*browserWSClient]struct{}
	tabs         map[string]*BrowserTabInfo
	sessions     map[string]string // targetId -> sessionId
	sessionToTgt map[string]string // sessionId -> targetId
	activeTarget string
	activeSess   string
	viewW        int
	viewH        int
	viewDPR      float64
	lastActivity time.Time
	activeDL     map[string]*BrowserDownloadItem
	directDL     map[string]*BrowserDownloadItem
	sandboxUser  string
	runtimeRoot  string
	downloadsDir string
	profileDir   string
	homeDir      string
	lastError    string
	starting     bool
}

var bm = &browserManager{
	pending:      map[int64]chan cdpMsg{},
	viewers:      map[*browserWSClient]struct{}{},
	tabs:         map[string]*BrowserTabInfo{},
	sessions:     map[string]string{},
	sessionToTgt: map[string]string{},
	activeDL:     map[string]*BrowserDownloadItem{},
	directDL:     map[string]*BrowserDownloadItem{},
	viewW:        1280,
	viewH:        760,
	viewDPR:      1,
}

func initBrowser() {
	bm.ensureRuntimeDirs()
	go func() {
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for range tk.C {
			bm.checkIdleSleep()
		}
	}()
}

func findBrowserBinary() string {
	for _, name := range []string{
		"google-chrome-stable",
		"google-chrome",
		"chromium",
		"chromium-browser",
	} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	for _, p := range []string{
		"/usr/bin/google-chrome-stable",
		"/usr/bin/google-chrome",
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func (m *browserManager) ensureRuntimeDirs() {
	m.mu.Lock()
	defer m.mu.Unlock()

	root := filepath.Join(dataDir, "browser")
	sandboxUser := ""
	var uid, gid int
	hasBrowserUser := false

	if runtime.GOOS == "linux" && isRoot() {
		if u, err := user.Lookup("browser"); err == nil {
			uInt, e1 := strconv.Atoi(u.Uid)
			gInt, e2 := strconv.Atoi(u.Gid)
			if e1 == nil && e2 == nil {
				root = "/var/lib/contabo-browser"
				sandboxUser = "browser"
				uid, gid = uInt, gInt
				hasBrowserUser = true
			}
		}
	}

	dl := filepath.Join(root, "downloads")
	prof := filepath.Join(root, "profile")
	home := filepath.Join(root, "home")
	for _, d := range []string{root, dl, prof, home} {
		_ = os.MkdirAll(d, 0o750)
		if hasBrowserUser {
			_ = os.Chown(d, uid, gid)
			_ = os.Chmod(d, 0o750)
		}
	}

	m.sandboxUser = sandboxUser
	m.runtimeRoot = root
	m.downloadsDir = dl
	m.profileDir = prof
	m.homeDir = home
}

func (m *browserManager) touch() {
	m.mu.Lock()
	m.lastActivity = time.Now()
	m.mu.Unlock()
}

func (m *browserManager) hasInProgressDownloadsLocked() bool {
	for _, d := range m.activeDL {
		if d.State == "inProgress" {
			return true
		}
	}
	for _, d := range m.directDL {
		if d.State == "inProgress" {
			return true
		}
	}
	return false
}

func (m *browserManager) checkIdleSleep() {
	m.mu.Lock()
	running := m.cmd != nil
	idleFor := time.Since(m.lastActivity)
	busyDL := m.hasInProgressDownloadsLocked()
	m.mu.Unlock()

	if running && !busyDL && idleFor >= browserIdleTimeout {
		log.Printf("browser: auto-sleeping Chromium after %v idle", idleFor.Round(time.Second))
		m.stop()
		m.broadcastState()
	}
}

func pickLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// validateBrowserURL allows only http://, https://, and about:blank to prevent local file:// SSRF.
func validateBrowserURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "about:blank") {
		return "about:blank", nil
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid URL")
	}
	sch := strings.ToLower(u.Scheme)
	if sch != "http" && sch != "https" {
		return "", fmt.Errorf("only http:// and https:// URLs are allowed (scheme %q blocked)", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("URL host is required")
	}
	return u.String(), nil
}

func (m *browserManager) ensureStarted() error {
	m.ensureRuntimeDirs()
	bin := findBrowserBinary()
	if bin == "" {
		return fmt.Errorf("no Chromium or Google Chrome binary installed on this host")
	}

	m.mu.Lock()
	if m.cmd != nil && m.cdpWS != nil {
		m.lastActivity = time.Now()
		m.mu.Unlock()
		return nil
	}
	if m.starting {
		m.mu.Unlock()
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			m.mu.Lock()
			ready := m.cmd != nil && m.cdpWS != nil
			errStr := m.lastError
			still := m.starting
			m.mu.Unlock()
			if ready {
				return nil
			}
			if !still {
				if errStr != "" {
					return errors.New(errStr)
				}
				break
			}
		}
		return fmt.Errorf("browser startup timed out")
	}
	m.starting = true
	m.lastError = ""
	profDir := m.profileDir
	dlDir := m.downloadsDir
	homeDir := m.homeDir
	sbUser := m.sandboxUser
	vw, vh := m.viewW, m.viewH
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.starting = false
		m.mu.Unlock()
	}()

	port, err := pickLoopbackPort()
	if err != nil {
		return err
	}

	args := []string{
		"--headless=new",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-debugging-address=127.0.0.1",
		"--user-data-dir=" + profDir,
		fmt.Sprintf("--window-size=%d,%d", vw, vh),
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-extensions",
		"--no-first-run",
		"--no-default-browser-check",
		"--metrics-recording-only",
		"--mute-audio",
		"--hide-scrollbars",
		"--password-store=basic",
	}
	// When running without userns privilege (e.g. inside containers or strict AppArmor VPS),
	// keep sandbox enabled unless root fallback is needed; on Ubuntu 24+/26 non-root without
	// setuid/apparmor userns permissions, fallback flag keeps Chromium functional.
	if runtime.GOOS == "linux" {
		if sbUser == "" {
			args = append(args, "--no-sandbox")
		} else if !linuxUnprivilegedUsernsOK(sbUser) {
			args = append(args, "--no-sandbox")
		}
	}
	args = append(args, "about:blank")

	cmd := exec.Command(bin, args...)
	cmd.Dir = homeDir
	env := []string{
		"HOME=" + homeDir,
		"XDG_CONFIG_HOME=" + filepath.Join(homeDir, ".config"),
		"XDG_CACHE_HOME=" + filepath.Join(homeDir, ".cache"),
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"LANG=C.UTF-8",
	}
	cmd.Env = env

	attr := &syscall.SysProcAttr{Setpgid: true}
	if sbUser != "" {
		if u, err := user.Lookup(sbUser); err == nil {
			uInt, _ := strconv.Atoi(u.Uid)
			gInt, _ := strconv.Atoi(u.Gid)
			attr.Credential = &syscall.Credential{Uid: uint32(uInt), Gid: uint32(gInt)}
		}
	}
	cmd.SysProcAttr = attr

	var errBuf strings.Builder
	cmd.Stderr = &limitedWriter{w: &errBuf, limit: 8192}
	if err := cmd.Start(); err != nil {
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return err
	}

	pgid := cmd.Process.Pid
	if g, gerr := syscall.Getpgid(cmd.Process.Pid); gerr == nil {
		pgid = g
	}

	// Wait for /json/version on loopback
	verURL := fmt.Sprintf("http://127.0.0.1:%d/json/version", port)
	var wsDebugURL string
	httpCli := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			break
		}
		resp, gerr := httpCli.Get(verURL)
		if gerr == nil {
			var ver struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&ver)
			resp.Body.Close()
			if ver.WebSocketDebuggerURL != "" {
				wsDebugURL = ver.WebSocketDebuggerURL
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	if wsDebugURL == "" {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		_ = cmd.Wait()
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" {
			msg = "Chromium failed to expose DevTools WebSocket"
		}
		m.mu.Lock()
		m.lastError = msg
		m.mu.Unlock()
		return errors.New(msg)
	}

	wsConn, _, err := websocket.DefaultDialer.Dial(wsDebugURL, nil)
	if err != nil {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		_ = cmd.Wait()
		m.mu.Lock()
		m.lastError = err.Error()
		m.mu.Unlock()
		return err
	}
	wsConn.SetReadLimit(16 << 20)

	m.mu.Lock()
	m.cmd = cmd
	m.pgid = pgid
	m.debugPort = port
	m.cdpWS = wsConn
	m.tabs = map[string]*BrowserTabInfo{}
	m.sessions = map[string]string{}
	m.sessionToTgt = map[string]string{}
	m.activeTarget = ""
	m.activeSess = ""
	m.lastActivity = time.Now()
	m.lastError = ""
	m.mu.Unlock()

	go m.waitProcessLoop(cmd, pgid)
	go m.cdpReadLoop(wsConn)

	// Enable downloads, target discovery, and attach to initial page tab
	_, _ = m.cdpCall("", "Browser.setDownloadBehavior", map[string]any{
		"behavior":      "allowAndName",
		"downloadPath":  dlDir,
		"eventsEnabled": true,
	})
	_, _ = m.cdpCall("", "Target.setDiscoverTargets", map[string]any{"discover": true})

	resRaw, err := m.cdpCall("", "Target.getTargets", nil)
	if err == nil {
		var res struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				URL      string `json:"url"`
			} `json:"targetInfos"`
		}
		if json.Unmarshal(resRaw, &res) == nil {
			var firstPage string
			for _, ti := range res.TargetInfos {
				if ti.Type != "page" {
					continue
				}
				m.mu.Lock()
				m.tabs[ti.TargetID] = &BrowserTabInfo{
					TargetID: ti.TargetID,
					Title:    ti.Title,
					URL:      ti.URL,
				}
				m.mu.Unlock()
				if firstPage == "" {
					firstPage = ti.TargetID
				}
			}
			if firstPage == "" {
				_ = m.createTab("about:blank")
			} else {
				_ = m.activateTab(firstPage)
			}
		}
	}
	m.broadcastState()
	return nil
}

func linuxUnprivilegedUsernsOK(username string) bool {
	out, err := runCmd(2*time.Second, "su", "-s", "/bin/sh", username, "-c", "unshare -U true")
	_ = out
	return err == nil
}

type limitedWriter struct {
	w     io.Writer
	limit int
	n     int
}

func (lw *limitedWriter) Write(p []byte) (int, error) {
	if lw.n >= lw.limit {
		return len(p), nil
	}
	rem := lw.limit - lw.n
	if len(p) > rem {
		p = p[:rem]
	}
	n, err := lw.w.Write(p)
	lw.n += n
	return len(p), err
}

func (m *browserManager) waitProcessLoop(cmd *exec.Cmd, pgid int) {
	_ = cmd.Wait()
	m.mu.Lock()
	if m.cmd == cmd {
		m.cmd = nil
		m.pgid = 0
		m.debugPort = 0
		if m.cdpWS != nil {
			_ = m.cdpWS.Close()
			m.cdpWS = nil
		}
		m.tabs = map[string]*BrowserTabInfo{}
		m.sessions = map[string]string{}
		m.sessionToTgt = map[string]string{}
		m.activeTarget = ""
		m.activeSess = ""
	}
	m.mu.Unlock()
	_ = pgid
	m.broadcastState()
}

func (m *browserManager) stop() {
	m.mu.Lock()
	cmd := m.cmd
	pgid := m.pgid
	ws := m.cdpWS
	m.cmd = nil
	m.pgid = 0
	m.debugPort = 0
	m.cdpWS = nil
	m.tabs = map[string]*BrowserTabInfo{}
	m.sessions = map[string]string{}
	m.sessionToTgt = map[string]string{}
	m.activeTarget = ""
	m.activeSess = ""
	m.mu.Unlock()

	if ws != nil {
		_ = ws.Close()
	}
	if cmd != nil && pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		time.AfterFunc(1800*time.Millisecond, func() {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		})
	}
}

func (m *browserManager) cdpCall(sessionID, method string, params any) (json.RawMessage, error) {
	m.mu.Lock()
	ws := m.cdpWS
	m.mu.Unlock()
	if ws == nil {
		return nil, fmt.Errorf("browser is not running")
	}
	id := m.cdpSeq.Add(1)
	ch := make(chan cdpMsg, 1)
	m.pendingMu.Lock()
	m.pending[id] = ch
	m.pendingMu.Unlock()
	defer func() {
		m.pendingMu.Lock()
		delete(m.pending, id)
		m.pendingMu.Unlock()
	}()

	req := map[string]any{
		"id":     id,
		"method": method,
	}
	if sessionID != "" {
		req["sessionId"] = sessionID
	}
	if params != nil {
		req["params"] = params
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	m.cdpWriteMu.Lock()
	_ = ws.SetWriteDeadline(time.Now().Add(8 * time.Second))
	err = ws.WriteMessage(websocket.TextMessage, b)
	m.cdpWriteMu.Unlock()
	if err != nil {
		return nil, err
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("browser CDP connection closed")
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("CDP %s: %s", method, msg.Error.Message)
		}
		return msg.Result, nil
	case <-time.After(10 * time.Second):
		return nil, fmt.Errorf("CDP %s timed out", method)
	}
}

func (m *browserManager) cdpReadLoop(ws *websocket.Conn) {
	defer func() {
		m.pendingMu.Lock()
		for id, ch := range m.pending {
			close(ch)
			delete(m.pending, id)
		}
		m.pendingMu.Unlock()
	}()

	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			return
		}
		var msg cdpMsg
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			m.pendingMu.Lock()
			ch := m.pending[msg.ID]
			m.pendingMu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
			continue
		}
		m.handleCDPEvent(msg)
	}
}

func (m *browserManager) handleCDPEvent(msg cdpMsg) {
	switch msg.Method {
	case "Page.screencastFrame":
		var ev struct {
			Data      string `json:"data"`
			SessionID int64  `json:"sessionId"`
		}
		if json.Unmarshal(msg.Params, &ev) != nil || ev.Data == "" {
			return
		}
		// Acknowledge immediately so Chrome keeps streaming smoothly
		go func(cdpSess string, frameID int64) {
			_, _ = m.cdpCall(cdpSess, "Page.screencastFrameAck", map[string]any{"sessionId": frameID})
		}(msg.SessionID, ev.SessionID)

		m.mu.Lock()
		isActive := msg.SessionID == m.activeSess
		m.mu.Unlock()
		if !isActive {
			return
		}
		raw, err := base64.StdEncoding.DecodeString(ev.Data)
		if err != nil {
			return
		}
		m.broadcastFrame(raw)

	case "Page.frameNavigated":
		var ev struct {
			Frame struct {
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(msg.Params, &ev) != nil || ev.Frame.ParentID != "" {
			return
		}
		m.updateTabFromSession(msg.SessionID, "", ev.Frame.URL)

	case "Page.navigatedWithinDocument":
		var ev struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(msg.Params, &ev) == nil && ev.URL != "" {
			m.updateTabFromSession(msg.SessionID, "", ev.URL)
		}

	case "Target.targetCreated", "Target.targetInfoChanged":
		var ev struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(msg.Params, &ev) != nil || ev.TargetInfo.Type != "page" {
			return
		}
		tid := ev.TargetInfo.TargetID
		m.mu.Lock()
		_, existed := m.tabs[tid]
		m.tabs[tid] = &BrowserTabInfo{
			TargetID: tid,
			Title:    ev.TargetInfo.Title,
			URL:      ev.TargetInfo.URL,
			Active:   tid == m.activeTarget,
		}
		m.mu.Unlock()
		if !existed && msg.Method == "Target.targetCreated" {
			go func() {
				_ = m.activateTab(tid)
			}()
		} else {
			m.broadcastState()
		}

	case "Target.targetDestroyed":
		var ev struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(msg.Params, &ev) != nil {
			return
		}
		m.mu.Lock()
		sessID := m.sessions[ev.TargetID]
		delete(m.tabs, ev.TargetID)
		delete(m.sessions, ev.TargetID)
		if sessID != "" {
			delete(m.sessionToTgt, sessID)
		}
		needSwitch := m.activeTarget == ev.TargetID
		var nextTarget string
		if needSwitch {
			m.activeTarget = ""
			m.activeSess = ""
			for k := range m.tabs {
				nextTarget = k
				break
			}
		}
		m.mu.Unlock()
		if needSwitch && nextTarget != "" {
			go func() { _ = m.activateTab(nextTarget) }()
		} else {
			m.broadcastState()
		}

	case "Browser.downloadWillBegin":
		var ev struct {
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if json.Unmarshal(msg.Params, &ev) != nil || ev.GUID == "" {
			return
		}
		m.mu.Lock()
		m.activeDL[ev.GUID] = &BrowserDownloadItem{
			GUID:      ev.GUID,
			Filename:  sanitizeDownloadFilename(ev.SuggestedFilename),
			URL:       ev.URL,
			Source:    "browser",
			State:     "inProgress",
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		m.lastActivity = time.Now()
		m.mu.Unlock()
		m.broadcastDownloads()

	case "Browser.downloadProgress":
		var ev struct {
			GUID          string  `json:"guid"`
			TotalBytes    float64 `json:"totalBytes"`
			ReceivedBytes float64 `json:"receivedBytes"`
			State         string  `json:"state"` // inProgress | completed | canceled
		}
		if json.Unmarshal(msg.Params, &ev) != nil || ev.GUID == "" {
			return
		}
		m.mu.Lock()
		item, ok := m.activeDL[ev.GUID]
		if !ok {
			item = &BrowserDownloadItem{
				GUID:     ev.GUID,
				Filename: ev.GUID,
				Source:   "browser",
			}
			m.activeDL[ev.GUID] = item
		}
		item.TotalBytes = int64(ev.TotalBytes)
		item.ReceivedBytes = int64(ev.ReceivedBytes)
		item.State = ev.State
		item.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		dlDir := m.downloadsDir
		wantedName := item.Filename
		m.lastActivity = time.Now()
		m.mu.Unlock()

		if ev.State == "completed" && dlDir != "" {
			src := filepath.Join(dlDir, filepath.Base(ev.GUID))
			dst := uniqueDownloadPath(dlDir, wantedName)
			if err := os.Rename(src, dst); err == nil {
				m.mu.Lock()
				if cur := m.activeDL[ev.GUID]; cur != nil {
					cur.Filename = filepath.Base(dst)
				}
				m.mu.Unlock()
			}
		}
		m.broadcastDownloads()
	}
}

func (m *browserManager) updateTabFromSession(sessID, title, u string) {
	m.mu.Lock()
	tid := m.sessionToTgt[sessID]
	if tid != "" {
		if t := m.tabs[tid]; t != nil {
			if title != "" {
				t.Title = title
			}
			if u != "" {
				t.URL = u
			}
		}
	}
	m.mu.Unlock()
	m.broadcastState()
}

func (m *browserManager) attachTarget(targetID string) (string, error) {
	m.mu.Lock()
	sessID := m.sessions[targetID]
	m.mu.Unlock()
	if sessID != "" {
		return sessID, nil
	}

	raw, err := m.cdpCall("", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.SessionID == "" {
		return "", fmt.Errorf("attachToTarget missing sessionId")
	}

	m.mu.Lock()
	m.sessions[targetID] = res.SessionID
	m.sessionToTgt[res.SessionID] = targetID
	m.mu.Unlock()

	_, _ = m.cdpCall(res.SessionID, "Page.enable", nil)
	return res.SessionID, nil
}

func (m *browserManager) activateTab(targetID string) error {
	sessID, err := m.attachTarget(targetID)
	if err != nil {
		return err
	}

	m.mu.Lock()
	prevSess := m.activeSess
	m.activeTarget = targetID
	m.activeSess = sessID
	for k, t := range m.tabs {
		t.Active = (k == targetID)
	}
	w, h, dpr := m.viewW, m.viewH, m.viewDPR
	hasViewers := len(m.viewers) > 0
	m.lastActivity = time.Now()
	m.mu.Unlock()

	if prevSess != "" && prevSess != sessID {
		_, _ = m.cdpCall(prevSess, "Page.stopScreencast", nil)
	}
	_, _ = m.cdpCall("", "Target.activateTarget", map[string]any{"targetId": targetID})
	_, _ = m.cdpCall(sessID, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             w,
		"height":            h,
		"deviceScaleFactor": dpr,
		"mobile":            false,
	})
	if hasViewers {
		_ = m.startScreencast(sessID, w, h)
	}
	m.broadcastState()
	return nil
}

func (m *browserManager) createTab(rawURL string) error {
	u, err := validateBrowserURL(rawURL)
	if err != nil {
		return err
	}
	raw, err := m.cdpCall("", "Target.createTarget", map[string]any{"url": u})
	if err != nil {
		return err
	}
	var res struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.TargetID == "" {
		return fmt.Errorf("createTarget failed")
	}
	m.mu.Lock()
	if _, ok := m.tabs[res.TargetID]; !ok {
		m.tabs[res.TargetID] = &BrowserTabInfo{TargetID: res.TargetID, URL: u}
	}
	m.mu.Unlock()
	return m.activateTab(res.TargetID)
}

func (m *browserManager) closeTab(targetID string) error {
	m.mu.Lock()
	tabCount := len(m.tabs)
	m.mu.Unlock()
	if tabCount <= 1 {
		return m.navigate("about:blank")
	}
	_, err := m.cdpCall("", "Target.closeTarget", map[string]any{"targetId": targetID})
	return err
}

func (m *browserManager) startScreencast(sessID string, w, h int) error {
	if sessID == "" {
		return nil
	}
	if w < 320 {
		w = 1280
	}
	if h < 240 {
		h = 760
	}
	_, err := m.cdpCall(sessID, "Page.startScreencast", map[string]any{
		"format":        "jpeg",
		"quality":       70,
		"maxWidth":      w,
		"maxHeight":     h,
		"everyNthFrame": 1,
	})
	return err
}

func (m *browserManager) resize(w, h int, dpr float64) {
	if w < 360 {
		w = 360
	}
	if w > 1920 {
		w = 1920
	}
	if h < 280 {
		h = 280
	}
	if h > 1200 {
		h = 1200
	}
	if dpr < 1 || dpr > 2 {
		dpr = 1
	}

	m.mu.Lock()
	m.viewW, m.viewH, m.viewDPR = w, h, dpr
	sessID := m.activeSess
	hasViewers := len(m.viewers) > 0
	m.mu.Unlock()

	if sessID != "" {
		_, _ = m.cdpCall(sessID, "Emulation.setDeviceMetricsOverride", map[string]any{
			"width":             w,
			"height":            h,
			"deviceScaleFactor": dpr,
			"mobile":            false,
		})
		if hasViewers {
			_ = m.startScreencast(sessID, w, h)
		}
	}
}

func (m *browserManager) navigate(rawURL string) error {
	u, err := validateBrowserURL(rawURL)
	if err != nil {
		return err
	}
	if err := m.ensureStarted(); err != nil {
		return err
	}
	m.mu.Lock()
	sessID := m.activeSess
	m.lastActivity = time.Now()
	m.mu.Unlock()
	if sessID == "" {
		return m.createTab(u)
	}
	_, err = m.cdpCall(sessID, "Page.navigate", map[string]any{"url": u})
	return err
}

func (m *browserManager) historyStep(delta int) error {
	m.mu.Lock()
	sessID := m.activeSess
	m.lastActivity = time.Now()
	m.mu.Unlock()
	if sessID == "" {
		return nil
	}
	raw, err := m.cdpCall(sessID, "Page.getNavigationHistory", nil)
	if err != nil {
		return err
	}
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if json.Unmarshal(raw, &hist) != nil {
		return nil
	}
	idx := hist.CurrentIndex + delta
	if idx < 0 || idx >= len(hist.Entries) {
		return nil
	}
	_, err = m.cdpCall(sessID, "Page.navigateToHistoryEntry", map[string]any{"entryId": hist.Entries[idx].ID})
	return err
}

func (m *browserManager) snapshotState() map[string]any {
	m.ensureRuntimeDirs()
	bin := findBrowserBinary()

	m.mu.Lock()
	running := m.cmd != nil
	var tabs []BrowserTabInfo
	var activeURL string
	for _, t := range m.tabs {
		tabs = append(tabs, *t)
		if t.Active {
			activeURL = t.URL
		}
	}
	sbUser := m.sandboxUser
	dlDir := m.downloadsDir
	lastErr := m.lastError
	idleLeftSec := 0
	if running && !m.lastActivity.IsZero() {
		rem := browserIdleTimeout - time.Since(m.lastActivity)
		if rem > 0 {
			idleLeftSec = int(rem.Seconds())
		}
	}
	m.mu.Unlock()

	sort.Slice(tabs, func(i, j int) bool { return tabs[i].TargetID < tabs[j].TargetID })

	return map[string]any{
		"installed":       bin != "",
		"binary":          bin,
		"running":         running,
		"sandboxUser":     sbUser,
		"downloadsDir":    dlDir,
		"idleMinutes":     int(browserIdleTimeout / time.Minute),
		"idleLeftSeconds": idleLeftSec,
		"activeUrl":       activeURL,
		"tabs":            tabs,
		"downloads":       m.listDownloadsAndFiles(),
		"lastError":       lastErr,
	}
}

func (m *browserManager) listDownloadsAndFiles() map[string]any {
	m.mu.Lock()
	dlDir := m.downloadsDir
	var active []BrowserDownloadItem
	for _, d := range m.activeDL {
		if d.State == "inProgress" || d.State == "canceled" {
			active = append(active, *d)
		}
	}
	for _, d := range m.directDL {
		if d.State == "inProgress" || d.State == "canceled" {
			active = append(active, *d)
		}
	}
	m.mu.Unlock()

	sort.Slice(active, func(i, j int) bool { return active[i].UpdatedAt > active[j].UpdatedAt })

	var files []BrowserSavedFile
	if dlDir != "" {
		ents, err := os.ReadDir(dlDir)
		if err == nil {
			for _, e := range ents {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".tmp-") || strings.HasSuffix(e.Name(), ".crdownload") {
					continue
				}
				info, err := e.Info()
				if err != nil {
					continue
				}
				files = append(files, BrowserSavedFile{
					Name:    e.Name(),
					Size:    info.Size(),
					ModTime: info.ModTime().UTC().Format(time.RFC3339),
					Path:    filepath.Join(dlDir, e.Name()),
				})
			}
			sort.Slice(files, func(i, j int) bool { return files[i].ModTime > files[j].ModTime })
		}
	}
	return map[string]any{
		"active": active,
		"files":  files,
	}
}

func (m *browserManager) broadcastState() {
	st := m.snapshotState()
	pkt := map[string]any{
		"type":  "state",
		"state": st,
	}
	m.mu.Lock()
	list := make([]*browserWSClient, 0, len(m.viewers))
	for c := range m.viewers {
		list = append(list, c)
	}
	m.mu.Unlock()
	for _, c := range list {
		_ = c.sendJSON(pkt)
	}
}

func (m *browserManager) broadcastDownloads() {
	pkt := map[string]any{
		"type":      "downloads",
		"downloads": m.listDownloadsAndFiles(),
	}
	m.mu.Lock()
	list := make([]*browserWSClient, 0, len(m.viewers))
	for c := range m.viewers {
		list = append(list, c)
	}
	m.mu.Unlock()
	for _, c := range list {
		_ = c.sendJSON(pkt)
	}
}

func (m *browserManager) broadcastFrame(jpeg []byte) {
	m.mu.Lock()
	list := make([]*browserWSClient, 0, len(m.viewers))
	for c := range m.viewers {
		list = append(list, c)
	}
	m.mu.Unlock()
	for _, c := range list {
		_ = c.sendFrame(jpeg)
	}
}

func sanitizeDownloadFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	base = strings.ReplaceAll(base, "\x00", "")
	if base == "" || base == "." || base == ".." {
		return "download-" + time.Now().Format("20060102-150405")
	}
	return base
}

func uniqueDownloadPath(dir, name string) string {
	name = sanitizeDownloadFilename(name)
	cand := filepath.Join(dir, name)
	if _, err := os.Stat(cand); os.IsNotExist(err) {
		return cand
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		c := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Stat(c); os.IsNotExist(err) {
			return c
		}
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, time.Now().Unix(), ext))
}

func (m *browserManager) startDirectDownload(rawURL string) (BrowserDownloadItem, error) {
	u, err := validateBrowserURL(rawURL)
	if err != nil {
		return BrowserDownloadItem{}, err
	}
	if u == "about:blank" {
		return BrowserDownloadItem{}, fmt.Errorf("enter an http:// or https:// download URL")
	}
	m.ensureRuntimeDirs()

	parsed, _ := url.Parse(u)
	guessName := sanitizeDownloadFilename(filepath.Base(parsed.Path))
	if guessName == "/" || strings.HasPrefix(guessName, "download-") {
		guessName = sanitizeDownloadFilename(parsed.Host + ".bin")
	}

	guid := genRouterID("dl")
	item := &BrowserDownloadItem{
		GUID:      guid,
		Filename:  guessName,
		URL:       u,
		Source:    "direct",
		State:     "inProgress",
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	m.mu.Lock()
	dlDir := m.downloadsDir
	m.directDL[guid] = item
	m.lastActivity = time.Now()
	snap := *item
	m.mu.Unlock()
	m.broadcastDownloads()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			m.failDirectDL(guid, err)
			return
		}
		req.Header.Set("User-Agent", "Contabo-Monitor/1.5")
		cli := &http.Client{Timeout: 0}
		resp, err := cli.Do(req)
		if err != nil {
			m.failDirectDL(guid, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			m.failDirectDL(guid, fmt.Errorf("HTTP %d", resp.StatusCode))
			return
		}

		finalName := guessName
		if cd := resp.Header.Get("Content-Disposition"); cd != "" {
			if _, params, perr := mime.ParseMediaType(cd); perr == nil && params["filename"] != "" {
				finalName = sanitizeDownloadFilename(params["filename"])
			}
		} else if resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.Path != "" {
			if bn := sanitizeDownloadFilename(filepath.Base(resp.Request.URL.Path)); bn != "" && !strings.HasPrefix(bn, "download-") {
				finalName = bn
			}
		}

		tmpFile, err := os.CreateTemp(dlDir, ".tmp-*")
		if err != nil {
			m.failDirectDL(guid, err)
			return
		}
		tmpName := tmpFile.Name()
		defer func() { _ = os.Remove(tmpName) }()

		m.mu.Lock()
		if cur := m.directDL[guid]; cur != nil {
			cur.Filename = finalName
			if resp.ContentLength > 0 {
				cur.TotalBytes = resp.ContentLength
			}
		}
		m.mu.Unlock()

		buf := make([]byte, 64*1024)
		var recvd int64
		lastEmit := time.Now()
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := tmpFile.Write(buf[:n]); werr != nil {
					_ = tmpFile.Close()
					m.failDirectDL(guid, werr)
					return
				}
				recvd += int64(n)
				if time.Since(lastEmit) >= 350*time.Millisecond {
					m.mu.Lock()
					if cur := m.directDL[guid]; cur != nil {
						cur.ReceivedBytes = recvd
						cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
					}
					m.mu.Unlock()
					m.broadcastDownloads()
					lastEmit = time.Now()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				_ = tmpFile.Close()
				m.failDirectDL(guid, rerr)
				return
			}
		}
		_ = tmpFile.Close()
		_ = os.Chmod(tmpName, 0o640)
		dst := uniqueDownloadPath(dlDir, finalName)
		if err := os.Rename(tmpName, dst); err != nil {
			m.failDirectDL(guid, err)
			return
		}

		m.mu.Lock()
		if cur := m.directDL[guid]; cur != nil {
			cur.Filename = filepath.Base(dst)
			cur.ReceivedBytes = recvd
			cur.TotalBytes = recvd
			cur.State = "completed"
			cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		}
		m.mu.Unlock()
		m.broadcastState()
	}()

	return snap, nil
}

func (m *browserManager) failDirectDL(guid string, err error) {
	m.mu.Lock()
	if cur := m.directDL[guid]; cur != nil {
		cur.State = "canceled"
		cur.Error = err.Error()
		cur.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	m.mu.Unlock()
	m.broadcastDownloads()
}

// ---------- HTTP & WebSocket Handlers ----------

func handleBrowserState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, bm.snapshotState())
}

func handleBrowserStart(w http.ResponseWriter, r *http.Request) {
	if err := bm.ensureStarted(); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, bm.snapshotState())
}

func handleBrowserStop(w http.ResponseWriter, r *http.Request) {
	bm.stop()
	bm.broadcastState()
	writeJSON(w, bm.snapshotState())
}

func handleBrowserFetchURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	item, err := bm.startDirectDownload(req.URL)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "download": item})
}

func handleBrowserDownloadFile(w http.ResponseWriter, r *http.Request) {
	bm.ensureRuntimeDirs()
	name := sanitizeDownloadFilename(r.URL.Query().Get("file"))
	if name == "" || strings.HasPrefix(name, "download-") && r.URL.Query().Get("file") == "" {
		httpErr(w, 400, "file parameter required")
		return
	}
	bm.mu.Lock()
	dlDir := bm.downloadsDir
	bm.mu.Unlock()
	fp := filepath.Join(dlDir, name)
	st, err := os.Stat(fp)
	if err != nil || st.IsDir() {
		httpErr(w, 404, "file not found")
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, fp)
}

func handleBrowserDeleteFile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		httpErr(w, 400, "invalid JSON")
		return
	}
	base := filepath.Base(strings.TrimSpace(req.Name))
	if base == "" || base == "." || base == ".." {
		httpErr(w, 400, "invalid filename")
		return
	}
	bm.ensureRuntimeDirs()
	bm.mu.Lock()
	dlDir := bm.downloadsDir
	bm.mu.Unlock()
	if err := os.Remove(filepath.Join(dlDir, base)); err != nil {
		httpErr(w, 404, "delete failed: "+err.Error())
		return
	}
	bm.broadcastDownloads()
	writeJSON(w, map[string]any{"ok": true, "downloads": bm.listDownloadsAndFiles()})
}

func handleBrowserWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &browserWSClient{conn: conn}
	bm.mu.Lock()
	bm.viewers[client] = struct{}{}
	running := bm.cmd != nil
	sessID := bm.activeSess
	vw, vh := bm.viewW, bm.viewH
	bm.mu.Unlock()

	defer func() {
		bm.mu.Lock()
		delete(bm.viewers, client)
		noViewers := len(bm.viewers) == 0
		sID := bm.activeSess
		bm.mu.Unlock()
		if noViewers && sID != "" {
			_, _ = bm.cdpCall(sID, "Page.stopScreencast", nil)
		}
		_ = conn.Close()
	}()

	_ = client.sendJSON(map[string]any{"type": "state", "state": bm.snapshotState()})
	if running && sessID != "" {
		_ = bm.startScreencast(sessID, vw, vh)
	}

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var cmd struct {
			Action      string  `json:"action"`
			URL         string  `json:"url"`
			TargetID    string  `json:"targetId"`
			Width       int     `json:"width"`
			Height      int     `json:"height"`
			DPR         float64 `json:"dpr"`
			Type        string  `json:"type"`
			X           float64 `json:"x"`
			Y           float64 `json:"y"`
			DeltaX      float64 `json:"deltaX"`
			DeltaY      float64 `json:"deltaY"`
			Button      string  `json:"button"`
			ClickCount  int     `json:"clickCount"`
			Modifiers   int     `json:"modifiers"`
			Key         string  `json:"key"`
			Code        string  `json:"code"`
			Text        string  `json:"text"`
			WindowsCode int     `json:"windowsVirtualKeyCode"`
		}
		if json.Unmarshal(data, &cmd) != nil {
			continue
		}
		bm.touch()

		switch cmd.Action {
		case "start":
			if err := bm.ensureStarted(); err != nil {
				_ = client.sendJSON(map[string]any{"type": "error", "error": err.Error()})
				continue
			}
			bm.mu.Lock()
			s := bm.activeSess
			w0, h0 := bm.viewW, bm.viewH
			bm.mu.Unlock()
			_ = bm.startScreencast(s, w0, h0)
			_ = client.sendJSON(map[string]any{"type": "state", "state": bm.snapshotState()})

		case "stop":
			bm.stop()
			bm.broadcastState()

		case "navigate":
			if err := bm.navigate(cmd.URL); err != nil {
				_ = client.sendJSON(map[string]any{"type": "error", "error": err.Error()})
			}

		case "back":
			_ = bm.historyStep(-1)

		case "forward":
			_ = bm.historyStep(1)

		case "reload":
			bm.mu.Lock()
			s := bm.activeSess
			bm.mu.Unlock()
			if s != "" {
				_, _ = bm.cdpCall(s, "Page.reload", nil)
			}

		case "newTab":
			if err := bm.ensureStarted(); err != nil {
				_ = client.sendJSON(map[string]any{"type": "error", "error": err.Error()})
				continue
			}
			if err := bm.createTab(cmd.URL); err != nil {
				_ = client.sendJSON(map[string]any{"type": "error", "error": err.Error()})
			}

		case "switchTab":
			if cmd.TargetID != "" {
				_ = bm.activateTab(cmd.TargetID)
			}

		case "closeTab":
			if cmd.TargetID != "" {
				_ = bm.closeTab(cmd.TargetID)
			}

		case "resize":
			bm.resize(cmd.Width, cmd.Height, cmd.DPR)

		case "mouse":
			bm.mu.Lock()
			s := bm.activeSess
			bm.mu.Unlock()
			if s == "" {
				continue
			}
			btn := cmd.Button
			if btn == "" {
				btn = "none"
			}
			params := map[string]any{
				"type":      cmd.Type,
				"x":         cmd.X,
				"y":         cmd.Y,
				"button":    btn,
				"modifiers": cmd.Modifiers,
			}
			if cmd.Type == "mousePressed" || cmd.Type == "mouseReleased" {
				cc := cmd.ClickCount
				if cc < 1 {
					cc = 1
				}
				params["clickCount"] = cc
			}
			_, _ = bm.cdpCall(s, "Input.dispatchMouseEvent", params)

		case "wheel":
			bm.mu.Lock()
			s := bm.activeSess
			bm.mu.Unlock()
			if s == "" {
				continue
			}
			_, _ = mcdpWheel(s, cmd.X, cmd.Y, cmd.DeltaX, cmd.DeltaY, cmd.Modifiers)

		case "key":
			bm.mu.Lock()
			s := bm.activeSess
			bm.mu.Unlock()
			if s == "" {
				continue
			}
			params := map[string]any{
				"type":                  cmd.Type,
				"key":                   cmd.Key,
				"code":                  cmd.Code,
				"modifiers":             cmd.Modifiers,
				"windowsVirtualKeyCode": cmd.WindowsCode,
				"nativeVirtualKeyCode":  cmd.WindowsCode,
			}
			if cmd.Text != "" {
				params["text"] = cmd.Text
				params["unmodifiedText"] = cmd.Text
			}
			_, _ = bm.cdpCall(s, "Input.dispatchKeyEvent", params)

		case "paste":
			bm.mu.Lock()
			s := bm.activeSess
			bm.mu.Unlock()
			if s != "" && cmd.Text != "" {
				_, _ = bm.cdpCall(s, "Input.insertText", map[string]any{"text": cmd.Text})
			}
		}
	}
}

func mcdpWheel(sessID string, x, y, dx, dy float64, modifiers int) (json.RawMessage, error) {
	return bm.cdpCall(sessID, "Input.dispatchMouseEvent", map[string]any{
		"type":      "mouseWheel",
		"x":         x,
		"y":         y,
		"deltaX":    dx,
		"deltaY":    dy,
		"modifiers": modifiers,
	})
}
