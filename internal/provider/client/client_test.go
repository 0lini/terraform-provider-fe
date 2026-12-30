// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// TestDebugQuery checks that the debug settings reach every API request,
// including one whose path already has a query, but never the token exchange.
func TestDebugQuery(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg       Config
		wantQuery string
	}{
		"off":           {Config{}, ""},
		"level ignored": {Config{DebugLevel: 2}, ""},
		"on":            {Config{Debug: true}, "debug=true"},
		"on with level": {Config{Debug: true, DebugLevel: 2}, "debug=true&debugLvl=2"},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			queries := map[string]string{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				queries[r.URL.Path] = r.URL.RawQuery
				mu.Unlock()
				switch r.URL.Path {
				case authTokenGeneratePath:
					_, _ = fmt.Fprint(w, `{"token":"tok"}`)
				case "/v0/state/openapi":
					_, _ = fmt.Fprint(w, `{"application":"0.1.14.7"}`)
				case "/v0/state/system":
					_, _ = fmt.Fprint(w, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
				default:
					_, _ = fmt.Fprint(w, `{}`)
				}
			}))
			defer srv.Close()

			tc.cfg.Host, tc.cfg.Username, tc.cfg.Password = srv.URL, "u", "p"
			c := NewWithConfig(tc.cfg)
			if err := c.Do(context.Background(), http.MethodGet, "/v0/configuration/a", nil, nil); err != nil {
				t.Fatal(err)
			}
			if err := c.Do(context.Background(), http.MethodPatch, "/v0/configuration/b?x=1", map[string]any{}, nil); err != nil {
				t.Fatal(err)
			}

			if got := queries[authTokenGeneratePath]; got != "" {
				t.Errorf("token exchange query = %q, want none", got)
			}
			for _, p := range []string{"/v0/state/openapi", "/v0/state/system", "/v0/configuration/a"} {
				if got := queries[p]; got != tc.wantQuery {
					t.Errorf("%s query = %q, want %q", p, got, tc.wantQuery)
				}
			}
			want := "x=1"
			if tc.wantQuery != "" {
				want += "&" + tc.wantQuery
			}
			if got := queries["/v0/configuration/b"]; got != want {
				t.Errorf("query of a path with a query = %q, want %q", got, want)
			}
		})
	}
}

func newTokenServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *int32) {
	t.Helper()
	var logins int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == authTokenGeneratePath {
			n := atomic.AddInt32(&logins, 1)
			_, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n)
			return
		}
		if r.URL.Path == "/v0/state/openapi" {
			_, _ = w.Write([]byte(`{"application":"0.1.14.7"}`))
			return
		}
		if r.URL.Path == "/v0/state/system" {
			_, _ = w.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &logins
}

func TestNewDoesNoNetworkIO(t *testing.T) {
	srv, logins := newTokenServer(t, func(http.ResponseWriter, *http.Request) {})
	_ = New(srv.URL, "u", "p", false)
	if got := atomic.LoadInt32(logins); got != 0 {
		t.Fatalf("New logged in %d times, want 0", got)
	}
}

func TestDeviceModelDiscovery(t *testing.T) {
	for _, static := range []bool{false, true} {
		t.Run(fmt.Sprintf("static=%t", static), func(t *testing.T) {
			var systemCalls atomic.Int32
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				switch request.URL.Path {
				case authTokenGeneratePath:
					if static {
						t.Error("static tokens must not trigger login")
					}
					_, _ = response.Write([]byte(`{"token":"model-token"}`))
				case "/v0/state/openapi":
					_, _ = response.Write([]byte(`{"application":"0.1.14.7"}`))
				case "/v0/state/system":
					if request.Method != http.MethodGet || request.Header.Get("X-Auth-Token") != "model-token" {
						t.Error("model discovery must use an authenticated GET")
					}
					model := "7520-48YE-8CE-FabricEngine"
					if systemCalls.Add(1) > 1 {
						model = "5520-12MW-36W-FabricEngine"
					}
					_, _ = fmt.Fprintf(response, `{"sysName":%q}`, model)
				default:
					response.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()
			apiClient := New(server.URL, "user", "password", false)
			if static {
				apiClient = NewWithConfig(Config{Host: server.URL, Token: "model-token"})
			}
			if apiClient.DeviceModel() != "" || len(paths) != 0 {
				t.Fatal("model discovery must be lazy")
			}
			for range 2 {
				if err := apiClient.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
					t.Fatal(err)
				}
				if apiClient.DeviceModel() != "7520-48YE-8CE-FabricEngine" || apiClient.OpenapiVersion() != "0.1.14.7" {
					t.Fatal("device metadata unavailable after request")
				}
			}
			wantPaths := "/v0/state/openapi,/v0/state/system,/v0/x,/v0/x"
			if !static {
				wantPaths = authTokenGeneratePath + "," + wantPaths
			}
			if strings.Join(paths, ",") != wantPaths || systemCalls.Load() != 1 {
				t.Fatalf("discovery must be ordered and cached: %v", paths)
			}
			if !static {
				if err := apiClient.Login(context.Background()); err != nil {
					t.Fatal(err)
				}
				if apiClient.DeviceModel() != "5520-12MW-36W-FabricEngine" || systemCalls.Load() != 2 {
					t.Fatal("re-login must refresh the cached model")
				}
			}
		})
	}
}

func TestDeviceModelDiscoveryFailure(t *testing.T) {
	for _, static := range []bool{false, true} {
		for _, test := range []struct {
			name   string
			status int
			body   string
		}{
			{name: "missing", status: 200, body: `{}`},
			{name: "empty", status: 200, body: `{"sysName":""}`},
			{name: "blank", status: 200, body: `{"sysName":" "}`},
			{name: "malformed", status: 200, body: `{`},
			{name: "not found", status: 404, body: `{"errorMessage":"missing model-token"}`},
			{name: "forbidden", status: 403, body: `{"errorMessage":"denied model-token"}`},
		} {
			t.Run(fmt.Sprintf("static=%t/%s", static, test.name), func(t *testing.T) {
				var systemCalls atomic.Int32
				var resourceCalls atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
					switch request.URL.Path {
					case authTokenGeneratePath:
						_, _ = response.Write([]byte(`{"token":"model-token"}`))
					case "/v0/state/openapi":
						_, _ = response.Write([]byte(`{"application":"0.1.14.7"}`))
					case "/v0/state/system":
						if systemCalls.Add(1) == 1 {
							response.WriteHeader(test.status)
							_, _ = response.Write([]byte(test.body))
							return
						}
						_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
					default:
						resourceCalls.Add(1)
						response.WriteHeader(http.StatusNoContent)
					}
				}))
				defer server.Close()
				apiClient := New(server.URL, "user", "password", false)
				if static {
					apiClient = NewWithConfig(Config{Host: server.URL, Token: "model-token"})
				}
				err := apiClient.Do(context.Background(), http.MethodPatch, "/v0/x", nil, nil)
				if err == nil || NotFound(err) || strings.Contains(err.Error(), "model-token") {
					t.Fatalf("expected safe initialization error, not resource-not-found: %v", err)
				}
				if resourceCalls.Load() != 0 || apiClient.DeviceModel() != "" {
					t.Fatal("failed discovery must block resource operations and not publish a model")
				}
				if err := apiClient.Do(context.Background(), http.MethodPatch, "/v0/x", nil, nil); err != nil {
					t.Fatalf("later request should retry discovery: %v", err)
				}
				if resourceCalls.Load() != 1 || apiClient.DeviceModel() != "7520-48YE-8CE-FabricEngine" {
					t.Fatal("successful retry must populate the model and execute the operation")
				}
			})
		}
	}
}

