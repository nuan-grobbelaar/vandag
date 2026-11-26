package pbhookstest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
	_ "github.com/pocketbase/pocketbase/migrations"
	"github.com/pocketbase/pocketbase/plugins/jsvm"
	"github.com/pocketbase/pocketbase/tools/security"
)

const (
	colName   = "vandag_device_codes"
	webURL    = "https://vandag.example.test"
	userEmail = "mum@example.test"
	userPass  = "correct-horse-battery"
)

type env struct {
	t   *testing.T
	app core.App
	srv *httptest.Server
}

// newEnv boots PocketBase in-process with the real pb_hooks/ directory,
// imports vandag-pb-schema.json, and serves the router over httptest.
func newEnv(t *testing.T) *env {
	t.Helper()
	t.Setenv("VANDAG_WEB_URL", webURL)

	app := core.NewBaseApp(core.BaseAppConfig{DataDir: t.TempDir(), EncryptionEnv: "pb_test_env"})
	hooksDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	jsvm.MustRegister(app, jsvm.Config{HooksDir: hooksDir})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}

	schema, err := os.ReadFile("../../vandag-pb-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	// vandag-pb-schema.json is imported verbatim, except that the OTHER
	// collections' API rules are nulled: the committed file is missing the
	// `vandag_members.user` field that those rules reference (it was added by
	// hand in the live admin UI), so PocketBase refuses to validate them.
	// vandag_device_codes is imported exactly as committed.
	var cols []map[string]any
	if err := json.Unmarshal(schema, &cols); err != nil {
		t.Fatal(err)
	}
	for _, c := range cols {
		if c["name"] == colName {
			continue
		}
		for _, k := range []string{"listRule", "viewRule", "createRule", "updateRule", "deleteRule"} {
			c[k] = nil
		}
	}
	patched, _ := json.Marshal(cols)
	if err := app.ImportCollectionsByMarshaledJSON(patched, false); err != nil {
		t.Fatalf("import schema: %v", err)
	}

	users, err := app.FindCollectionByNameOrId("users")
	if err != nil {
		t.Fatal(err)
	}
	u := core.NewRecord(users)
	u.SetEmail(userEmail)
	u.SetPassword(userPass)
	u.SetVerified(true)
	u.Set("name", "Mum")
	if err := app.Save(u); err != nil {
		t.Fatal(err)
	}

	router, err := apis.NewRouter(app)
	if err != nil {
		t.Fatal(err)
	}
	se := &core.ServeEvent{App: app, Router: router}
	var srv *httptest.Server
	err = app.OnServe().Trigger(se, func(e *core.ServeEvent) error {
		mux, err := e.Router.BuildMux()
		if err != nil {
			return err
		}
		srv = httptest.NewServer(mux)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return &env{t: t, app: app, srv: srv}
}

type resp struct {
	Status int
	Raw    string
	Body   map[string]any
}

func (e *env) do(method, path, token string, body any) resp {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	return e.send(req)
}

func (e *env) send(req *http.Request) resp {
	e.t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	r := resp{Status: res.StatusCode, Raw: string(raw)}
	_ = json.Unmarshal(raw, &r.Body)
	return r
}

func (e *env) webLogin() string {
	e.t.Helper()
	r := e.do("POST", "/api/collections/users/auth-with-password", "",
		map[string]any{"identity": userEmail, "password": userPass})
	if r.Status != 200 {
		e.t.Fatalf("login failed: %d %s", r.Status, r.Raw)
	}
	return r.Body["token"].(string)
}

type started struct {
	DeviceCode, UserCode, URI, URIComplete string
	ExpiresIn, Interval                    float64
}

func (e *env) start(name string) started {
	e.t.Helper()
	r := e.do("POST", "/api/vandag/device/start", "", map[string]any{"device_name": name})
	if r.Status != 200 {
		e.t.Fatalf("start: %d %s", r.Status, r.Raw)
	}
	return started{
		DeviceCode:  r.Body["device_code"].(string),
		UserCode:    r.Body["user_code"].(string),
		URI:         r.Body["verification_uri"].(string),
		URIComplete: r.Body["verification_uri_complete"].(string),
		ExpiresIn:   r.Body["expires_in"].(float64),
		Interval:    r.Body["interval"].(float64),
	}
}

func (e *env) poll(deviceCode string) resp {
	return e.do("POST", "/api/vandag/device/token", "", map[string]any{"device_code": deviceCode})
}

// unthrottle clears last_poll_at so the next poll isn't slow_down.
func (e *env) unthrottle(userCode string) {
	e.t.Helper()
	rec, err := e.app.FindFirstRecordByData(colName, "user_code", userCode)
	if err != nil {
		e.t.Fatal(err)
	}
	rec.Set("last_poll_at", "")
	if err := e.app.Save(rec); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) rowCount() int {
	e.t.Helper()
	recs, err := e.app.FindAllRecords(colName)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(recs)
}

func (e *env) expectErr(r resp, status int, code string) {
	e.t.Helper()
	if r.Status != status || r.Body["error"] != code {
		e.t.Fatalf("want %d {error:%s}, got %d %s", status, code, r.Status, r.Raw)
	}
}

func approve(e *env, token, code string, ok bool) resp {
	return e.do("POST", "/api/vandag/device/approve", token, map[string]any{"user_code": code, "approve": ok})
}

func TestHappyPathEndToEnd(t *testing.T) {
	e := newEnv(t)
	webToken := e.webLogin()
	s := e.start("  Kitchen TUI  ")

	if s.ExpiresIn != 600 || s.Interval != 5 {
		t.Fatalf("expires_in/interval: %v/%v", s.ExpiresIn, s.Interval)
	}
	if len(s.DeviceCode) != 43 {
		t.Fatalf("device_code length %d", len(s.DeviceCode))
	}
	if s.URI != webURL+"/link" || s.URIComplete != webURL+"/link?code="+s.UserCode {
		t.Fatalf("uris: %q %q", s.URI, s.URIComplete)
	}
	const alpha = "BCDFGHJKLMNPQRSTVWXZ"
	if len(s.UserCode) != 9 || s.UserCode[4] != '-' {
		t.Fatalf("user_code shape %q", s.UserCode)
	}
	for _, c := range strings.ReplaceAll(s.UserCode, "-", "") {
		if !strings.ContainsRune(alpha, c) {
			t.Fatalf("user_code char %q outside alphabet", c)
		}
	}

	// pending
	e.expectErr(e.poll(s.DeviceCode), 400, "authorization_pending")

	// lookup shows the (trimmed) device name
	lk := e.do("GET", "/api/vandag/device/lookup?code="+s.UserCode, webToken, nil)
	if lk.Status != 200 || lk.Body["device_name"] != "Kitchen TUI" || lk.Body["user_code"] != s.UserCode || lk.Body["expires_at"] == "" {
		t.Fatalf("lookup: %d %s", lk.Status, lk.Raw)
	}

	// approve
	ap := approve(e, webToken, s.UserCode, true)
	if ap.Status != 200 || ap.Raw != "{}" {
		t.Fatalf("approve: %d %q", ap.Status, ap.Raw)
	}
	row, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	user, _ := e.app.FindAuthRecordByEmail("users", userEmail)
	if row.GetString("status") != "approved" || row.GetString("user") != user.Id {
		t.Fatalf("row after approve: status=%s user=%s", row.GetString("status"), row.GetString("user"))
	}

	// token (poll was > 0s ago but < 5s: unthrottle like a client waiting `interval`)
	e.unthrottle(s.UserCode)
	tk := e.poll(s.DeviceCode)
	if tk.Status != 200 {
		t.Fatalf("token: %d %s", tk.Status, tk.Raw)
	}
	token, _ := tk.Body["token"].(string)
	rec, _ := tk.Body["record"].(map[string]any)
	if token == "" || rec["id"] != user.Id || rec["email"] != userEmail {
		t.Fatalf("token body: %s", tk.Raw)
	}

	// §9.1(3): row deleted in the same request
	if n := e.rowCount(); n != 0 {
		t.Fatalf("expected row deleted, %d left", n)
	}

	// the minted token works against auth-refresh
	rf := e.do("POST", "/api/collections/users/auth-refresh", token, nil)
	if rf.Status != 200 || rf.Body["record"].(map[string]any)["id"] != user.Id {
		t.Fatalf("auth-refresh: %d %s", rf.Status, rf.Raw)
	}

	// second /token call: invalid_grant
	e.expectErr(e.poll(s.DeviceCode), 400, "invalid_grant")
}

func TestStartValidation(t *testing.T) {
	e := newEnv(t)
	for name, body := range map[string]any{
		"missing":    map[string]any{},
		"empty":      map[string]any{"device_name": ""},
		"whitespace": map[string]any{"device_name": "   "},
		"too long":   map[string]any{"device_name": strings.Repeat("a", 65)},
		"not string": map[string]any{"device_name": 12},
	} {
		t.Run(name, func(t *testing.T) {
			r := e.do("POST", "/api/vandag/device/start", "", body)
			e.expectErr(r, 400, "invalid_request")
		})
	}
	// exactly 64 is fine; surrounding whitespace is trimmed before the check
	if r := e.do("POST", "/api/vandag/device/start", "", map[string]any{"device_name": " " + strings.Repeat("a", 64) + " "}); r.Status != 200 {
		t.Fatalf("64 chars should pass: %d %s", r.Status, r.Raw)
	}
	if e.rowCount() != 1 {
		t.Fatalf("rejected starts must not create rows")
	}
}

func TestTokenErrors(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()

	// invalid_grant: unknown / missing code
	e.expectErr(e.poll("nope"), 400, "invalid_grant")
	e.expectErr(e.do("POST", "/api/vandag/device/token", "", map[string]any{}), 400, "invalid_grant")

	// authorization_pending then slow_down on an immediate re-poll
	s := e.start("t")
	e.expectErr(e.poll(s.DeviceCode), 400, "authorization_pending")
	e.expectErr(e.poll(s.DeviceCode), 400, "slow_down")
	// slow_down also applies when the row is already approved: no token leaks
	approve(e, web, s.UserCode, true)
	e.expectErr(e.poll(s.DeviceCode), 400, "slow_down")
	if e.rowCount() != 1 {
		t.Fatal("slow_down must not consume the row")
	}

	// slow_down clears once last_poll_at is older than interval
	rec, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	rec.Set("last_poll_at", time.Now().Add(-6*time.Second).UTC().Format("2006-01-02 15:04:05.000Z"))
	e.app.Save(rec)
	if r := e.poll(s.DeviceCode); r.Status != 200 {
		t.Fatalf("expected token after interval, got %d %s", r.Status, r.Raw)
	}

	// access_denied (row deleted)
	d := e.start("d")
	approve(e, web, d.UserCode, false)
	e.expectErr(e.poll(d.DeviceCode), 400, "access_denied")
	if e.rowCount() != 0 {
		t.Fatal("denied row must be deleted")
	}
	e.expectErr(e.poll(d.DeviceCode), 400, "invalid_grant")

	// expired_token (row deleted), for both pending and approved rows
	for _, approved := range []bool{false, true} {
		x := e.start("x")
		if approved {
			approve(e, web, x.UserCode, true)
		}
		expire(e, x.UserCode)
		e.expectErr(e.poll(x.DeviceCode), 400, "expired_token")
		if e.rowCount() != 0 {
			t.Fatal("expired row must be deleted")
		}
		e.expectErr(e.poll(x.DeviceCode), 400, "invalid_grant")
	}
}

func expire(e *env, userCode string) {
	e.t.Helper()
	rec, err := e.app.FindFirstRecordByData(colName, "user_code", userCode)
	if err != nil {
		e.t.Fatal(err)
	}
	rec.Set("expires_at", time.Now().Add(-time.Minute).UTC().Format("2006-01-02 15:04:05.000Z"))
	if err := e.app.Save(rec); err != nil {
		e.t.Fatal(err)
	}
}

func TestExpiryWindowIs600s(t *testing.T) {
	e := newEnv(t)
	before := time.Now()
	s := e.start("t")
	rec, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	exp := rec.GetDateTime("expires_at").Time()
	d := exp.Sub(before)
	if d < 599*time.Second || d > 601*time.Second {
		t.Fatalf("expires_at is %v from now, want ~600s", d)
	}
}

func TestStartSweepsExpiredRows(t *testing.T) {
	e := newEnv(t)
	a := e.start("a")
	b := e.start("b")
	expire(e, a.UserCode)
	if e.rowCount() != 2 {
		t.Fatal("setup")
	}
	e.start("c")
	if _, err := e.app.FindFirstRecordByData(colName, "user_code", a.UserCode); err == nil {
		t.Fatal("expired row should have been swept by /start")
	}
	if _, err := e.app.FindFirstRecordByData(colName, "user_code", b.UserCode); err != nil {
		t.Fatal("live row must survive the sweep")
	}
	if e.rowCount() != 2 {
		t.Fatalf("want 2 rows (b, c), got %d", e.rowCount())
	}
}

func TestOnlyHashStoredAndCollectionLocked(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()
	s := e.start("t")

	rec, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	want := security.SHA256(s.DeviceCode)
	if rec.GetString("device_code_hash") != want {
		t.Fatalf("hash mismatch: %q vs %q", rec.GetString("device_code_hash"), want)
	}
	for k, v := range rec.FieldsData() {
		if str, ok := v.(string); ok && strings.Contains(str, s.DeviceCode) {
			t.Fatalf("raw device_code stored in field %s", k)
		}
	}

	// All API rules null, plus unique indexes.
	col, _ := e.app.FindCollectionByNameOrId(colName)
	for name, rule := range map[string]*string{
		"list": col.ListRule, "view": col.ViewRule, "create": col.CreateRule,
		"update": col.UpdateRule, "delete": col.DeleteRule,
	} {
		if rule != nil {
			t.Fatalf("%s rule must be null, got %q", name, *rule)
		}
	}
	idx := strings.Join(col.Indexes, "\n")
	if !strings.Contains(idx, "UNIQUE INDEX") || !strings.Contains(idx, "`device_code_hash`") || !strings.Contains(idx, "`user_code`") {
		t.Fatalf("missing unique indexes: %s", idx)
	}

	// Normal records API is closed to a signed-in user (and anonymous).
	base := "/api/collections/" + colName + "/records"
	for _, tok := range []string{web, ""} {
		for _, c := range []struct {
			m, p string
			b    any
		}{
			{"GET", base, nil},
			{"GET", base + "/" + rec.Id, nil},
			{"POST", base, map[string]any{"device_code_hash": "x", "user_code": "BBBB-BBBB", "status": "approved", "expires_at": "2099-01-01 00:00:00.000Z"}},
			{"PATCH", base + "/" + rec.Id, map[string]any{"status": "approved"}},
			{"DELETE", base + "/" + rec.Id, nil},
		} {
			r := e.do(c.m, c.p, tok, c.b)
			if r.Status != 403 && r.Status != 404 && r.Status != 401 {
				t.Fatalf("%s %s (auth=%v) should be refused, got %d %s", c.m, c.p, tok != "", r.Status, r.Raw)
			}
			if strings.Contains(r.Raw, s.UserCode) || strings.Contains(r.Raw, want) {
				t.Fatalf("leaked row data: %s", r.Raw)
			}
		}
	}
	// list must not return items either
	if r := e.do("GET", base, web, nil); r.Status == 200 {
		t.Fatalf("list returned 200: %s", r.Raw)
	}
	if e.rowCount() != 1 {
		t.Fatal("row tampered with via records API")
	}
}

func TestLookupAndApproveRequireAuth(t *testing.T) {
	e := newEnv(t)
	s := e.start("t")

	if r := e.do("GET", "/api/vandag/device/lookup?code="+s.UserCode, "", nil); r.Status != 401 {
		t.Fatalf("lookup anon: %d %s", r.Status, r.Raw)
	}
	if r := approve(e, "", s.UserCode, true); r.Status != 401 {
		t.Fatalf("approve anon: %d %s", r.Status, r.Raw)
	}
	// garbage token also refused
	if r := approve(e, "not-a-token", s.UserCode, true); r.Status != 401 {
		t.Fatalf("approve bad token: %d", r.Status)
	}

	// a superuser (not a `users` record) is refused too: requireAuth("users")
	su, err := e.app.FindCollectionByNameOrId(core.CollectionNameSuperusers)
	if err != nil {
		t.Fatal(err)
	}
	sr := core.NewRecord(su)
	sr.SetEmail("root@example.test")
	sr.SetPassword("super-secret-pass")
	if err := e.app.Save(sr); err != nil {
		t.Fatal(err)
	}
	tok, _ := sr.NewAuthToken()
	if r := approve(e, tok, s.UserCode, true); r.Status != 401 && r.Status != 403 {
		t.Fatalf("approve as superuser: %d %s", r.Status, r.Raw)
	}

	// and unauthenticated attempts changed nothing
	row, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	if row.GetString("status") != "pending" || row.GetString("user") != "" {
		t.Fatal("row modified by unauthenticated approve")
	}
	// start and token are open without auth
	e.expectErr(e.poll(s.DeviceCode), 400, "authorization_pending")
}

func TestLookupAndApproveNotFound(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()

	// unknown / malformed codes
	for _, c := range []string{"", "BBBB-BBBB", "short", "AEIOU-XYZ"} {
		if r := e.do("GET", "/api/vandag/device/lookup?code="+c, web, nil); r.Status != 404 {
			t.Fatalf("lookup %q: %d %s", c, r.Status, r.Raw)
		}
		if r := approve(e, web, c, true); r.Status != 404 {
			t.Fatalf("approve %q: %d %s", c, r.Status, r.Raw)
		}
	}

	// expired
	x := e.start("x")
	expire(e, x.UserCode)
	if r := e.do("GET", "/api/vandag/device/lookup?code="+x.UserCode, web, nil); r.Status != 404 {
		t.Fatalf("lookup expired: %d", r.Status)
	}
	y := e.start("y")
	expire(e, y.UserCode)
	if r := approve(e, web, y.UserCode, true); r.Status != 404 {
		t.Fatalf("approve expired: %d", r.Status)
	}
	// the expired row can't be approved afterwards either
	e.expectErr(e.poll(y.DeviceCode), 400, "invalid_grant")

	// not pending: already approved / denied
	a := e.start("a")
	approve(e, web, a.UserCode, true)
	if r := e.do("GET", "/api/vandag/device/lookup?code="+a.UserCode, web, nil); r.Status != 404 {
		t.Fatalf("lookup approved: %d", r.Status)
	}
	if r := approve(e, web, a.UserCode, false); r.Status != 404 {
		t.Fatalf("re-approve: %d", r.Status)
	}
	row, _ := e.app.FindFirstRecordByData(colName, "user_code", a.UserCode)
	if row.GetString("status") != "approved" {
		t.Fatal("approved row was flipped")
	}
	d := e.start("d")
	approve(e, web, d.UserCode, false)
	if r := approve(e, web, d.UserCode, true); r.Status != 404 {
		t.Fatalf("approve after deny: %d", r.Status)
	}
}

func TestDenyFlow(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()
	s := e.start("t")
	if r := approve(e, web, s.UserCode, false); r.Status != 200 {
		t.Fatalf("deny: %d %s", r.Status, r.Raw)
	}
	row, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	if row.GetString("status") != "denied" || row.GetString("user") != "" {
		t.Fatalf("denied row: status=%s user=%s", row.GetString("status"), row.GetString("user"))
	}
}

func TestSpoofedHostHeaderIgnored(t *testing.T) {
	e := newEnv(t)
	for _, host := range []string{"evil.example", "evil.example:8443", "localhost"} {
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/vandag/device/start", strings.NewReader(`{"device_name":"t"}`))
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Host", "evil.example")
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("Forwarded", "host=evil.example;proto=https")
		r := e.send(req)
		if r.Status != 200 {
			t.Fatalf("%d %s", r.Status, r.Raw)
		}
		if strings.Contains(r.Raw, "evil.example") || strings.Contains(r.Raw, "localhost") {
			t.Fatalf("response reflects Host: %s", r.Raw)
		}
		if !strings.HasPrefix(r.Body["verification_uri"].(string), webURL+"/link") ||
			!strings.HasPrefix(r.Body["verification_uri_complete"].(string), webURL+"/link?code=") {
			t.Fatalf("uris: %s", r.Raw)
		}
	}
}

func TestVerificationURIFallsBackToAppURL(t *testing.T) {
	e := newEnv(t)
	t.Setenv("VANDAG_WEB_URL", "") // env is read per request

	s := e.app.Settings()
	s.Meta.AppURL = "https://settings.example.test/"
	if err := e.app.Save(s); err != nil {
		t.Fatal(err)
	}
	st := e.start("t")
	if st.URI != "https://settings.example.test/link" || st.URIComplete != "https://settings.example.test/link?code="+st.UserCode {
		t.Fatalf("fallback uris: %q %q", st.URI, st.URIComplete)
	}

	// env wins over settings, and trailing slash is trimmed
	t.Setenv("VANDAG_WEB_URL", webURL+"/")
	if st := e.start("t"); st.URI != webURL+"/link" {
		t.Fatalf("env uri: %q", st.URI)
	}
}

func TestUserCodeNormalisation(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()

	// plant a row with a known code so we can feed odd spellings
	col, _ := e.app.FindCollectionByNameOrId(colName)
	mk := func(code string) {
		r := core.NewRecord(col)
		r.Set("device_code_hash", security.SHA256(code))
		r.Set("user_code", code)
		r.Set("device_name", "planted")
		r.Set("status", "pending")
		r.Set("expires_at", time.Now().Add(5*time.Minute).UTC().Format("2006-01-02 15:04:05.000Z"))
		if err := e.app.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	mk("WDJB-MJHT")

	for _, in := range []string{"wdjb mjht", "wdjb-mjht", "WDJBMJHT", "  wd jb--mj ht ", "WDJB-MJHT", "w d j b m j h t"} {
		r := e.do("GET", "/api/vandag/device/lookup?code="+strings.ReplaceAll(in, " ", "%20"), web, nil)
		if r.Status != 200 || r.Body["user_code"] != "WDJB-MJHT" {
			t.Fatalf("lookup %q: %d %s", in, r.Status, r.Raw)
		}
	}
	// approve normalises too
	if r := approve(e, web, "wdjb mjht", true); r.Status != 200 {
		t.Fatalf("approve normalised: %d %s", r.Status, r.Raw)
	}
	row, _ := e.app.FindFirstRecordByData(colName, "user_code", "WDJB-MJHT")
	if row.GetString("status") != "approved" {
		t.Fatal("normalised approve did not hit the row")
	}
	// vowels / out-of-alphabet chars are dropped, so this is only 6 chars: 404
	if r := e.do("GET", "/api/vandag/device/lookup?code=WDAB-MJHT", web, nil); r.Status != 404 {
		t.Fatalf("vowel input: %d", r.Status)
	}
}

func TestUserCodeCollisionRegenerates(t *testing.T) {
	e := newEnv(t)
	// Many starts: every user_code must be distinct (unique index would make
	// a missed collision a 500).
	seen := map[string]bool{}
	for i := 0; i < 60; i++ {
		s := e.start("t")
		if seen[s.UserCode] {
			t.Fatalf("duplicate user code %s", s.UserCode)
		}
		seen[s.UserCode] = true
	}
}

func TestTokenIsFreshAndWebTokenNeverExposed(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()
	s := e.start("t")

	var seen []string
	seen = append(seen, s.URI, s.URIComplete)
	lk := e.do("GET", "/api/vandag/device/lookup?code="+s.UserCode, web, nil)
	seen = append(seen, lk.Raw)
	ap := approve(e, web, s.UserCode, true)
	seen = append(seen, ap.Raw)
	e.unthrottle(s.UserCode)
	tk := e.poll(s.DeviceCode)
	if tk.Status != 200 {
		t.Fatalf("%d %s", tk.Status, tk.Raw)
	}
	// Only the token response carries a token, and it is a valid, server-minted
	// auth token for the approving user (refresh proves it).
	for _, r := range seen {
		if strings.Contains(r, web) {
			t.Fatalf("web token leaked into %q", r)
		}
	}
	// Only the user code (not device_code, not any token) appears in URLs.
	for _, u := range []string{s.URI, s.URIComplete} {
		if strings.Contains(u, s.DeviceCode) || strings.Contains(u, web) {
			t.Fatalf("secret in URL: %s", u)
		}
	}
	// The token response is the only place a token appears, and it is
	// accepted by auth-refresh (server-minted, valid).
	if rf := e.do("POST", "/api/collections/users/auth-refresh", tk.Body["token"].(string), nil); rf.Status != 200 {
		t.Fatalf("minted token rejected: %d", rf.Status)
	}
}

func TestUserCodeCannotBeExchangedForToken(t *testing.T) {
	e := newEnv(t)
	web := e.webLogin()
	s := e.start("t")
	approve(e, web, s.UserCode, true)
	e.unthrottle(s.UserCode)
	rec, _ := e.app.FindFirstRecordByData(colName, "user_code", s.UserCode)
	for _, guess := range []string{s.UserCode, strings.ReplaceAll(s.UserCode, "-", ""), rec.GetString("device_code_hash"), rec.Id} {
		e.expectErr(e.poll(guess), 400, "invalid_grant")
	}
	if e.rowCount() != 1 {
		t.Fatal("row should still be waiting for the real device_code")
	}
}

func TestRateLimitRuleAppliesToRoutes(t *testing.T) {
	e := newEnv(t)
	s := e.app.Settings()
	s.RateLimits.Enabled = true
	s.RateLimits.Rules = []core.RateLimitRule{
		{Label: "/api/vandag/device/start", MaxRequests: 2, Duration: 60},
	}
	if err := e.app.Save(s); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if r := e.do("POST", "/api/vandag/device/start", "", map[string]any{"device_name": "t"}); r.Status != 200 {
			t.Fatalf("req %d: %d", i, r.Status)
		}
	}
	if r := e.do("POST", "/api/vandag/device/start", "", map[string]any{"device_name": "t"}); r.Status != 429 {
		t.Fatalf("3rd start should be rate limited, got %d %s", r.Status, r.Raw)
	}
}
