package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	appkit "github.com/SORNISITH/app-kit"
	authapi "github.com/SORNISITH/auth-api"
	dbconnector "github.com/SORNISITH/db-connector"
	"github.com/gin-gonic/gin"
)

//go:embed home.html
var homeHTML string

var homePage = template.Must(template.New("home").Parse(homeHTML))

// note [Private]: example feature, replace it with your own.
type note struct{ ID, Text string }

// mountNotes [Private]: creates the table and mounts the home page.
func (a *app) mountNotes(ctx context.Context) error {
	_, err := a.DB.DB.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS notes (id VARCHAR(40) PRIMARY KEY, owner_id VARCHAR(191) NOT NULL, text VARCHAR(1000) NOT NULL, created_at BIGINT NOT NULL)")
	if err != nil {
		return err
	}
	a.Router.GET("/", a.home)
	a.Router.POST("/notes", a.Auth.RequireAuth(), a.addNote)
	a.Router.POST("/notes/:id/delete", a.Auth.RequireAuth(), a.deleteNote)
	return nil
}

// home [Route]: GET /
func (a *app) home(c *gin.Context) {
	view := gin.H{"App": a.Name, "Theme": a.theme, "FilesPage": a.filesPage, "PayPage": a.payPage}
	if user, ok := a.Auth.CurrentUser(c); ok {
		notes, err := a.notes(c.Request.Context(), user.ID)
		if err != nil {
			a.fail(c, "list notes", err)
			return
		}
		view["User"], view["Notes"], view["Admin"], view["Pay"] = user, notes, a.Perms.IsRoot(user.ID), appkit.EnvOr("STRIPE_PRICE", "") != ""
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	if err := homePage.Execute(c.Writer, view); err != nil {
		slog.Error("home page", "error", err)
	}
}

// addNote [Route]: POST /notes
func (a *app) addNote(c *gin.Context) {
	user, _ := authapi.CurrentUser(c)
	text := strings.TrimSpace(c.PostForm("text"))
	if text == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 1000 {
		c.String(http.StatusBadRequest, "Write 1 to 1000 characters.")
		return
	}
	_, err := a.DB.DB.ExecContext(c.Request.Context(), a.sql("INSERT INTO notes (id, owner_id, text, created_at) VALUES (?, ?, ?, ?)"), rand.Text(), user.ID, text, time.Now().UnixMilli())
	if err != nil {
		a.fail(c, "save note", err)
		return
	}
	c.Redirect(http.StatusSeeOther, "/")
}

// deleteNote [Route]: POST /notes/:id/delete
func (a *app) deleteNote(c *gin.Context) {
	user, _ := authapi.CurrentUser(c)
	if _, err := a.DB.DB.ExecContext(c.Request.Context(), a.sql("DELETE FROM notes WHERE id = ? AND owner_id = ?"), c.Param("id"), user.ID); err != nil {
		a.fail(c, "delete note", err)
		return
	}
	c.Redirect(http.StatusSeeOther, "/")
}

// notes [Private]: returns the newest 100 notes of a user.
func (a *app) notes(ctx context.Context, ownerID string) ([]note, error) {
	rows, err := a.DB.DB.QueryContext(ctx, a.sql("SELECT id, text FROM notes WHERE owner_id = ? ORDER BY created_at DESC LIMIT 100"), ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var notes []note
	for rows.Next() {
		var n note
		if err := rows.Scan(&n.ID, &n.Text); err != nil {
			return nil, err
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

// deleteNotes [Private]: deletes every note of a user.
func (a *app) deleteNotes(ctx context.Context, ownerID string) error {
	_, err := a.DB.DB.ExecContext(ctx, a.sql("DELETE FROM notes WHERE owner_id = ?"), ownerID)
	return err
}

// sql [Private]: sets the placeholders of the database.
func (a *app) sql(query string) string {
	if a.DB.Dialect != dbconnector.PostgreSQL {
		return query
	}
	var out strings.Builder
	n := '0'
	for _, r := range query {
		if r == '?' {
			n++
			out.WriteString("$" + string(n))
			continue
		}
		out.WriteRune(r)
	}
	return out.String()
}

// fail [Private]: logs the error and answers 500.
func (a *app) fail(c *gin.Context, action string, err error) {
	slog.Error(action, "error", err)
	c.String(http.StatusInternalServerError, "Something went wrong. Please try again.")
}
