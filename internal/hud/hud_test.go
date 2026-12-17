package hud

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/david0077/agentmesh/internal/agent"
	"github.com/david0077/agentmesh/internal/config"
	"github.com/david0077/agentmesh/internal/oauth"
)

func TestHUDAuthAndRunsAPI(t *testing.T) {
	stateDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	authSrv, _, err := oauth.NewServer("https://agent.omji.top", stateDir, false)
	if err != nil {
		t.Fatalf("oauth: %v", err)
	}
	mgr := agent.NewManager(cfg)
	defer mgr.Close()
	h := NewHandler(authSrv, mgr, true)
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)

	// Unauthenticated /hud shows login form
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/hud", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hud/login") {
		t.Fatalf("expected login page, got %d", rec.Code)
	}

	// Unauthenticated /hud/api/runs gets 401
	recAPI := httptest.NewRecorder()
	mux.ServeHTTP(recAPI, httptest.NewRequest("GET", "/hud/api/runs", nil))
	if recAPI.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", recAPI.Code)
	}

	// Authenticated /hud/api/runs returns 200
	reqOK := httptest.NewRequest("GET", "/hud/api/runs", nil)
	cookies := httptest.NewRecorder()
	authSrv.IssueHUDCookie(cookies, true, false)
	reqOK.AddCookie(cookies.Result().Cookies()[0])
	recOK := httptest.NewRecorder()
	mux.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || !strings.Contains(recOK.Body.String(), `"runs"`) {
		t.Fatalf("expected 200 runs JSON, got %d: %s", recOK.Code, recOK.Body.String())
	}
}

func TestDesktopAndTunnelBoundary(t *testing.T) {
	auth, secret, err := oauth.NewServer("https://agent.omji.top", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(auth, nil, true)
	for _, local := range []bool{true, false} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:57100/hud/login", strings.NewReader("passphrase="+secret.AdminPassphrase))
		req.RemoteAddr = "127.0.0.1:45000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if !local {
			req.Host = "agent.omji.top"
			req.Header.Set("Cf-Ray", "example")
		}
		w := httptest.NewRecorder()
		handler.handleLogin(w, req)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Secure == local || !cookies[0].HttpOnly {
			t.Fatal("wrong cookie attributes")
		}
		req.AddCookie(cookies[0])
		if _, ok := auth.ValidateHUD(req); !ok {
			t.Fatal("login failed")
		}
		if !local {
			blocked := httptest.NewRecorder()
			handler.handleRun(blocked, req)
			if blocked.Code != 403 {
				t.Fatal("public dispatch accepted")
			}
			req.Header.Del("Cf-Ray")
			req.Host = "127.0.0.1:57100"
		} else {
			req.Header.Set("X-Forwarded-For", "example")
		}
		if _, ok := auth.ValidateHUD(req); ok {
			t.Fatal("cookie crossed trust boundary")
		}
	}
}

func TestV3LocalControlEndpointsRejectPublicTunnel(t *testing.T) {
	stateDir := t.TempDir()
	projDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.StateDir = stateDir
	cfg.Projects = []config.Project{{ID: "test", Name: "Test", Path: projDir}}
	cfg.DefaultProject = "test"
	cfg.AllowedRoots = []string{projDir}

	authSrv, _, err := oauth.NewServer("https://agent.omji.top", stateDir, true)
	if err != nil {
		t.Fatal(err)
	}
	mgr := agent.NewManager(cfg)
	defer mgr.Close()
	mux := http.NewServeMux()
	NewHandler(authSrv, mgr, true).RegisterRoutes(mux)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{"GET", "/hud/api/permissions"},
		{"POST", "/hud/api/permissions/decide"},
		{"POST", "/hud/api/merge"},
		{"POST", "/hud/api/cleanup"},
	} {
		req := httptest.NewRequest(tc.method, "https://agent.omji.top"+tc.path, strings.NewReader(`{}`))
		req.Header.Set("CF-Connecting-IP", "203.0.113.10")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s from public tunnel expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}
}