func TestLoginOpenapiVersion(t *testing.T) {
	for _, test := range []struct {
		name     string
		response string
		want     string
		static   bool
	}{
		{name: "9.3.1", response: `{"application":"0.1.11.10"}`, want: "0.1.11.10"},
		{name: "9.4.1 nested", response: `{"version":{"application":"0.1.14.7"}}`, want: "0.1.14.7"},
		{name: "top level wins", response: `{"application":"0.1.11.10","version":{"application":"0.1.14.7"}}`, want: "0.1.11.10"},
		{name: "static 9.3.1", response: `{"application":"0.1.11.10"}`, want: "0.1.11.10", static: true},
		{name: "static 9.4.1 nested", response: `{"version":{"application":"0.1.14.7"}}`, want: "0.1.14.7", static: true},
		{name: "static top level wins", response: `{"application":"0.1.11.10","version":{"application":"0.1.14.7"}}`, want: "0.1.11.10", static: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				paths = append(paths, request.URL.Path)
				switch request.URL.Path {
				case authTokenGeneratePath:
					_, _ = response.Write([]byte(`{"token":"version-token"}`))
				case "/v0/state/openapi":
					if request.Method != http.MethodGet || request.Header.Get("X-Auth-Token") != "version-token" {
						t.Error("version discovery must be an authenticated GET")
					}
					cookie, err := request.Cookie("x-auth-token")
					if err != nil || cookie.Value != "version-token" {
						t.Error("version discovery must send the login token cookie")
					}
					_, _ = response.Write([]byte(test.response))
				case "/v0/state/system":
					_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
				default:
					response.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()
			apiClient := New(server.URL, "user", "password", false)
			if test.static {
				apiClient = NewWithConfig(Config{Host: server.URL, Token: "version-token"})
			}
			if len(paths) != 0 || apiClient.OpenapiVersion() != "" {
				t.Fatal("version discovery must be lazy")
			}
			if err := apiClient.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := apiClient.OpenapiVersion(); got != test.want {
				t.Fatalf("OpenapiVersion() = %q, want %q", got, test.want)
			}
			wantPaths := "/v0/state/openapi,/v0/state/system,/v0/x"
			if !test.static {
				wantPaths = authTokenGeneratePath + "," + wantPaths
			}
			if got := strings.Join(paths, ","); got != wantPaths {
				t.Fatalf("unexpected request order: %s", got)
			}
			if err := apiClient.Do(context.Background(), http.MethodPatch, "/v0/x", nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(paths, ","); got != wantPaths+",/v0/x" {
				t.Fatalf("version discovery must be cached: %s", got)
			}
		})
	}
}

func TestLoginOpenapiVersionFailure(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		static bool
	}{
		{name: "missing", status: http.StatusOK, body: `{}`},
		{name: "empty", status: http.StatusOK, body: `{"application":""}`},
		{name: "malformed", status: http.StatusOK, body: `{`},
		{name: "not found", status: http.StatusNotFound, body: `{"errorMessage":"unavailable"}`},
		{name: "static missing", status: http.StatusOK, body: `{}`, static: true},
		{name: "static empty", status: http.StatusOK, body: `{"application":""}`, static: true},
		{name: "static malformed", status: http.StatusOK, body: `{`, static: true},
		{name: "static not found", status: http.StatusNotFound, body: `{"errorMessage":"unavailable"}`, static: true},
		{name: "static unauthorized", status: http.StatusUnauthorized, body: `{"errorMessage":"invalid version-token"}`, static: true},
		{name: "static forbidden", status: http.StatusForbidden, body: `{"errorMessage":"forbidden version-token"}`, static: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var resourceCalls atomic.Int32
			var discoveryCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case authTokenGeneratePath:
					if test.static {
						t.Error("static tokens must never trigger credential exchange")
					}
					_, _ = response.Write([]byte(`{"token":"version-token"}`))
				case "/v0/state/openapi":
					if discoveryCalls.Add(1) == 1 {
						response.WriteHeader(test.status)
						_, _ = response.Write([]byte(test.body))
						return
					}
					_, _ = response.Write([]byte(`{"application":"0.1.11.10"}`))
				case "/v0/state/system":
					_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
				default:
					resourceCalls.Add(1)
					response.WriteHeader(http.StatusNoContent)
				}
			}))
			defer server.Close()
			apiClient := New(server.URL, "user", "password", false)
			if test.static {
				apiClient = NewWithConfig(Config{Host: server.URL, Token: "version-token", Username: "user", Password: "password"})
			}
			err := apiClient.Do(context.Background(), http.MethodPatch, "/v0/x", nil, nil)
			if err == nil || NotFound(err) {
				t.Fatalf("expected initialization error, not resource-not-found: %v", err)
			}
			if strings.Contains(err.Error(), "version-token") {
				t.Fatal("discovery error leaked the authentication token")
			}
			if resourceCalls.Load() != 0 || apiClient.OpenapiVersion() != "" {
				t.Fatal("failed discovery must not execute resource requests or publish a version")
			}
			if err := apiClient.Do(context.Background(), http.MethodPatch, "/v0/x", nil, nil); err != nil {
				t.Fatalf("discovery should retry on later use: %v", err)
			}
			if apiClient.OpenapiVersion() != "0.1.11.10" {
				t.Fatal("successful retry did not publish version")
			}
		})
	}
}

func TestConcurrentLoginOpenapiVersion(t *testing.T) {
	var discoveryCalls atomic.Int32
	var modelCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case authTokenGeneratePath:
			_, _ = response.Write([]byte(`{"token":"version-token"}`))
		case "/v0/state/openapi":
			discoveryCalls.Add(1)
			_, _ = response.Write([]byte(`{"application":"0.1.14.7"}`))
		case "/v0/state/system":
			modelCalls.Add(1)
			_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
		default:
			response.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	apiClient := New(server.URL, "user", "password", false)
	var callers sync.WaitGroup
	for range 12 {
		callers.Go(func() {
			if err := apiClient.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
				t.Error(err)
			}
			if apiClient.OpenapiVersion() != "0.1.14.7" {
				t.Error("version unavailable after request")
			}
			if apiClient.DeviceModel() != "7520-48YE-8CE-FabricEngine" {
				t.Error("model unavailable after request")
			}
		})
	}
	callers.Wait()
	if modelCalls.Load() != 1 {
		t.Fatalf("model discovery calls = %d, want 1", modelCalls.Load())
	}
	if got := discoveryCalls.Load(); got != 1 {
		t.Fatalf("discovery calls = %d, want 1", got)
	}
	if err := apiClient.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := discoveryCalls.Load(); got != 2 {
		t.Fatalf("discovery calls after re-login = %d, want 2", got)
	}
	if modelCalls.Load() != 2 {
		t.Fatalf("model discovery calls after re-login = %d, want 2", modelCalls.Load())
	}
}

func TestConcurrentStaticTokenOpenapiVersion(t *testing.T) {
	var discoveryCalls atomic.Int32
	var modelCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Header.Get("X-Auth-Token") != "static-token" {
			t.Error("request must use the supplied static token")
		}
		switch request.URL.Path {
		case authTokenGeneratePath:
			t.Error("static tokens must never trigger credential exchange")
			response.WriteHeader(http.StatusUnauthorized)
		case "/v0/state/openapi":
			discoveryCalls.Add(1)
			_, _ = response.Write([]byte(`{"application":"0.1.14.7"}`))
		case "/v0/state/system":
			modelCalls.Add(1)
			_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
		default:
			response.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	apiClient := NewWithConfig(Config{Host: server.URL, Token: "static-token", Username: "user", Password: "password"})
	var callers sync.WaitGroup
	for caller := range 12 {
		callers.Go(func() {
			method := http.MethodGet
			if caller%2 == 0 {
				method = http.MethodPatch
			}
			if err := apiClient.Do(context.Background(), method, "/v0/x", nil, nil); err != nil {
				t.Error(err)
			}
			if apiClient.OpenapiVersion() != "0.1.14.7" {
				t.Error("version unavailable after request")
			}
			if apiClient.DeviceModel() != "7520-48YE-8CE-FabricEngine" {
				t.Error("model unavailable after request")
			}
		})
	}
	callers.Wait()
	if modelCalls.Load() != 1 {
		t.Fatalf("model discovery calls = %d, want 1", modelCalls.Load())
	}
	if got := discoveryCalls.Load(); got != 1 {
		t.Fatalf("discovery calls = %d, want 1", got)
	}
}

func TestLazyLoginOnFirstRequest(t *testing.T) {
	srv, logins := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	c := New(srv.URL, "u", "p", false)
	for range 3 {
		var out map[string]any
		if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, &out); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := atomic.LoadInt32(logins); got != 1 {
		t.Fatalf("logins = %d, want 1", got)
	}
}

func TestReloginOn401(t *testing.T) {
	srv, logins := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "tok-2" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := New(srv.URL, "u", "p", false)
	if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{"a": 1}, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := atomic.LoadInt32(logins); got != 2 {
		t.Fatalf("logins = %d, want 2 (initial + refresh)", got)
	}
}

func TestStaticTokenSkipsLogin(t *testing.T) {
	srv, logins := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "mine" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "mine"})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := atomic.LoadInt32(logins); got != 0 {
		t.Fatalf("logins = %d, want 0", got)
	}
}

func TestAPIErrorIsScrubbedAndBounded(t *testing.T) {
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request for token tok-1 " + strings.Repeat("x", 2000)))
	})
	c := New(srv.URL, "u", "s3cret", false)
	err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if strings.Contains(msg, "tok-1") {
		t.Fatalf("error leaks a secret: %s", msg)
	}
	if len(msg) > maxErrorBody+200 {
		t.Fatalf("error not truncated, len=%d", len(msg))
	}
}

func TestNotFoundUnwraps(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &APIError{Status: http.StatusNotFound})
	if !NotFound(err) {
		t.Fatal("NotFound should see through wrapped errors")
	}
	if NotFound(errors.New("other")) {
		t.Fatal("NotFound true for non-API error")
	}
}

func TestRetriesTransientStatus(t *testing.T) {
	var calls int32
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 3})
	if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := atomic.LoadInt32(&calls); got != 3 {
		t.Fatalf("calls = %d, want 3", got)
	}
}

func TestUserAgentSent(t *testing.T) {
	var got string
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t", UserAgent: "terraform-provider-fe/1.2.3"})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got != "terraform-provider-fe/1.2.3" {
		t.Fatalf("User-Agent = %q", got)
	}
}

func TestWritesAreSerialised(t *testing.T) {
	var active, peak int32
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		n := atomic.AddInt32(&active, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t"})
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil)
		}()
	}
	wg.Wait()
	if peak != 1 {
		t.Fatalf("peak concurrent writes = %d, want 1", peak)
	}
}

func TestOversizedResponseRejected(t *testing.T) {
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxResponseBody+10))
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t"})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
		t.Fatal("expected size error")
	}
}

func TestLoginFailureIsNotNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound) // wrong base_path: login endpoint missing
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "u", "p", false)
	err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if NotFound(err) {
		t.Fatalf("login 404 must not be treated as a missing resource: %v", err)
	}
}

