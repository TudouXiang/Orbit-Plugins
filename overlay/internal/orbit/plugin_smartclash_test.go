package orbit

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestSmartClashPluginLifecycle(t *testing.T) {
	s := sampleHub(t)
	s.configureSmartClash(true)
	defer s.configureSmartClash(false)
	check := func(auth bool, want int) {
		t.Helper()
		req := httptest.NewRequest("GET", "http://127.0.0.1:9780/api/smartclash", nil)
		req.Header.Set("X-Orbit", "1")
		if auth {
			req.Header.Set("X-Orbit-Key", s.operator)
		}
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("unexpected status %v, want %v", w.Code, want)
		}
		if want == 200 {
			var v struct {
				Enabled, Running bool
				Preferences      struct{ Port int }
			}
			if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Enabled || v.Running || v.Preferences.Port != 17891 {
				t.Fatal("unexpected startup settings")
			}
		}
	}
	check(false, 403)
	check(true, 200)
	pluginCall(t, s, "/toggle", `{"id":"smartclash","enabled":false}`, true, 200)
	if s.smart.service != nil {
		t.Fatal("gateway still configured")
	}
	check(true, 403)
	pluginCall(t, s, "/toggle", `{"id":"smartclash","enabled":true}`, true, 200)
	check(true, 200)
}
