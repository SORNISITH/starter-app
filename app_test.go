package main

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func testApp(t *testing.T) *app {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("SESSION_KEY", strings.Repeat("k", 32))
	t.Setenv("ADMIN_EMAILS", "root@example.com")
	t.Setenv("ADMIN_PASSWORD", "password1")
	a, err := newApp()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.close(t.Context()) })
	return a
}

type visitor struct {
	a       *app
	cookies map[string]*http.Cookie
}

func (v *visitor) do(method, path, kind string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, body)
	r.Header.Set("Content-Type", kind)
	for _, c := range v.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	v.a.router.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		v.cookies[c.Name] = c
	}
	return w
}

func (v *visitor) post(path string, form url.Values) *httptest.ResponseRecorder {
	return v.do("POST", path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
}

func (v *visitor) home() string { return v.do("GET", "/", "", nil).Body.String() }

func TestVisitorStory(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	a := testApp(t)
	ann, bob := &visitor{a, map[string]*http.Cookie{}}, &visitor{a, map[string]*http.Cookie{}}

	if w := ann.post("/api/register", url.Values{"email": {"ann@example.com"}, "username": {"ann"}, "password": {"password1"}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if err := a.auth.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	link := regexp.MustCompile(`/confirm\?token=([\w-]+)`).FindStringSubmatch(logs.String())
	if link == nil {
		t.Fatal("no confirm link in ", logs.String())
	}
	if w := ann.post("/api/confirm", url.Values{"token": {link[1]}, "password": {"password1"}}); w.Code != 303 {
		t.Fatal(w.Code, w.Body)
	}
	ann.post("/notes", url.Values{"text": {"<b>first</b>"}})
	page := ann.home()
	if !strings.Contains(page, "&lt;b&gt;first") || strings.Contains(page, "/admin/roles") {
		t.Fatal(page)
	}
	id := regexp.MustCompile(`/notes/(\w+)/delete`).FindStringSubmatch(page)[1]

	bob.post("/api/login", url.Values{"email": {"root@example.com"}, "password": {"password1"}})
	if page := bob.home(); strings.Contains(page, "first") || !strings.Contains(page, "/admin/roles") {
		t.Fatal(page)
	}
	bob.post("/notes/"+id+"/delete", nil)
	if !strings.Contains(ann.home(), "first") {
		t.Fatal("another user deleted the note")
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("file", "a.png")
	part.Write([]byte("\x89PNG\r\n\x1a\n" + strings.Repeat("a", 2<<20)))
	form.Close()
	if w := ann.do("POST", "/api/files", form.FormDataContentType(), &body); w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}

	if w := ann.do("PUT", "/api/users/me", "application/json", strings.NewReader(`{"phone":"012 345 678"}`)); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := ann.do("GET", "/api/users", "", nil); w.Code != 403 {
		t.Fatal("a normal user sees the list", w.Code)
	}
	if w := bob.do("GET", "/api/users", "", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "012 345 678") || strings.Count(w.Body.String(), `"id"`) != 2 {
		t.Fatal(w.Code, w.Body)
	}
	if w := ann.post("/api/account/delete", url.Values{"sure": {"DELETE"}, "current": {"password1"}}); w.Code != 303 {
		t.Fatal(w.Code, w.Body)
	}
	var left int
	if err := a.db.DB.QueryRow("SELECT (SELECT COUNT(*) FROM notes) + (SELECT COUNT(*) FROM nz_files) + (SELECT COUNT(*) FROM nz_user_details WHERE phone <> '')").Scan(&left); err != nil || left != 0 {
		t.Fatal("data left", left, err)
	}
	if files, _ := os.ReadDir(filepath.Join(a.dataDir, "uploads")); len(files) != 0 {
		t.Fatal("uploads left")
	}
	eve := &visitor{a, map[string]*http.Cookie{}}
	user, err := a.auth.AdminCreateUser(t.Context(), "eve@example.com", "eve", "password1")
	if err != nil {
		t.Fatal(err)
	}
	eve.post("/api/login", url.Values{"email": {"eve@example.com"}, "password": {"password1"}})
	eve.post("/notes", url.Values{"text": {"private"}})
	if w := bob.do("DELETE", "/api/perm/users/"+user.ID, "", nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if err := a.db.DB.QueryRow("SELECT COUNT(*) FROM notes").Scan(&left); err != nil || left != 0 {
		t.Fatal("an admin deleted the user, data left", left, err)
	}
	if w := ann.do("GET", "/healthz", "", nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestBackupCanBeOpened(t *testing.T) {
	a := testApp(t)
	dir := filepath.Join(a.dataDir, "backups")
	os.MkdirAll(dir, 0o700)
	for _, day := range []string{"01", "02", "03", "04", "05", "06", "07", "08"} {
		os.WriteFile(filepath.Join(dir, "app-202001"+day+"-000000.db"), nil, 0o600)
	}
	if err := a.backup(t.Context()); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(files) != keepBackups || !strings.Contains(files[0], "20200103") {
		t.Fatal(files)
	}
	db, err := sql.Open("sqlite", files[len(files)-1])
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var email string
	if err := db.QueryRow("SELECT email FROM auth_users").Scan(&email); err != nil || email != "root@example.com" {
		t.Fatal(email, err)
	}
}

func TestAlertsSendOneEmail(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	log := slog.New(newAlerts(slog.NewTextHandler(io.Discard, nil), nil))
	state := log.Handler().(alerts).state
	state.send = func(text string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, text)
		return errors.New("mail server down")
	}
	log.Info("fine")
	for range 3 {
		log.With("module", "x").Error("broken", "error", "disk full")
	}
	state.last = time.Now().Add(-alertPause)
	log.Error("again")
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(sent, "")
	if len(sent) != 2 || !strings.Contains(all, "disk full") || !strings.Contains(all, "last email: 2") {
		t.Fatal(sent)
	}
}

func TestPublicAddressNeedsEmail(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("SESSION_KEY", strings.Repeat("k", 32))
	t.Setenv("PUBLIC_BASE_URL", "https://app.example.com")
	if _, err := newApp(); err == nil || !strings.Contains(err.Error(), "SMTP_HOST") {
		t.Fatal(err)
	}
}