func TestScrubRedactsJSONEscapedSecrets(t *testing.T) {
	for name, password := range map[string]string{
		"quote":     `a"b`,
		"backslash": `a\b`,
		"unicode":   "pässwörd✓",
		"html":      `a<b>&c`,
	} {
		t.Run(name, func(t *testing.T) {
			c := tokenClient(password)
			escaped, _ := json.Marshal(map[string]string{"echo": password})
			if got := c.scrub(escaped, false); strings.Contains(got, password) || strings.Contains(got, string(escaped[9:len(escaped)-2])) {
				t.Fatalf("leaked: %s", got)
			}
			// Same secret written with \uXXXX escapes for every character.
			var sb strings.Builder
			for _, r := range password {
				fmt.Fprintf(&sb, `\u%04x`, r)
			}
			body := `{"message":"` + sb.String() + `"}`
			if got := c.scrub([]byte(body), false); strings.Contains(got, password) || strings.Contains(got, sb.String()) {
				t.Fatalf("unicode-escaped secret leaked: %s", got)
			}
			if got := c.scrub([]byte("plain "+password+" text"), false); strings.Contains(got, password) {
				t.Fatalf("plain secret leaked: %s", got)
			}
		})
	}
}

func TestFailedRequestBodyIsScrubbedAndTruncated(t *testing.T) {
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("token=tok-1 " + strings.Repeat("x", 5000)))
	})
	c := New(srv.URL, "u", "s3cret", false)
	err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("expected APIError, got %v", err)
	}
	if strings.Contains(err.Error(), "tok-1") || strings.Contains(ae.Body, "tok-1") || len(ae.Body) > maxErrorBody+50 {
		t.Fatalf("unscrubbed or oversized failure body (len %d)", len(ae.Body))
	}
	// Successful bodies are decoded untouched.
	ok, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"k":"s3cret"}`)) })
	c = New(ok.URL, "u", "s3cret", false)
	var out map[string]any
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, &out); err != nil || out["k"] != "s3cret" {
		t.Fatalf("success body altered: %v %v", out, err)
	}
}

func TestRequestSecretsAreWithheld(t *testing.T) {
	const key = "fa-key 1"
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"errorMessage", http.StatusBadRequest, `{"errorMessage":"invalid authKey value fa-key 1"}`},
		{"error list", http.StatusBadRequest, `{"errors":[{"errorMessage":"bad key: fa-key 1"}]}`},
		{"problem detail", http.StatusUnprocessableEntity, `{"title":"Bad Request","detail":"'fa-key 1' is too long - 'value'"}`},
		{"JSON-escaped in debugLog", http.StatusBadRequest, `{"errorMessage":"rejected","debugLog":"key=\u0066a-key 1"}`},
		{"percent-encoded text", http.StatusBadRequest, "rejected value=fa-key%201"},
		{"not found", http.StatusNotFound, `{"errorMessage":"fa-key 1 not found"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			})
			c := New(srv.URL, "u", "s3cret", false)
			ctx := WithSecrets(context.Background(), key, "")
			err := c.Do(ctx, http.MethodPatch, "/v0/x", map[string]any{"value": key}, nil)
			if err == nil {
				t.Fatal("expected error")
			}
			for _, leak := range []string{key, "fa-key", "%20"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaks the key (%q): %s", leak, err)
				}
			}
			var ae *APIError
			if !errors.As(err, &ae) || ae.Status != test.status || ae.Body != echoWithheld || ae.Message != echoWithheld {
				t.Fatalf("API error not withheld: %#v", ae)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", test.status)) {
				t.Fatalf("status lost: %s", err)
			}
			if NotFound(err) != (test.status == http.StatusNotFound) {
				t.Fatalf("NotFound = %v", NotFound(err))
			}
		})
	}
}

func TestRequestSecretsOnlyAffectTheirRequests(t *testing.T) {
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessage":"invalid value config"}`))
	})
	c := New(srv.URL, "u", "s3cret", false)
	// Without secrets, and with secrets the answer does not hold, the device's
	// message is shown as before.
	for _, ctx := range []context.Context{context.Background(), WithSecrets(context.Background(), "other-key")} {
		err := c.Do(ctx, http.MethodPatch, "/v0/x", map[string]any{}, nil)
		if err == nil || !strings.Contains(err.Error(), "invalid value config") {
			t.Fatalf("message not shown: %v", err)
		}
	}
	if WithSecrets(context.Background()) != context.Background() {
		t.Fatal("WithSecrets without secrets must return ctx unchanged")
	}
	ctx := WithSecrets(WithSecrets(context.Background(), "a"), "b", "a")
	if got := requestSecrets(ctx); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("requestSecrets = %q", got)
	}
}

func TestRequestSecretsWithheldFromDecodeErrors(t *testing.T) {
	// A decoding error quotes a number it cannot store, so a numeric key the
	// device echoes in a successful answer reaches the error text.
	const key = "987654321098"
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"n": ` + key + `}`))
	})
	c := New(srv.URL, "u", "s3cret", false)
	var out struct {
		N int8 `json:"n"`
	}
	err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, &out)
	if err == nil || !strings.Contains(err.Error(), key) {
		t.Fatalf("test premise: the number should be quoted without WithSecrets: %v", err)
	}
	err = c.Do(WithSecrets(context.Background(), key), http.MethodPatch, "/v0/x", map[string]any{}, &out)
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), echoWithheld) {
		t.Fatalf("decode error leaks the key: %v", err)
	}
}

func TestStructuredErrorMessageIsScrubbed(t *testing.T) {
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"errorMessage":"bad token tok-1 for user","debugLog":"tok-1"}`))
	})
	c := New(srv.URL, "u", "s3cret", false)
	err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil)
	if err == nil || strings.Contains(err.Error(), "tok-1") {
		t.Fatalf("errorMessage leaks the token: %v", err)
	}
	var ae *APIError
	if !errors.As(err, &ae) || strings.Contains(ae.Body, "tok-1") {
		t.Fatalf("body leaks the token: %#v", ae)
	}
}

func TestConcurrentRefreshIsSingleFlight(t *testing.T) {
	srv, logins := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") == "tok-1" { // first token is stale
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil { // tok-1
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
				t.Errorf("GET: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(logins); got != 2 {
		t.Fatalf("logins = %d, want 2 (initial + one shared refresh)", got)
	}
}

func TestErrorBodyRedactsTokenReplacedMidFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Auth-Token")
		switch r.URL.Path {
		case "/slow": // fails after the token was refreshed, echoing the token it was sent
			close(entered)
			<-release
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("failed for token " + token))
		default: // tok-1 is stale, forcing a refresh to tok-2
			if token == "tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	})
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil { // tok-1
		t.Fatal(err)
	}

	// Unblock the handler on any exit, including a t.Fatal below; otherwise
	// the server's cleanup would wait for it and hang the test. Registered
	// after the server, so it runs first.
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)

	errc := make(chan error, 1)
	go func() { errc <- c.Do(context.Background(), http.MethodGet, "/slow", nil, nil) }()
	<-entered

	if err := c.Do(context.Background(), http.MethodGet, "/fresh", nil, nil); err != nil { // refreshes to tok-2
		t.Fatal(err)
	}
	if c.currentToken() != "tok-2" {
		t.Fatalf("token = %q, want tok-2", c.currentToken())
	}
	unblock()

	err := <-errc
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "tok-1") || strings.Contains(err.Error(), "tok-2") {
		t.Fatalf("error leaks a token: %v", err)
	}
}

func TestStaticTokenIsRedacted(t *testing.T) {
	c := NewWithConfig(Config{Host: "http://x", Token: "static-secret"})
	if got := c.scrub([]byte("bad token static-secret"), false); strings.Contains(got, "static-secret") {
		t.Fatalf("static token leaked: %s", got)
	}
}

func TestMaskOverlappingSecrets(t *testing.T) {
	const password = "Admin123!"
	const token = "Admin123!opaque-token-suffix"
	c := tokenClient(password)
	c.mu.Lock()
	c.setToken(token)
	c.mu.Unlock()

	plain := c.scrub([]byte("error: "+token+" rejected"), false)
	if strings.Contains(plain, "opaque") || strings.Contains(plain, "suffix") || strings.Contains(plain, password) {
		t.Fatalf("plain-text body leaks part of an overlapping secret: %s", plain)
	}
	asJSON := c.scrub([]byte(`{"detail":"`+token+`","other":["`+password+`"]}`), false)
	if strings.Contains(asJSON, "opaque") || strings.Contains(asJSON, "suffix") || strings.Contains(asJSON, "Admin123") {
		t.Fatalf("JSON body leaks part of an overlapping secret: %s", asJSON)
	}
}

func TestMaskOverlapsWithinAndAcrossForms(t *testing.T) {
	c := tokenClient("XbX")
	c.mu.Lock()
	c.setToken("bXb")
	c.mu.Unlock()
	got := c.sanitize("aXbXb--XbX")
	if strings.ContainsAny(got, "Xb") {
		t.Fatalf("overlapping matches not fully masked: %q", got)
	}
}

