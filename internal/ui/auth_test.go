package ui

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newAuth(t *testing.T) *Auth {
	t.Helper()
	oldTime, oldMemory := argonTime, argonMemory
	argonTime, argonMemory = 1, 64
	t.Cleanup(func() { argonTime, argonMemory = oldTime, oldMemory })
	return &Auth{Dir: t.TempDir()}
}

func request(header, value, remote string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	if header != "" {
		r.Header.Set(header, value)
	}
	if remote != "" {
		r.RemoteAddr = remote
	}
	return r
}

func withSession(key string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: sessionName, Value: key})
	return r
}

func TestSetupAndLogin(t *testing.T) {
	a := newAuth(t)
	if !a.SetupNeeded() {
		t.Fatal("setup should be needed")
	}
	if err := a.Setup("ada", "short"); err == nil {
		t.Error("a short password was accepted")
	}
	if err := a.Setup("ada", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if a.SetupNeeded() {
		t.Error("setup is still needed")
	}
	if err := a.Setup("eve", "correct horse"); err == nil {
		t.Error("setup ran twice")
	}

	if _, err := a.Login("ada", "wrong", "192.0.2.1"); err != errBadLogin {
		t.Errorf("wrong password: %v", err)
	}
	if _, err := a.Login("ghost", "correct horse", "192.0.2.1"); err != errBadLogin {
		t.Errorf("unknown user: %v", err)
	}
	key, err := a.Login("ada", "correct horse", "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	id, ok := a.Identify(withSession(key))
	if !ok || id != (Identity{Name: "ada", Role: Admin, Via: "session"}) {
		t.Errorf("identity = %+v, %v", id, ok)
	}
	if _, ok := a.Identify(withSession("forged")); ok {
		t.Error("a forged session was accepted")
	}
	a.Logout(key)
	if _, ok := a.Identify(withSession(key)); ok {
		t.Error("the session survived logout")
	}

	data, err := os.ReadFile(filepath.Join(a.Dir, "auth.json"))
	if err != nil || strings.Contains(string(data), "correct horse") || !strings.Contains(string(data), "$argon2id$") {
		t.Errorf("auth.json = %s, %v", data, err)
	}
	reopened := &Auth{Dir: a.Dir}
	if _, err := reopened.Login("ada", "correct horse", ""); err != nil {
		t.Errorf("login after a restart: %v", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	a := newAuth(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	_ = a.Setup("ada", "correct horse")
	key, _ := a.Login("ada", "correct horse", "")
	now = now.Add(11 * time.Hour)
	if _, ok := a.Identify(withSession(key)); !ok {
		t.Error("the session ended early")
	}
	now = now.Add(2 * time.Hour)
	if _, ok := a.Identify(withSession(key)); ok {
		t.Error("the session did not expire")
	}
}

func TestFailedLoginsAreLimited(t *testing.T) {
	a := newAuth(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	_ = a.Setup("ada", "correct horse")
	for i := 0; i < 10; i++ {
		if _, err := a.Login("ada", "wrong", "192.0.2.1"); err != errBadLogin {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := a.Login("ada", "correct horse", "192.0.2.1"); err != errTooMany {
		t.Errorf("eleventh attempt: %v", err)
	}
	if _, err := a.Login("ada", "correct horse", "192.0.2.2"); err != nil {
		t.Errorf("another address: %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := a.Login("ada", "correct horse", "192.0.2.1"); err != nil {
		t.Errorf("after a minute: %v", err)
	}
}

func TestUsers(t *testing.T) {
	a := newAuth(t)
	_ = a.Setup("ada", "correct horse")
	if err := a.PutUser("bob", "", Operator); err == nil {
		t.Error("an account was made without a password")
	}
	if err := a.PutUser("bad name", "correct horse", Viewer); err == nil {
		t.Error("a bad name was accepted")
	}
	if err := a.PutUser("bob", "correct horse", "root"); err == nil {
		t.Error("an unknown role was accepted")
	}
	if err := a.PutUser("bob", "correct horse", Operator); err != nil {
		t.Fatal(err)
	}
	key, _ := a.Login("bob", "correct horse", "")
	if err := a.PutUser("bob", "", Viewer); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Identify(withSession(key)); ok {
		t.Error("a role change should end the user's sessions")
	}
	if _, err := a.Login("bob", "correct horse", ""); err != nil {
		t.Errorf("a role change lost the password: %v", err)
	}
	if err := a.PutUser("ada", "", Viewer); err == nil {
		t.Error("the last admin was demoted")
	}
	if err := a.DeleteUser("ada"); err == nil {
		t.Error("the last admin was removed")
	}
	_, _, _ = a.NewToken("bob's script", Viewer, "bob")
	if err := a.DeleteUser("bob"); err != nil {
		t.Fatal(err)
	}
	if got := a.Users(); len(got) != 1 || got[0] != (User{Name: "ada", Role: Admin}) {
		t.Errorf("users = %+v", got)
	}
	if got := a.Tokens(); len(got) != 0 {
		t.Errorf("tokens = %+v", got)
	}
}

func TestTokens(t *testing.T) {
	a := newAuth(t)
	_ = a.Setup("ada", "correct horse")
	tok, secret, err := a.NewToken("grafana", Viewer, "ada")
	if err != nil || !strings.HasPrefix(secret, "rgk_") || tok.Hash != "" {
		t.Fatalf("token = %+v %q %v", tok, secret, err)
	}
	id, ok := a.Identify(request("Authorization", "Bearer "+secret, ""))
	if !ok || id != (Identity{Name: "grafana", Role: Viewer, Via: "token"}) {
		t.Errorf("identity = %+v, %v", id, ok)
	}
	if _, ok := a.Identify(request("Authorization", "Bearer rgk_forged", "")); ok {
		t.Error("a forged token was accepted")
	}
	data, _ := os.ReadFile(filepath.Join(a.Dir, "auth.json"))
	if strings.Contains(string(data), secret) {
		t.Error("the token secret was stored")
	}
	if err := a.DeleteToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Identify(request("Authorization", "Bearer "+secret, "")); ok {
		t.Error("a revoked token was accepted")
	}
	if _, _, err := a.NewToken(" ", Viewer, "ada"); err == nil {
		t.Error("a nameless token was made")
	}
}

func TestTrustedHeader(t *testing.T) {
	a := newAuth(t)
	a.TrustedHeader = "Remote-User"
	a.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/28")}
	_ = a.Setup("ada", "correct horse")

	id, ok := a.Identify(request("Remote-User", "ada", "192.0.2.3:5555"))
	if !ok || id != (Identity{Name: "ada", Role: Admin, Via: "header"}) {
		t.Errorf("known user = %+v, %v", id, ok)
	}
	id, ok = a.Identify(request("Remote-User", "carol@example.org", "192.0.2.3:5555"))
	if !ok || id.Role != Viewer {
		t.Errorf("unknown user = %+v, %v", id, ok)
	}
	a.TrustedRole = Operator
	if id, _ := a.Identify(request("Remote-User", "carol@example.org", "192.0.2.3:5555")); id.Role != Operator {
		t.Errorf("default role = %s", id.Role)
	}
	if _, ok := a.Identify(request("Remote-User", "ada", "192.0.2.200:5555")); ok {
		t.Error("the header was believed from an untrusted address")
	}
	a.TrustedHeader = ""
	if _, ok := a.Identify(request("Remote-User", "ada", "192.0.2.3:5555")); ok {
		t.Error("the header was believed with trusted-header mode off")
	}
}

func TestAuditLog(t *testing.T) {
	a := newAuth(t)
	a.Audit(AuditEntry{Actor: "ada", Role: Admin, Action: "model.save", Detail: "shorter settle"})
	a.Audit(AuditEntry{Actor: "bob", Role: Operator, Action: "run.start", Detail: "drill"})
	got := a.AuditLog(10)
	if len(got) != 2 || got[0].Actor != "bob" || got[1].Action != "model.save" || got[0].Time.IsZero() {
		t.Errorf("log = %+v", got)
	}
	if got := a.AuditLog(1); len(got) != 1 {
		t.Errorf("limited log = %+v", got)
	}
}

func TestRoles(t *testing.T) {
	if !Admin.Allows(Viewer) || !Operator.Allows(Operator) || Viewer.Allows(Operator) || Role("root").Allows(Viewer) || Admin.Allows("") {
		t.Error("role order is wrong")
	}
}

func sha256Base64(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
