package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuotos/kudzu/internal/googleauth/googleauthtest"
)

// uiDo sends a request to the router with the board's headers. Extra headers
// override or add to the defaults; an empty value removes a header.
func uiDo(t *testing.T, h http.Handler, method, path, token string, body any, hdr map[string]string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Kudzu-UI", "1")
	for k, v := range hdr {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

func googleToken(t *testing.T, iss *googleauthtest.Issuer) string {
	t.Helper()
	return iss.Token(t, googleauthtest.Good(testClientID, testEmail, testDomain))
}

func TestUILoginRedirects(t *testing.T) {
	h, _ := newGoogleRouter(t)
	rec, _ := uiDo(t, h, "GET", "/ui/login", "", nil, nil)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/ui" {
		t.Fatalf("code=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestWhoami(t *testing.T) {
	h, iss := newGoogleRouter(t)
	rec, out := uiDo(t, h, "GET", "/ui/api/whoami", googleToken(t, iss), nil, nil)
	if rec.Code != http.StatusOK || out["email"] != testEmail {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	rec, _ = uiDo(t, h, "GET", "/ui/api/whoami", "", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: code=%d", rec.Code)
	}
}

func TestUIAPIFreezeRecordsEmail(t *testing.T) {
	h, iss := newGoogleRouter(t)
	tok := googleToken(t, iss)
	rec, out := uiDo(t, h, "POST", "/ui/api/gate/freeze", tok, map[string]any{
		"service": "orders", "env": "production", "reason": "incident", "actor": "x",
	}, nil)
	if rec.Code != http.StatusOK || out["actor"] != testEmail {
		t.Fatalf("freeze: code=%d body=%s", rec.Code, rec.Body)
	}
	rec, _ = uiDo(t, h, "POST", "/ui/api/gate/unfreeze", tok, map[string]any{
		"service": "orders", "env": "production",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("unfreeze: code=%d body=%s", rec.Code, rec.Body)
	}
}

func TestUIAPISchedules(t *testing.T) {
	h, iss := newGoogleRouter(t)
	tok := googleToken(t, iss)
	rec, _ := uiDo(t, h, "POST", "/ui/api/schedules", tok, map[string]any{
		"service": "orders", "env": "production", "id": "s1", "reason": "weekend",
		"cron": "0 18 * * 5", "duration_seconds": 3600,
	}, nil)
	if rec.Code/100 != 2 {
		t.Fatalf("add: code=%d body=%s", rec.Code, rec.Body)
	}
	rec, _ = uiDo(t, h, "GET", "/v1/schedules?service=orders&env=production", tok, nil, nil)
	if !strings.Contains(rec.Body.String(), `"s1"`) {
		t.Fatalf("schedule not listed: %s", rec.Body)
	}
	rec, _ = uiDo(t, h, "DELETE", "/ui/api/schedules/s1?service=orders&env=production", tok, nil, nil)
	if rec.Code/100 != 2 {
		t.Fatalf("delete: code=%d body=%s", rec.Code, rec.Body)
	}
	rec, _ = uiDo(t, h, "GET", "/v1/schedules?service=orders&env=production", tok, nil, nil)
	if strings.Contains(rec.Body.String(), `"s1"`) {
		t.Fatalf("schedule still listed: %s", rec.Body)
	}
}

func TestUIAPIRejectsSharedToken(t *testing.T) {
	h, _ := newGoogleRouter(t)
	for _, tc := range []struct{ method, path string }{
		{"POST", "/ui/api/gate/freeze"},
		{"GET", "/ui/api/whoami"},
	} {
		rec, _ := uiDo(t, h, tc.method, tc.path, testToken, map[string]any{"service": "a", "env": "b"}, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: code=%d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestUIAPIRequiresUIHeader(t *testing.T) {
	h, iss := newGoogleRouter(t)
	rec, _ := uiDo(t, h, "POST", "/ui/api/gate/freeze", googleToken(t, iss),
		map[string]any{"service": "orders", "env": "production", "reason": "r"},
		map[string]string{"X-Kudzu-UI": ""})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("code=%d, want 403", rec.Code)
	}
}

func TestUIAPIRejectsCrossSiteWrites(t *testing.T) {
	h, iss := newGoogleRouter(t)
	tok := googleToken(t, iss)
	for site, want := range map[string]int{
		"cross-site":  http.StatusForbidden,
		"same-site":   http.StatusForbidden,
		"same-origin": http.StatusOK,
	} {
		rec, _ := uiDo(t, h, "POST", "/ui/api/gate/freeze", tok,
			map[string]any{"service": "orders", "env": "production", "reason": "r"},
			map[string]string{"Sec-Fetch-Site": site})
		if rec.Code != want {
			t.Errorf("Sec-Fetch-Site %s: code=%d, want %d", site, rec.Code, want)
		}
	}
}

func TestUIRoutesAbsentWhenGoogleOff(t *testing.T) {
	h := newUIWritesRouter()
	for _, p := range []string{"/ui/login", "/ui/api/whoami"} {
		rec, _ := uiDo(t, h, "GET", p, "", nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: code=%d, want 404", p, rec.Code)
		}
	}
}

// routeRecorder is an observer that remembers the route labels it was given.
type routeRecorder struct{ routes []string }

func (r *routeRecorder) Observe(_, route string, _ int, _ time.Duration) {
	r.routes = append(r.routes, route)
}

func TestUIAPIRoutesAreLabelledByPathOnly(t *testing.T) {
	rr := &routeRecorder{}
	h, iss, _ := newGoogleRouterLogged(t, false, nil, rr)
	tok := googleToken(t, iss)

	uiDo(t, h, "GET", "/ui/api/whoami", tok, nil, nil)
	uiDo(t, h, "POST", "/ui/api/gate/freeze", tok,
		map[string]any{"service": "orders", "env": "production", "reason": "incident"}, nil)
	uiDo(t, h, "DELETE", "/ui/api/schedules/abc", tok, nil, nil)

	want := []string{"/ui/api/whoami", "/ui/api/gate/freeze", "/ui/api/schedules/{id}"}
	if strings.Join(rr.routes, ",") != strings.Join(want, ",") {
		t.Fatalf("routes = %v, want %v", rr.routes, want)
	}
}