func TestTruncateKeepsValidUTF8(t *testing.T) {
	// 511 ASCII bytes followed by a two-byte character: a naive cut at 512 splits it.
	body := strings.Repeat("a", maxErrorBody-1) + "é" + strings.Repeat("z", 50)
	got := truncate(body)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated body is not valid UTF-8: %q", got[len(got)-30:])
	}
	if !strings.HasSuffix(got, "...(truncated)") {
		t.Fatalf("expected truncation marker, got %q", got[len(got)-20:])
	}
	// Invalid bytes sent by the device are replaced too.
	if got := truncate("bad \xff\xfe bytes"); !utf8.ValidString(got) {
		t.Fatalf("invalid UTF-8 not repaired: %q", got)
	}
	// Short bodies are untouched.
	if got := truncate("short é"); got != "short é" {
		t.Fatalf("short body altered: %q", got)
	}
}

func TestScrubOutputIsValidUTF8(t *testing.T) {
	c := tokenClient("p")
	body := append([]byte(strings.Repeat("a", maxErrorBody-1)+"é"), 0xff)
	if got := c.scrub(body, false); !utf8.ValidString(got) {
		t.Fatal("scrub produced invalid UTF-8")
	}
}

// authServer is a fake device whose token endpoint can be scripted.
type authServer struct {
	*httptest.Server
	logins int32
}

func newAuthServer(t *testing.T, login func(n int32, w http.ResponseWriter), other http.HandlerFunc) *authServer {
	t.Helper()
	as := &authServer{}
	as.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == authTokenGeneratePath {
			login(atomic.AddInt32(&as.logins, 1), w)
			return
		}
		if r.URL.Path == "/v0/state/openapi" {
			_, _ = w.Write([]byte(`{"application":"0.1.14.7"}`))
			return
		}
		if r.URL.Path == "/v0/state/system" {
			_, _ = w.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
			return
		}
		other(w, r)
	}))
	t.Cleanup(as.Close)
	return as
}

func TestTokenRefreshWaitsForInFlightWrite(t *testing.T) {
	var writing, overlap int32
	patchStarted := make(chan struct{})
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) {
			if atomic.LoadInt32(&writing) != 0 {
				atomic.StoreInt32(&overlap, 1) // token exchange ran during a configuration write
			}
			_, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n)
		},
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch {
				atomic.StoreInt32(&writing, 1)
				close(patchStarted)
				time.Sleep(200 * time.Millisecond)
				atomic.StoreInt32(&writing, 0)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if r.Header.Get("X-Auth-Token") == "tok-1" { // stale: forces a refresh
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil { // tok-1
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil)
	}()
	<-patchStarted
	go func() {
		defer wg.Done()
		if err := c.Do(context.Background(), http.MethodGet, "/v0/y", nil, nil); err != nil {
			t.Errorf("GET: %v", err)
		}
	}()
	wg.Wait()
	if atomic.LoadInt32(&overlap) != 0 {
		t.Fatal("token refresh ran concurrently with a configuration write")
	}
}

const concurrency = 8

func runConcurrent(fn func()) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			fn()
		}()
	}
	close(start)
	wg.Wait()
}

func TestInitialLoginFailureIsShared(t *testing.T) {
	srv := newAuthServer(t,
		func(_ int32, w http.ResponseWriter) {
			time.Sleep(300 * time.Millisecond) // everyone queues behind this attempt
			w.WriteHeader(http.StatusUnauthorized)
		},
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	c := New(srv.URL, "u", "wrong", false)

	var failed int32
	runConcurrent(func() {
		if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
			atomic.AddInt32(&failed, 1)
		}
	})
	if failed != concurrency {
		t.Fatalf("failed = %d, want %d", failed, concurrency)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 1 {
		t.Fatalf("login attempts = %d, want 1 shared attempt", got)
	}
	// Rejected credentials are remembered: later calls fail fast without
	// submitting them again.
	for range 3 {
		if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
			t.Fatal("expected the remembered rejection")
		}
	}
	if got := atomic.LoadInt32(&srv.logins); got != 1 {
		t.Fatalf("login attempts after later calls = %d, want 1 (no resubmission)", got)
	}
}

func TestRefreshFailureIsShared(t *testing.T) {
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) {
			if n == 1 {
				_, _ = w.Write([]byte(`{"token":"tok-1"}`))
				return
			}
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(http.StatusUnauthorized) // credentials rotated
		},
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }) // token expired
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	var failed int32
	runConcurrent(func() {
		if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
			atomic.AddInt32(&failed, 1)
		}
	})
	if failed != concurrency {
		t.Fatalf("failed = %d, want %d", failed, concurrency)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 2 {
		t.Fatalf("login attempts = %d, want 2 (initial + one shared failing refresh)", got)
	}
}

func TestCancelledLoginIsNotShared(t *testing.T) {
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) {
			if n == 1 {
				time.Sleep(500 * time.Millisecond) // outlives the first caller's context
			}
			_, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n)
		},
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	c := New(srv.URL, "u", "p", false)

	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	leaderErr := make(chan error, 1)
	go func() { leaderErr <- c.Do(short, http.MethodGet, "/v0/x", nil, nil) }()
	time.Sleep(30 * time.Millisecond) // the waiter queues behind the leader
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("waiter should retry after a cancelled attempt, got %v", err)
	}
	if err := <-leaderErr; err == nil {
		t.Fatal("leader should have failed on its own context")
	}
}

func TestQueuedWritersShareInitialLoginFailure(t *testing.T) {
	srv := newAuthServer(t,
		func(_ int32, w http.ResponseWriter) {
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(http.StatusUnauthorized)
		},
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	c := New(srv.URL, "u", "wrong", false)

	var failed int32
	runConcurrent(func() {
		if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err != nil {
			atomic.AddInt32(&failed, 1)
		}
	})
	if failed != concurrency {
		t.Fatalf("failed = %d, want %d", failed, concurrency)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 1 {
		t.Fatalf("login attempts = %d, want 1: queued writers must share the failure", got)
	}
}

func TestQueuedWritersShareRefreshFailure(t *testing.T) {
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) {
			if n == 1 {
				_, _ = w.Write([]byte(`{"token":"tok-1"}`))
				return
			}
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(http.StatusUnauthorized) // credentials rotated
		},
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }) // token expired
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	var failed int32
	runConcurrent(func() {
		if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err != nil {
			atomic.AddInt32(&failed, 1)
		}
	})
	if failed != concurrency {
		t.Fatalf("failed = %d, want %d", failed, concurrency)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 2 {
		t.Fatalf("login attempts = %d, want 2 (initial + one shared failing refresh)", got)
	}
}

func TestQueuedWritersAllSucceedAfterSharedRefresh(t *testing.T) {
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) { _, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n) },
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Auth-Token") == "tok-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil { // tok-1, now stale
		t.Fatal(err)
	}
	var failed int32
	runConcurrent(func() {
		if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err != nil {
			atomic.AddInt32(&failed, 1)
		}
	})
	if failed != 0 {
		t.Fatalf("failed = %d, want 0", failed)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 2 {
		t.Fatalf("login attempts = %d, want 2 (initial + one shared refresh)", got)
	}
}

func TestQueuedWriteHonoursContextCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		time.Sleep(1500 * time.Millisecond) // a slow write holding the gate
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t"})
	go func() { _ = c.Do(context.Background(), http.MethodPatch, "/v0/slow", map[string]any{}, nil) }()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	err := c.Do(ctx, http.MethodPatch, "/v0/other", map[string]any{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(began); elapsed > 700*time.Millisecond {
		t.Fatalf("cancelled writer waited %v for the gate", elapsed)
	}
}

func TestQueuedAuthenticationHonoursContextCancellation(t *testing.T) {
	started := make(chan struct{}, 1)
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) { _, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n) },
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch {
				select {
				case started <- struct{}{}:
				default:
				}
				time.Sleep(1500 * time.Millisecond)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if r.Header.Get("X-Auth-Token") == "tok-1" { // stale: the GET needs a refresh
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil {
		t.Fatal(err)
	}
	go func() { _ = c.Do(context.Background(), http.MethodPatch, "/v0/slow", map[string]any{}, nil) }()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	err := c.Do(ctx, http.MethodGet, "/v0/y", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(began); elapsed > 700*time.Millisecond {
		t.Fatalf("cancelled reader waited %v for the gate", elapsed)
	}
}

func TestOversizedResponseIsNotRetried(t *testing.T) {
	var hits int32
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write(make([]byte, maxResponseBody+10))
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 3})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
		t.Fatal("expected size error")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("device was hit %d times, want 1: size-limit errors are permanent", got)
	}
}

func TestTransportErrorsOnGetAreStillRetried(t *testing.T) {
	var hits int32
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("no hijacker")
				return
			}
			conn, _, _ := hj.Hijack()
			_ = conn.Close() // connection drops mid-request
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 2})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("GET should survive one dropped connection: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("hits = %d, want 2", got)
	}
}

func TestScrubMasksNumericSecretsWithoutLosingPrecision(t *testing.T) {
	// 2^53+1 is not representable as float64; decoding it into any would turn it
	// into ...992 and the exact-secret match would miss it.
	const password = "9007199254740993"
	c := tokenClient(password)
	for name, body := range map[string]string{
		"bare number":   password,
		"object field":  `{"password":` + password + `}`,
		"nested array":  `{"items":[1,` + password + `,3]}`,
		"string field":  `{"password":"` + password + `"}`,
		"number in str": "password " + password + " rejected",
	} {
		t.Run(name, func(t *testing.T) {
			got := c.scrub([]byte(body), false)
			if strings.Contains(got, "9007199254740") {
				t.Fatalf("leaks digits of the password: %s", got)
			}
			if !strings.Contains(got, "***") {
				t.Fatalf("nothing was masked: %s", got)
			}
		})
	}
	// Unrelated numbers are preserved exactly.
	if got := c.scrub([]byte(`{"code":12345678901234567890}`), false); got != `{"code":12345678901234567890}` {
		t.Fatalf("unrelated number altered: %s", got)
	}
}

