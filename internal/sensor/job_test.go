package sensor

import (
	"testing"
	"time"
)

func TestJobCookieScope(t *testing.T) {
	v := &Runtime{}
	v.Config.SensorID = "demo-http"
	v.Config.PrivacyKey = "local-only-test"
	now := time.Now()
	peer := "192.0.2.1"
	session, cookie := v.jobSession(peer, "", true, now, 7)
	check := func(addr, c string, at time.Time, want string) {
		t.Helper()
		if got, _ := v.jobSession(addr, c, false, at, 7); got != want {
			t.Fatal("unexpected cookie acceptance")
		}
	}
	if session == "" {
		t.Fatal("missing session")
	}
	check(peer, cookie, now, session)
	check(peer, cookie+"1", now, "")
	check("192.0.2.2", cookie, now, "")
	check(peer, cookie, now.Add(900*time.Second), "")
	v.Config.SensorID = "demo2-http"
	check(peer, cookie, now, "")
}
