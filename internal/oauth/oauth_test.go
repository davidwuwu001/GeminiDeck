package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestOAuthFlowPKCEAndMultiRedirect(t *testing.T) {
	stateDir := t.TempDir()
	srv, secrets, err := NewServer("https://agent.omji.top", stateDir, true)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	redirectA := "https://oauth-redirect.googleusercontent.com/r/account-a"
	redirectB := "https://oauth-redirect.googleusercontent.com/r/account-b"
	if err := srv.AddRedirectURI(secrets.ClientID, redirectA); err != nil {
		t.Fatalf("AddRedirectURI A: %v", err)
	}
	if err := srv.AddRedirectURI(secrets.ClientID, redirectB); err != nil {
		t.Fatalf("AddRedirectURI B: %v", err)
	}

	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)

	// Anti-case: unregistered redirect URI rejected
	badReq := httptest.NewRequest("GET", "/oauth/authorize?client_id="+secrets.ClientID+"&redirect_uri=https://evil.example/cb", nil)
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unregistered redirect_uri, got %d", badRec.Code)
	}

	// Issue authorization code with PKCE S256
	verifier := "test-verifier-1234567890-abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	form := url.Values{
		"client_id":             {secrets.ClientID},
		"redirect_uri":          {redirectA},
		"state":                 {"st123"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"passphrase":            {secrets.AdminPassphrase},
	}
	for k, v := range map[string]string{"code_challenge": "", "code_challenge_method": "plain", "resource": "https://other.example/mcp", "scope": "other"} {
		bad, _ := url.ParseQuery(form.Encode())
		bad.Set(k, v)
		if srv.validGrant(bad, true) {
			t.Fatal("accepted invalid " + k)
		}
	}
	authReq := httptest.NewRequest("POST", "/oauth/authorize", strings.NewReader(form.Encode()))
	authReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	authRec := httptest.NewRecorder()
	mux.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d: %s", authRec.Code, authRec.Body.String())
	}
	loc, _ := url.Parse(authRec.Header().Get("Location"))
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "st123" {
		t.Fatalf("missing code/state in redirect: %s", loc)
	}

	// Anti-case: wrong PKCE verifier rejected
	badTokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {secrets.ClientID},
		"client_secret": {secrets.ClientSecret},
		"redirect_uri":  {redirectA},
		"code_verifier": {"wrong-verifier"},
	}
	badTokReq := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(badTokForm.Encode()))
	badTokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badTokRec := httptest.NewRecorder()
	mux.ServeHTTP(badTokRec, badTokReq)
	if badTokRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for wrong PKCE verifier, got %d", badTokRec.Code)
	}

	// Valid exchange
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {secrets.ClientID},
		"client_secret": {secrets.ClientSecret},
		"redirect_uri":  {redirectA},
		"code_verifier": {verifier},
	}
	for _, k := range []string{"client_secret", "client_id", "redirect_uri"} {
		bad, _ := url.ParseQuery(tokForm.Encode())
		bad.Del(k)
		rejectToken(t, mux, bad)
	}
	tokReq := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokRec := httptest.NewRecorder()
	mux.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp map[string]any
	if err := json.Unmarshal(tokRec.Body.Bytes(), &tokResp); err != nil {
		t.Fatalf("decode token resp: %v", err)
	}
	accessToken := tokResp["access_token"].(string)
	refreshToken := tokResp["refresh_token"].(string)

	// Bearer validation succeeds
	checkReq := httptest.NewRequest("POST", "/mcp", nil)
	checkReq.Header.Set("Authorization", "Bearer "+accessToken)
	if _, ok := srv.ValidateBearer(checkReq); !ok {
		t.Fatalf("expected issued access_token to be valid")
	}

	// Refresh rotation works and old refresh token is invalidated
	refForm := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_secret": {secrets.ClientSecret},
		"client_id":     {secrets.ClientID},
	}
	missing, _ := url.ParseQuery(refForm.Encode())
	missing.Del("client_secret")
	rejectToken(t, mux, missing)
	refReq := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(refForm.Encode()))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refRec := httptest.NewRecorder()
	mux.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusOK {
		t.Fatalf("expected refresh 200, got %d: %s", refRec.Code, refRec.Body.String())
	}
	refReq2 := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(refForm.Encode()))
	refReq2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refRec2 := httptest.NewRecorder()
	mux.ServeHTTP(refRec2, refReq2)
	if refRec2.Code != http.StatusBadRequest {
		t.Fatalf("expected rotated old refresh_token to fail, got %d", refRec2.Code)
	}
}
func rejectToken(t *testing.T, mux *http.ServeMux, form url.Values) {
	r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 401 && w.Code != 400 {
		t.Fatalf("invalid grant accepted: %d", w.Code)
	}
}
func TestCredentialBoundaries(t *testing.T) {
	srv, sec, err := NewServer("https://agent.omji.top", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	if srv.AddRedirectURI("", "https://other.example/r/a") == nil {
		t.Fatal("foreign callback")
	}
	w := httptest.NewRecorder()
	srv.IssueHUDCookie(w, true, false)
	r := httptest.NewRequest("POST", "https://agent.omji.top/mcp", nil)
	r.RemoteAddr = "127.0.0.1:50721"
	c := w.Result().Cookies()[0]
	r.AddCookie(c)
	if _, ok := srv.ValidateBearer(r); ok {
		t.Fatal("HUD cookie accepted as MCP")
	}
	for _, token := range []string{sec.LocalBearer, c.Value} {
		r.Header.Set("Authorization", "Bearer "+token)
		if _, ok := srv.ValidateBearer(r); ok {
			t.Fatal("public credential confusion")
		}
	}
	r.Host = "127.0.0.1:57100"
	r.Header.Set("Cf-Ray", "test")
	r.Header.Set("Authorization", "Bearer "+sec.LocalBearer)
	if _, ok := srv.ValidateBearer(r); ok {
		t.Fatal("forwarded local bearer")
	}
}