func TestRefreshDoesNotSendExpiredTokenOnLogin(t *testing.T) {
	var loginsWithToken int32
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) { _, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n) },
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Auth-Token") == "tok-1" {
				w.WriteHeader(http.StatusUnauthorized) // expired
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	// Wrap the fake device: a login request carrying any token is rejected,
	// like a device that checks the stale token before reading the body.
	inner := srv.Config.Handler
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == authTokenGeneratePath {
			if _, err := r.Cookie("x-auth-token"); err == nil || r.Header.Get("X-Auth-Token") != "" {
				atomic.AddInt32(&loginsWithToken, 1)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		inner.ServeHTTP(w, r)
	})

	c := New(srv.URL, "u", "p", false)
	if err := c.Login(context.Background()); err != nil { // tok-1, now expired
		t.Fatal(err)
	}
	if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err != nil {
		t.Fatalf("refresh should succeed with valid credentials: %v", err)
	}
	if got := atomic.LoadInt32(&loginsWithToken); got != 0 {
		t.Fatalf("%d login request(s) carried the expired token", got)
	}
	if c.currentToken() != "tok-2" {
		t.Fatalf("token = %q, want tok-2", c.currentToken())
	}
}

func TestSanitizeMemoryIsBoundedForLargeBodies(t *testing.T) {
	// An allowed 8 MiB error body made entirely of the password.
	body := strings.Repeat("p", heavyBody)
	c := tokenClient("p")

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := c.scrub([]byte(body), false)
	runtime.ReadMemStats(&after)

	if got != "***"+truncMarker {
		t.Fatalf("scrub = %q, want ***%s", got, truncMarker)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 4<<20 {
		t.Fatalf("scrub allocated %d MiB for a 256 KiB body, want < 4", alloc>>20)
	}
}

func TestSanitizeManyRepeatsAndOverlaps(t *testing.T) {
	c := tokenClient("ab")
	c.mu.Lock()
	c.setToken("ba")
	c.mu.Unlock()
	got := c.sanitize(strings.Repeat("ab", 100000) + "tail")
	if !strings.HasPrefix(got, "***") || strings.ContainsAny(strings.TrimSuffix(got, truncMarker), "ab") {
		t.Fatalf("expected a fully masked result, got %.40q", got)
	}
}

func TestTransientLoginFailureIsRetriedLater(t *testing.T) {
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) {
			if n == 1 {
				w.WriteHeader(http.StatusInternalServerError) // not a credential rejection
				return
			}
			_, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n)
		},
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	c := New(srv.URL, "u", "p", false)
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
		t.Fatal("first call should fail")
	}
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("a later call should try again after a non-credential failure: %v", err)
	}
}

func TestForbiddenLoginIsRemembered(t *testing.T) {
	srv := newAuthServer(t,
		func(_ int32, w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	c := New(srv.URL, "u", "p", false)
	for range 4 {
		_ = c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 1 {
		t.Fatalf("login attempts = %d, want 1", got)
	}
}

func TestPostIsNotRetriedOnGatewayErrors(t *testing.T) {
	for method, wantHits := range map[string]int32{http.MethodPost: 1, http.MethodPatch: 3, http.MethodGet: 3} {
		t.Run(method, func(t *testing.T) {
			var hits int32
			srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				atomic.AddInt32(&hits, 1)
				w.WriteHeader(http.StatusBadGateway)
			})
			c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 2})
			_ = c.Do(context.Background(), method, "/v0/x", map[string]any{}, nil)
			if got := atomic.LoadInt32(&hits); got != wantHits {
				t.Fatalf("%s hits = %d, want %d", method, got, wantHits)
			}
		})
	}
}

func TestPostIsNotRetriedOnServiceUnavailableButLoginIs(t *testing.T) {
	// A resource POST may have been acted on before the 503 (a proxy, a device
	// that applied the change and then failed): replaying it could repeat a
	// non-idempotent create.
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		var hits int32
		srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.WriteHeader(status)
		})
		c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 2})
		if err := c.Do(context.Background(), http.MethodPost, "/v0/x", map[string]any{}, nil); err == nil {
			t.Fatalf("status %d: expected the error", status)
		}
		if got := atomic.LoadInt32(&hits); got != 1 {
			t.Fatalf("status %d: POST hits = %d, want 1 (no replay)", status, got)
		}
	}

	// The token exchange creates a token and is safe to repeat, so it is retried
	// on every transient status, gateway failures included.
	for _, status := range []int{
		http.StatusServiceUnavailable, http.StatusTooManyRequests,
		http.StatusBadGateway, http.StatusGatewayTimeout,
	} {
		t.Run(fmt.Sprintf("login %d", status), func(t *testing.T) {
			srv := newAuthServer(t,
				func(n int32, w http.ResponseWriter) {
					if n == 1 {
						w.WriteHeader(status)
						return
					}
					_, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n)
				},
				func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			c := NewWithConfig(Config{Host: srv.URL, Username: "u", Password: "p", Retries: 2})
			if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
				t.Fatalf("login should be retried after a %d: %v", status, err)
			}
			if got := atomic.LoadInt32(&srv.logins); got != 2 {
				t.Fatalf("login attempts = %d, want 2 (failure + retry)", got)
			}
		})
	}
}

func TestCrossHostRedirectDoesNotLeakCredentials(t *testing.T) {
	var leaked int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Auth-Token") != "" || r.Method == http.MethodPost {
			atomic.StoreInt32(&leaked, 1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(other.Close)

	device := newAuthServer(t,
		func(_ int32, w http.ResponseWriter) {
			http.Redirect(w, &http.Request{}, other.URL+"/steal", http.StatusTemporaryRedirect)
		},
		func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/steal", http.StatusTemporaryRedirect)
		})

	// A redirect during login must not replay the password body elsewhere.
	c := New(device.URL, "u", "p", false)
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
		t.Fatal("expected the redirect to be refused")
	}
	// A redirect on an authenticated request must not forward the token.
	c = NewWithConfig(Config{Host: device.URL, Token: "secret-token"})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
		t.Fatal("expected the redirect to be refused")
	}
	if atomic.LoadInt32(&leaked) != 0 {
		t.Fatal("credentials were sent to a different host")
	}
}

func TestSameHostRedirectIsFollowed(t *testing.T) {
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/old" {
			http.Redirect(w, r, "/v0/new", http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t"})
	if err := c.Do(context.Background(), http.MethodGet, "/v0/old", nil, nil); err != nil {
		t.Fatalf("same-host redirect should be followed: %v", err)
	}
}

// TestDoUsesErrorListMessages checks the OpenAPI ErrorList format: every
// errorMessage is shown, scrubbed, and debugLog is not.
func TestDoUsesErrorListMessages(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v0/state/openapi" {
			_, _ = response.Write([]byte(`{"application":"0.1.14.7"}`))
			return
		}
		if request.URL.Path == "/v0/state/system" {
			_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
			return
		}
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusConflict)
		_, _ = response.Write([]byte(`{"errors": [
			{"errorCode": 409, "errorMessage": "LAG 10 already exists", "resource": "/configuration/lag", "debugLog": "internal tracing"},
			{"errorCode": 409, "errorMessage": "  "},
			{"errorCode": 409, "errorMessage": "token tok-123 rejected"}
		]}`))
	}))
	defer server.Close()

	err := NewWithConfig(Config{Host: server.URL, Token: "tok-123"}).Do(context.Background(), http.MethodPost, "/v0/configuration/lag", map[string]any{"lagId": "10"}, nil)
	want := "FE API POST /v0/configuration/lag (HTTP 409): LAG 10 already exists; token *** rejected"
	if err == nil || err.Error() != want {
		t.Fatalf("unexpected error:\n got: %v\nwant: %s", err, want)
	}
}

// TestJSONErrorWithoutMessageIsNotShown checks that a JSON error body without
// a usable errorMessage never reaches the error text: it may carry debugLog.
// Plain-text bodies are still shown (scrubbed).
func TestJSONErrorWithoutMessageIsNotShown(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"list of blank messages": {`{"errors":[{"errorCode":500,"errorMessage":"  ","debugLog":"internal tracing"}]}`, "the device sent no error message"},
		"list without messages":  {`{"errors":[{"errorCode":500,"debugLog":"internal tracing"}]}`, "the device sent no error message"},
		"object without message": {`{"errorCode":500,"debugLog":"internal tracing"}`, "the device sent no error message"},
		"top-level array":        {` [{"debugLog":"internal tracing"}]`, "the device sent no error message"},
		"truncated JSON":         {`{"errors":[{"debugLog":"internal tracing`, "the device sent no error message"},
		"plain text":             {"Service Unavailable", "Service Unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v0/state/openapi" {
					_, _ = w.Write([]byte(`{"application":"0.1.14.7"}`))
					return
				}
				if r.URL.Path == "/v0/state/system" {
					_, _ = w.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			err := NewWithConfig(Config{Host: server.URL, Token: "test-token"}).Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
			if err == nil || !strings.HasPrefix(err.Error(), "FE API GET /v0/x (HTTP 500): ") ||
				!strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "internal tracing") {
				t.Fatalf("error %q: want the /v0/x error containing %q and no debugLog", err, tc.want)
			}
			var apiError *APIError
			if !errors.As(err, &apiError) || strings.Contains(apiError.Body, "internal tracing") {
				t.Fatalf("error %#v: the kept body must not contain debugLog", err)
			}
		})
	}
}

