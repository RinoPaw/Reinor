package oauthlocal

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDCRClientAuthentication(t *testing.T) {
	const callback = "https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-0123456789abcdef01234567"
	owner := strings.Repeat("o", 64)
	for _, requested := range []string{"", authBasic, authPost, authNone} {
		t.Run("method_"+requested, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "clients.json")
			s, err := newTestPrimary(owner, file)
			if err != nil {
				t.Fatal(err)
			}
			meta := map[string]any{"redirect_uris": []string{callback}, "client_name": "Gemini", "extra": "accepted"}
			method := requested
			if method == "" {
				method = authBasic
			} else {
				meta["token_endpoint_auth_method"] = method
			}
			data, _ := json.Marshal(meta)
			reg := httptest.NewRecorder()
			s.Register(reg, httptest.NewRequest("POST", "/register", bytes.NewReader(data)))
			if reg.Code != 201 || reg.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("registration: %d", reg.Code)
			}
			var info map[string]any
			if err := json.Unmarshal(reg.Body.Bytes(), &info); err != nil {
				t.Fatal(err)
			}
			id, _ := info["client_id"].(string)
			secret, issued := info["client_secret"].(string)
			if id == "" || info["token_endpoint_auth_method"] != method || issued != (method != authNone) {
				t.Fatal("unexpected registration metadata")
			}
			stored, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if issued && (len(secret) < 43 || bytes.Contains(stored, []byte(secret)) || info["client_secret_expires_at"] != float64(0)) {
				t.Fatal("invalid secret handling")
			}
			s, err = newTestPrimary(owner, file)
			if err != nil {
				t.Fatal(err)
			}
			verifier := strings.Repeat("d", 43)
			digest := sha256.Sum256([]byte(verifier))
			s.codes["grant"] = Code{ClientID: id, Redirect: callback, Challenge: base64.RawURLEncoding.EncodeToString(digest[:]), Expires: time.Now().Add(time.Minute)}
			form := url.Values{"grant_type": {"authorization_code"}, "code": {"grant"}, "redirect_uri": {callback}, "code_verifier": {verifier}}
			exchange := func(mode, password string, status int) string {
				t.Helper()
				f, _ := url.ParseQuery(form.Encode())
				if mode != authBasic {
					f.Set("client_id", id)
				}
				if mode == authPost || mode == "mixed" {
					f.Set("client_secret", password)
				}
				if mode == "dup" {
					f.Add("client_id", id)
				}
				r := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(f.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				if mode == authBasic || mode == "mixed" {
					r.SetBasicAuth(id, password)
				}
				rr := httptest.NewRecorder()
				s.Token(rr, r)
				if rr.Code != status {
					t.Fatalf("%s via %s: got %d want %d", form.Get("grant_type"), mode, rr.Code, status)
				}
				var result struct {
					Refresh string `json:"refresh_token"`
					Access  string `json:"access_token"`
					Error   string `json:"error"`
				}
				if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if status == 401 && result.Error != "invalid_client" {
					t.Fatal("incorrect client error")
				}
				if status == 200 && (!s.ValidAccess(result.Access) || result.Refresh == "") {
					t.Fatal("invalid grants")
				}
				return result.Refresh
			}
			for _, mode := range []string{authBasic, authPost, authNone, "mixed", "dup"} {
				if mode != method {
					exchange(mode, secret, 401)
				}
			}
			if issued {
				exchange(method, "wrong", 401)
			}
			form.Set("code_verifier", strings.Repeat("z", 43))
			exchange(method, secret, 400)
			form.Set("code_verifier", verifier)
			result := exchange(method, secret, 200)
			exchange(method, secret, 400)
			form = url.Values{"grant_type": {"refresh_token"}, "refresh_token": {result}}
			if issued {
				exchange(authNone, "", 401)
				exchange(method, "wrong", 401)
			}
			exchange(method, secret, 200)
		})
	}
}

func TestDCRRejectInvalidMethods(t *testing.T) {
	s, err := newTestPrimary(strings.Repeat("o", 64), filepath.Join(t.TempDir(), "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{`""`, `"unsupported"`, `null`, `42`} {
		body := `{"redirect_uris":["https://example.org/cb"],"token_endpoint_auth_method":` + v + `}`
		w := httptest.NewRecorder()
		s.Register(w, httptest.NewRequest("POST", "/register", strings.NewReader(body)))
		if w.Code != 400 || len(s.clients) != 0 {
			t.Fatalf("accepted %s", v)
		}
	}
}