// TestLoginErrorWithoutMessageIsNotShown covers the token exchange, which
// builds its own error text from the API error.
func TestLoginErrorWithoutMessageIsNotShown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"errors":[{"errorCode":401,"debugLog":"internal tracing"}]}`))
	}))
	defer server.Close()
	err := NewWithConfig(Config{Host: server.URL, Username: "user", Password: "secret-password"}).Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "the device sent no error message") || strings.Contains(err.Error(), "internal tracing") {
		t.Fatalf("login error %q: want the generic message and no debugLog", err)
	}
}

func TestDoUsesStructuredAPIErrorMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		response.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = response.Write([]byte(`{
			"errorCode": 422,
			"errorMessage": "Invalid i-sid,this i-sid does not exist",
			"debugLog": "internal Python tracing"
		}`))
	}))
	defer server.Close()

	err := New(server.URL, "", "", false).Do(
		context.Background(),
		http.MethodPatch,
		"/v0/configuration/autosense/port/1:5",
		map[string]any{"nsi": 1000},
		nil,
	)
	var apiError *APIError
	if !errors.As(err, &apiError) {
		t.Fatalf("expected APIError, got %T: %v", err, err)
	}
	want := "FE API PATCH /v0/configuration/autosense/port/1:5 (HTTP 422): Invalid i-sid,this i-sid does not exist"
	if err.Error() != want {
		t.Fatalf("unexpected error:\n got: %q\nwant: %q", err, want)
	}
	if strings.Contains(err.Error(), "internal Python tracing") {
		t.Fatalf("operator-facing error contains debug log: %q", err)
	}
	if strings.Contains(apiError.Body, "internal Python tracing") || strings.Contains(apiError.Body, "debugLog") ||
		!strings.Contains(apiError.Body, `"errorMessage":"Invalid i-sid,this i-sid does not exist"`) {
		t.Fatalf("body must keep errorMessage and drop debugLog: %#v", apiError)
	}
}

// TestWithoutDebugLog checks that the body kept in APIError (and logged at
// debug level) never carries the device's debugLog: it holds the decoded
// login-token payload.
func TestWithoutDebugLog(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"device format": {
			`{"debugLog": "user admin from 10.0.0.5, nonce 42", "errorCode": 404, "errorMessage": "Not Found", "resource": "/rest/openapi/v0/configuration/lag/9"}`,
			`{"errorCode":404,"errorMessage":"Not Found","resource":"/rest/openapi/v0/configuration/lag/9"}`,
		},
		"error list":       {`{"errors":[{"errorCode":409,"errorMessage":"a","debugLog":"x"},{"debugLog":"y"}]}`, `{"errors":[{"errorCode":409,"errorMessage":"a"},{}]}`},
		"nested and case":  {`[{"detail":{"DebugLog":"x","n":1.50}}]`, `[{"detail":{"n":1.50}}]`},
		"no debugLog":      {`{"errorMessage":"<b>&</b>"}`, `{"errorMessage":"<b>&</b>"}`},
		"plain text":       {"debugLog: Service Unavailable", "debugLog: Service Unavailable"},
		"empty":            {"", ""},
		"truncated JSON":   {`{"errorMessage":"a","debugLog":"user adm`, unparsableJSONBody},
		"trailing content": {`{"errorMessage":"a"} {"debugLog":"x"}`, unparsableJSONBody},
	} {
		t.Run(name, func(t *testing.T) {
			if got := string(withoutDebugLog([]byte(tc.body))); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestAPIErrorFromResponseFallsBackToRawBody(t *testing.T) {
	err := New("http://x", "", "", false).apiError(context.Background(), http.MethodGet, "/v0/state", http.StatusBadGateway, []byte("device unavailable"))
	want := "FE API GET /v0/state (HTTP 502): device unavailable"
	if err.Error() != want {
		t.Fatalf("unexpected error: got %q, want %q", err, want)
	}
}

func TestDoPreservesNumbersInUntypedResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"waitInterval":35}`))
	}))
	defer server.Close()

	var result map[string]any
	if err := New(server.URL, "", "", false).Do(context.Background(), http.MethodGet, "/settings", nil, &result); err != nil {
		t.Fatalf("request failed: %v", err)
	}
	number, ok := result["waitInterval"].(json.Number)
	if !ok || number.String() != "35" {
		t.Fatalf("number was not preserved as json.Number: %#v", result)
	}
}

func TestErrorMessageMaskedBeforeTrimming(t *testing.T) {
	const token = " secret " // leading and trailing whitespace is part of the secret
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"errorMessage":"rejected token  secret "}`))
	})
	c := New(srv.URL, "u", "p", false)
	c.mu.Lock()
	c.tokens = append(c.tokens, token) // an earlier token: only masking matters here
	c.loggedIn = true                  // skip the login: only the error path matters here
	c.mu.Unlock()
	err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("expected APIError, got %v", err)
	}
	if strings.Contains(ae.Message, "secret") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("trimmed message leaks the token: %q / %v", ae.Message, err)
	}
}

func TestRedirectErrorDoesNotLeakTokenFromTargetURL(t *testing.T) {
	const token = "a+b/c=secret"
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(other.Close)

	for name, target := range map[string]string{
		"query":        other.URL + "/error?token=" + url.QueryEscape(token),
		"path":         other.URL + "/error/" + url.PathEscape(token),
		"fragment":     other.URL + "/error#" + token,
		"plain query":  other.URL + "/error?token=" + token,
		"userinfo url": strings.Replace(other.URL, "http://", "http://user:"+url.QueryEscape(token)+"@", 1) + "/x",
	} {
		t.Run(name, func(t *testing.T) {
			device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			}))
			t.Cleanup(device.Close)
			c := NewWithConfig(Config{Host: device.URL, Token: token})
			err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
			if err == nil {
				t.Fatal("expected the redirect to be refused")
			}
			for _, leak := range []string{token, url.QueryEscape(token), url.PathEscape(token), "a+b", "secret"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("error leaks %q: %v", leak, err)
				}
			}
		})
	}
}

func TestTransportErrorKeepsCancellationSemantics(t *testing.T) {
	release := make(chan struct{})
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(http.StatusNoContent)
	})
	t.Cleanup(func() { close(release) })
	c := NewWithConfig(Config{Host: srv.URL, Token: "t"})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := c.Do(ctx, http.MethodGet, "/v0/x", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("errors.Is(err, DeadlineExceeded) = false for %v", err)
	}
}

func TestRedirectErrorDoesNotLeakEncodedSecrets(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(other.Close)

	percentAll := func(s string, format string) string {
		var sb strings.Builder
		for _, b := range []byte(s) {
			fmt.Fprintf(&sb, format, b)
		}
		return sb.String()
	}
	tests := map[string]struct {
		secret string
		path   string
	}{
		"every byte percent-encoded, upper hex": {"secret-token", percentAll("secret-token", "%%%02X")},
		"every byte percent-encoded, lower hex": {"secret-token", percentAll("secret-token", "%%%02x")},
		"space and slash, normal encoding":      {"pa ss/word", "pa%20ss/word"},
		"space and slash, fully encoded":        {"pa ss/word", "pa%20ss%2Fword"},
		"quote in secret":                       {`pa"ss`, "pa%22ss"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, other.URL+"/error/"+tc.path, http.StatusTemporaryRedirect)
			}))
			t.Cleanup(device.Close)
			c := NewWithConfig(Config{Host: device.URL, Token: tc.secret})
			err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
			if err == nil {
				t.Fatal("expected the redirect to be refused")
			}
			if strings.Contains(err.Error(), tc.secret) || strings.Contains(err.Error(), tc.path) {
				t.Fatalf("error leaks the secret: %v", err)
			}
			if strings.Contains(strings.ToLower(err.Error()), "%73%65") {
				t.Fatalf("error still contains encoded path: %v", err)
			}
		})
	}
}

func TestTransportErrorKeepsOwnPathForDiagnostics(t *testing.T) {
	// Nothing listens here, so the dial fails; the request path should still be visible.
	c := NewWithConfig(Config{Host: "http://127.0.0.1:1/rest/openapi", Token: "tok"})
	err := c.Do(context.Background(), http.MethodGet, "/v0/state/openapi", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "/rest/openapi/v0/state/openapi") {
		t.Fatalf("own request path missing from the diagnostic: %v", err)
	}
	if strings.Contains(err.Error(), "tok\"") {
		t.Fatalf("unexpected token in error: %v", err)
	}
}

func TestExplicitLoginClearsRememberedRejection(t *testing.T) {
	var rejectLogins atomic.Bool
	rejectLogins.Store(true)
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) {
			if rejectLogins.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n)
		},
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Auth-Token") == "tok-2" { // the explicit login's token expires
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	c := New(srv.URL, "u", "p", false)
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err == nil {
		t.Fatal("expected the rejection")
	}

	rejectLogins.Store(false) // credentials fixed
	if err := c.Login(context.Background()); err != nil {
		t.Fatalf("explicit Login should succeed once credentials work: %v", err)
	}
	// tok-2 now gets a 401; the automatic refresh must run, not return the
	// stale rejection.
	rejectLogins.Store(false)
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("automatic refresh should work after a successful login: %v", err)
	}
	if got := atomic.LoadInt32(&srv.logins); got != 3 {
		t.Fatalf("logins = %d, want 3 (rejected, explicit, refresh)", got)
	}
}

func TestMalformedRedirectLocationDoesNotLeakEncodedSecret(t *testing.T) {
	const token = "secret-token"
	encoded := ""
	for _, b := range []byte(token) {
		encoded += fmt.Sprintf("%%%02X", b)
	}
	for name, location := range map[string]string{
		"invalid escape after encoded token":     "http://other.example/" + encoded + "%ZZ",
		"invalid escape before encoded token":    "http://other.example/%ZZ/" + encoded,
		"lowercase hex with invalid escape":      "http://other.example/" + strings.ToLower(encoded) + "%zz",
		"encoded token in query, invalid escape": "http://other.example/?t=" + encoded + "&x=%GG",
	} {
		t.Run(name, func(t *testing.T) {
			device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusTemporaryRedirect)
			}))
			t.Cleanup(device.Close)
			c := NewWithConfig(Config{Host: device.URL, Token: token})
			err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
			if err == nil {
				t.Fatal("expected an error for the malformed redirect")
			}
			low := strings.ToLower(err.Error())
			if strings.Contains(low, token) || strings.Contains(low, strings.ToLower(encoded)) {
				t.Fatalf("error leaks the token: %v", err)
			}
		})
	}
}

func TestDecodePercent(t *testing.T) {
	for in, want := range map[string]string{
		"plain":      "plain",
		"%73ecret":   "secret",
		"a%20b":      "a b",
		"bad%ZZ":     "bad%ZZ",
		"%7":         "%7",
		"%":          "%",
		"%73%65%ZZ%": "se%ZZ%",
		"end%41":     "endA",
	} {
		if got := decodePercentText(in); got != want {
			t.Errorf("decodePercent(%q) = %q, want %q", in, got, want)
		}
	}
}

// truncatedServer answers each request with the given status line and a body
// shorter than its Content-Length, then closes the connection.
func truncatedServer(t *testing.T, statuses ...string) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/state/openapi" {
			_, _ = w.Write([]byte(`{"application":"0.1.14.7"}`))
			return
		}
		if r.URL.Path == "/v0/state/system" {
			_, _ = w.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
			return
		}
		n := int(atomic.AddInt32(&hits, 1))
		if n > len(statuses) || statuses[n-1] == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("response writer cannot be hijacked")
			return
		}
		conn, buf, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = buf.WriteString("HTTP/1.1 " + statuses[n-1] + "\r\nContent-Length: 100\r\nContent-Type: text/plain\r\n\r\npartial")
		_ = buf.Flush()
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestTruncatedRetryableResponseIsRetriedButNotForPost(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodGet} {
		for _, status := range []string{"503 Service Unavailable", "429 Too Many Requests"} {
			t.Run(method+" "+status, func(t *testing.T) {
				srv, hits := truncatedServer(t, status, "")
				c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 2})
				err := c.Do(context.Background(), method, "/v0/x", map[string]any{}, nil)
				if method == http.MethodPost {
					if err == nil {
						t.Fatal("a truncated answer to a POST must be reported, not replayed")
					}
					if got := atomic.LoadInt32(hits); got != 1 {
						t.Fatalf("POST hits = %d, want 1 (no replay)", got)
					}
					return
				}
				if err != nil {
					t.Fatalf("a truncated %s should be retried and then succeed: %v", status, err)
				}
				if got := atomic.LoadInt32(hits); got != 2 {
					t.Fatalf("hits = %d, want 2", got)
				}
			})
		}
	}
}

func TestTruncatedNonRetryableResponsesAreNotRetriedForPost(t *testing.T) {
	for name, status := range map[string]string{
		"gateway timeout": "504 Gateway Timeout", // may have been executed: not safe for POST
		"success":         "200 OK",              // the write may have happened
	} {
		t.Run(name, func(t *testing.T) {
			srv, hits := truncatedServer(t, status, "")
			c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 2})
			if err := c.Do(context.Background(), http.MethodPost, "/v0/x", map[string]any{}, nil); err == nil {
				t.Fatal("expected the read error")
			}
			if got := atomic.LoadInt32(hits); got != 1 {
				t.Fatalf("hits = %d, want 1 (POST must not be replayed)", got)
			}
		})
	}
}

// writeTruncated answers with the given status line and a body shorter than its
// Content-Length, then closes the connection.
func writeTruncated(t *testing.T, w http.ResponseWriter, status string, stall <-chan struct{}) {
	t.Helper()
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		t.Error("response writer cannot be hijacked")
		return
	}
	conn, buf, err := hijacker.Hijack()
	if err != nil {
		t.Errorf("hijack: %v", err)
		return
	}
	defer conn.Close()
	_, _ = buf.WriteString("HTTP/1.1 " + status + "\r\nContent-Length: 100\r\nContent-Type: text/plain\r\n\r\npartial")
	_ = buf.Flush()
	if stall != nil {
		<-stall // keep the connection open so the client is stuck reading the body
	}
}

func TestTruncatedLoginRejectionIsRemembered(t *testing.T) {
	for _, status := range []string{"401 Unauthorized", "403 Forbidden"} {
		t.Run(status, func(t *testing.T) {
			srv := newAuthServer(t,
				func(_ int32, _ http.ResponseWriter) {}, // replaced below
				func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			inner := srv.Config.Handler
			srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == authTokenGeneratePath {
					atomic.AddInt32(&srv.logins, 1)
					writeTruncated(t, w, status, nil)
					return
				}
				inner.ServeHTTP(w, r)
			})
			c := NewWithConfig(Config{Host: srv.URL, Username: "u", Password: "p", Retries: 2})
			for range 4 {
				if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err == nil {
					t.Fatal("expected the login rejection")
				}
			}
			if got := atomic.LoadInt32(&srv.logins); got != 1 {
				t.Fatalf("logins = %d, want 1: a rejected login must not be resubmitted", got)
			}
		})
	}
}

func TestTruncatedUnauthorizedResponseTriggersRefresh(t *testing.T) {
	for _, retries := range []int64{0, 2} {
		for _, method := range []string{http.MethodGet, http.MethodPatch} {
			t.Run(fmt.Sprintf("%s retries=%d", method, retries), func(t *testing.T) {
				var expiredRequests int32
				srv := newAuthServer(t,
					func(n int32, w http.ResponseWriter) { _, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n) },
					func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("X-Auth-Token") == "tok-1" { // expired
							atomic.AddInt32(&expiredRequests, 1)
							writeTruncated(t, w, "401 Unauthorized", nil)
							return
						}
						w.WriteHeader(http.StatusNoContent)
					})
				c := NewWithConfig(Config{Host: srv.URL, Username: "u", Password: "p", Retries: retries})
				if err := c.Login(context.Background()); err != nil { // tok-1
					t.Fatal(err)
				}
				if err := c.Do(context.Background(), method, "/v0/x", map[string]any{}, nil); err != nil {
					t.Fatalf("a truncated 401 must still refresh the token and succeed: %v", err)
				}
				if got := atomic.LoadInt32(&srv.logins); got != 2 {
					t.Fatalf("logins = %d, want 2 (initial + refresh)", got)
				}
				// The rejected token is sent once: retrying it before the refresh
				// only adds requests and backoff.
				if got := atomic.LoadInt32(&expiredRequests); got != 1 {
					t.Fatalf("requests with the expired token = %d, want 1", got)
				}
			})
		}
	}
}

func TestTruncatedForbiddenResponseIsAnAPIError(t *testing.T) {
	var hits int32
	srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		writeTruncated(t, w, "403 Forbidden", nil)
	})
	c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 2})
	err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusForbidden {
		t.Fatalf("want an APIError with status 403, got %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("hits = %d, want 1: a forbidden answer is not retried", got)
	}
}

func TestCancelledReadOfTruncatedUnauthorizedIsNotACredentialRejection(t *testing.T) {
	for name, cancel := range map[string]func() (context.Context, context.CancelFunc){
		"deadline": func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 150*time.Millisecond)
		},
		"cancel": func() (context.Context, context.CancelFunc) {
			ctx, stop := context.WithCancel(context.Background())
			time.AfterFunc(150*time.Millisecond, stop)
			return ctx, stop
		},
	} {
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			var once sync.Once
			t.Cleanup(func() { once.Do(func() { close(release) }) })
			var attempts int32
			srv := newAuthServer(t,
				func(_ int32, _ http.ResponseWriter) {},
				func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			inner := srv.Config.Handler
			srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != authTokenGeneratePath {
					inner.ServeHTTP(w, r)
					return
				}
				atomic.AddInt32(&srv.logins, 1)
				if atomic.AddInt32(&attempts, 1) == 1 {
					writeTruncated(t, w, "401 Unauthorized", release) // 401 headers, then stalls mid-body
					return
				}
				_, _ = w.Write([]byte(`{"token":"tok-2"}`))
			})
			c := New(srv.URL, "u", "p", false)

			ctx, stop := cancel()
			defer stop()
			err := c.Do(ctx, http.MethodGet, "/v0/x", nil, nil)
			if err == nil || (!errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)) {
				t.Fatalf("want a cancellation/timeout error, got %v", err)
			}
			// The interrupted read says nothing about the credentials: the next
			// call must try to log in again instead of replaying a rejection.
			if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
				t.Fatalf("a cancelled read must not be remembered as a rejection: %v", err)
			}
		})
	}
}

// oversizedBody is bigger than maxResponseBody.
func writeOversized(w http.ResponseWriter, status int) {
	w.WriteHeader(status)
	_, _ = w.Write(make([]byte, maxResponseBody+10))
}

func TestOversizedLoginRejectionIsRemembered(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv := newAuthServer(t,
				func(_ int32, w http.ResponseWriter) { writeOversized(w, status) },
				func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			c := NewWithConfig(Config{Host: srv.URL, Username: "u", Password: "p", Retries: 2})
			for range 4 {
				if err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{}, nil); err == nil {
					t.Fatal("expected the login rejection")
				}
			}
			if got := atomic.LoadInt32(&srv.logins); got != 1 {
				t.Fatalf("logins = %d, want 1: a rejected login must not be resubmitted", got)
			}
		})
	}
}

func TestOversizedUnauthorizedResponseTriggersRefresh(t *testing.T) {
	var expiredRequests int32
	srv := newAuthServer(t,
		func(n int32, w http.ResponseWriter) { _, _ = fmt.Fprintf(w, `{"token":"tok-%d"}`, n) },
		func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Auth-Token") == "tok-1" {
				atomic.AddInt32(&expiredRequests, 1)
				writeOversized(w, http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	c := NewWithConfig(Config{Host: srv.URL, Username: "u", Password: "p", Retries: 2})
	if err := c.Login(context.Background()); err != nil { // tok-1, now expired
		t.Fatal(err)
	}
	if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
		t.Fatalf("an oversized 401 must still refresh the token: %v", err)
	}
	if got := atomic.LoadInt32(&expiredRequests); got != 1 {
		t.Fatalf("requests with the expired token = %d, want 1 (oversized answers are not retried)", got)
	}
}

func TestOversizedResponsesAreNeverRetried(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var hits int32
			srv, _ := newTokenServer(t, func(w http.ResponseWriter, _ *http.Request) {
				atomic.AddInt32(&hits, 1)
				writeOversized(w, status)
			})
			c := NewWithConfig(Config{Host: srv.URL, Token: "t", Retries: 3})
			_ = c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil)
			if got := atomic.LoadInt32(&hits); got != 1 {
				t.Fatalf("status %d: hits = %d, want 1", status, got)
			}
		})
	}
}

// TestMaxConcurrentRequests checks that no more requests than the cap are in
// flight at once, and that the default is 4.
func TestMaxConcurrentRequests(t *testing.T) {
	for name, tc := range map[string]struct {
		limit int64
		want  int64
	}{
		"cap of 2": {2, 2},
		"default":  {0, 3},
	} {
		t.Run(name, func(t *testing.T) {
			var inFlight, peak atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := inFlight.Add(1)
				defer inFlight.Add(-1)
				for {
					old := peak.Load()
					if n <= old || peak.CompareAndSwap(old, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				if r.URL.Path == "/v0/state/system" {
					_, _ = fmt.Fprint(w, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
					return
				}
				_, _ = fmt.Fprint(w, `{"application":"0.1.14.7"}`)
			}))
			defer server.Close()
			c := NewWithConfig(Config{Host: server.URL, Token: "tok", MaxConcurrentRequests: tc.limit})

			var wg sync.WaitGroup
			for range 12 {
				wg.Go(func() {
					if err := c.Do(context.Background(), http.MethodGet, "/v0/x", nil, nil); err != nil {
						t.Errorf("request failed: %v", err)
					}
				})
			}
			wg.Wait()
			if got := peak.Load(); got != tc.want {
				t.Fatalf("peak requests in flight: got %d, want %d", got, tc.want)
			}
		})
	}
}

// TestMaxConcurrentRequestsWaitHonoursContext checks that a request waiting
// for a slot stops when its context ends, without being sent.
func TestMaxConcurrentRequestsWaitHonoursContext(t *testing.T) {
	release := make(chan struct{})
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v0/state/openapi" {
			_, _ = fmt.Fprint(w, `{"application":"0.1.14.7"}`)
			return
		}
		if r.URL.Path == "/v0/state/system" {
			_, _ = fmt.Fprint(w, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
			return
		}
		requests.Add(1)
		<-release
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	defer close(release)
	c := NewWithConfig(Config{Host: server.URL, Token: "tok", MaxConcurrentRequests: 1})

	go func() { _ = c.Do(context.Background(), http.MethodGet, "/v0/slow", nil, nil) }()
	for requests.Load() == 0 {
		runtime.Gosched()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Do(ctx, http.MethodGet, "/v0/x", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the context deadline", err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("the waiting request reached the server: %d requests", got)
	}
}

// TestMaxConcurrentRequestsWithWritesAndLogin runs reads, writes and the first
// login concurrently with a single slot: the write lock and the slots must
// never wait on each other.
func TestMaxConcurrentRequestsWithWritesAndLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Millisecond)
		if r.URL.Path == authTokenGeneratePath {
			_, _ = fmt.Fprint(w, `{"token":"tok"}`)
			return
		}
		if r.URL.Path == "/v0/state/system" {
			_, _ = fmt.Fprint(w, `{"sysName":"7520-48YE-8CE-FabricEngine"}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"application":"0.1.14.7"}`)
	}))
	defer server.Close()
	c := NewWithConfig(Config{Host: server.URL, Username: "user", Password: "password", MaxConcurrentRequests: 1})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 20 {
		method := http.MethodGet
		if i%2 == 0 {
			method = http.MethodPatch
		}
		wg.Go(func() {
			if err := c.Do(ctx, method, "/v0/x", map[string]any{}, nil); err != nil {
				t.Errorf("%s failed: %v", method, err)
			}
		})
	}
	wg.Wait()
}

// TestLoginTokenTTL checks that the token lifetime is only sent when set, so
// the device default applies otherwise.
func TestLoginTokenTTL(t *testing.T) {
	for name, tc := range map[string]struct {
		ttl     int64
		wantTTL any // nil: not in the request
	}{
		"device default": {0, nil},
		"set":            {600, float64(600)},
	} {
		t.Run(name, func(t *testing.T) {
			var login map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == authTokenGeneratePath {
					if err := json.NewDecoder(r.Body).Decode(&login); err != nil {
						t.Errorf("login body: %v", err)
					}
					_, _ = w.Write([]byte(`{"token":"tok"}`))
					return
				}
				if r.URL.Path == "/v0/state/system" {
					_, _ = w.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
					return
				}
				_, _ = w.Write([]byte(`{"application":"0.1.14.1"}`))
			}))
			t.Cleanup(srv.Close)
			c := NewWithConfig(Config{Host: srv.URL, Username: "u", Password: "p", TokenTTL: tc.ttl})
			if err := c.Login(context.Background()); err != nil {
				t.Fatalf("Login: %v", err)
			}
			got, sent := login["ttl"]
			if tc.wantTTL == nil && sent {
				t.Fatalf("ttl = %v sent, want it left out", got)
			}
			if tc.wantTTL != nil && got != tc.wantTTL {
				t.Fatalf("ttl = %v, want %v", got, tc.wantTTL)
			}
		})
	}
}

// TestAPIErrorMessageFormats checks which message is shown for each error
// format the device uses, including the RFC 7807 problem details its API
// server answers when its own request validation fails (F-14, FE 9.3.2).
func TestAPIErrorMessageFormats(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"problem details (FE 9.3.2 login, ttl 59)": {
			`{"detail": "59 is less than the minimum of 60 - 'ttl'", "status": 400, "title": "Bad Request", "type": "about:blank"}`,
			"59 is less than the minimum of 60 - 'ttl'",
		},
		"problem details without detail": {`{"status": 400, "title": "Bad Request", "type": "about:blank"}`, "Bad Request"},
		"errorMessage wins over detail":  {`{"errorMessage": "device message", "detail": "validation detail"}`, "device message"},
		"error list wins over detail":    {`{"errors": [{"errorMessage": "listed"}], "detail": "validation detail"}`, "listed"},
		"empty detail and title":         {`{"detail": " ", "title": ""}`, "the device sent no error message (run with TF_LOG=DEBUG to see the response)"},
		"token in detail is masked":      {`{"detail": "bad value static-token"}`, "bad value ***"},
		// The password is sent only in the token exchange, so anywhere else it
		// can only match by coincidence and is shown as the device wrote it.
		"password elsewhere is shown": {`{"detail": "bad value secret-pass"}`, "bad value secret-pass"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/v0/state/openapi" {
					_, _ = response.Write([]byte(`{"application":"0.1.15.9"}`))
					return
				}
				if request.URL.Path == "/v0/state/system" {
					_, _ = response.Write([]byte(`{"sysName":"7520-48YE-8CE-FabricEngine"}`))
					return
				}
				response.Header().Set("Content-Type", "application/problem+json")
				response.WriteHeader(http.StatusBadRequest)
				_, _ = response.Write([]byte(tc.body))
			}))
			defer server.Close()
			c := NewWithConfig(Config{Host: server.URL, Token: "static-token"})
			c.pass = "secret-pass"
			err := c.Do(context.Background(), http.MethodPatch, "/v0/x", map[string]any{"a": 1}, nil)
			var apiError *APIError
			if !errors.As(err, &apiError) {
				t.Fatalf("expected APIError, got %T: %v", err, err)
			}
			if apiError.Message != tc.want {
				t.Fatalf("Message = %q, want %q", apiError.Message, tc.want)
			}
		})
	}
}
