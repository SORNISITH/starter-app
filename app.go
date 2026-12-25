package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	"github.com/SORNISITH/auth-api/database/sqlstore"
	"github.com/SORNISITH/auth-api/notify"
	authperm "github.com/SORNISITH/auth-perm"
	authpermui "github.com/SORNISITH/auth-perm-ui"
	authui "github.com/SORNISITH/auth-ui"
	dbconnector "github.com/SORNISITH/db-connector"
	errorui "github.com/SORNISITH/error-ui"
	fileapi "github.com/SORNISITH/file-api"
	fileui "github.com/SORNISITH/file-ui"
	guardapi "github.com/SORNISITH/guard-api"
	jobapi "github.com/SORNISITH/job-api"
	mailapi "github.com/SORNISITH/mail-api"
	payapi "github.com/SORNISITH/pay-api"
	payui "github.com/SORNISITH/pay-ui"
	userapi "github.com/SORNISITH/user-api"
	"github.com/gin-gonic/gin"
)

const maxBody = 1 << 20

// app [Private]: the connected modules.
type app struct {
	name    string
	dataDir string
	theme   string // "light" or "dark", for the pages outside auth-ui
	router  *gin.Engine
	db      *dbconnector.Connector
	auth    *authapi.Module
	perms   *authperm.Module
	files   *fileapi.Module
	users   *userapi.Module
	pay     *payapi.Module // nil without STRIPE_KEY
	jobs    *jobapi.Module
}

// newApp [Private]: reads the settings and connects every module.
func newApp() (*app, error) {
	a := &app{name: envOr("APP_NAME", "My app"), dataDir: envOr("DATA_DIR", "./data"), theme: "light"}
	if envOr("THEME", "") == "dark" {
		a.theme = "dark"
	}
	auth, err := authapi.ConfigFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w (see .env.example)", err)
	}
	if auth.PublicBaseURL == "" {
		auth.PublicBaseURL = "http://localhost:8080"
	}

	mail, err := newMail(strings.HasPrefix(auth.PublicBaseURL, "https://"))
	if err != nil {
		return nil, err
	}
	if to := envOr("ALERT_EMAIL", ""); to != "" {
		slog.SetDefault(slog.New(newAlerts(slog.NewTextHandler(os.Stderr, nil), func(text string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return mail.Send(ctx, mailapi.Message{To: to, Subject: a.name + ": error", Text: text})
		})))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config := dbconnector.ConfigFromEnv()
	if config.Dialect == dbconnector.SQLite && config.DSN == "" {
		config.DSN = filepath.Join(a.dataDir, "app.db")
	}
	if a.db, err = dbconnector.Open(ctx, config); err != nil {
		return nil, err
	}
	if err := a.connect(ctx, auth, mail); err != nil {
		_ = a.db.Close()
		return nil, err
	}
	return a, nil
}

// connect [Private]: starts the modules and mounts the routes.
func (a *app) connect(ctx context.Context, auth authapi.Config, mail *mailapi.Module) error {
	dialect := string(a.db.Dialect)
	if err := a.newRouter(); err != nil {
		return err
	}
	if err := errorui.New(errorui.Config{Router: a.router, Brand: a.name}).Init(); err != nil {
		return err
	}

	auth.Router = a.router
	auth.Database = sqlstore.New(sqlstore.Config{DB: a.db.DB, Dialect: sqlstore.Dialect(a.db.Dialect)})
	auth.UI = authui.New(authui.Config{Style: authui.Style{Theme: envOr("THEME", "light"), Scale: 1}})
	auth.ResetNotifier, auth.ConfirmNotifier = authMail{mail}, authMail{mail}
	auth.EnableAccount, auth.EnablePasskeys = true, true
	auth.OnDelete = a.deleteUserData
	auth.OnLogin = func(c *gin.Context, user authapi.User) {
		// An empty row, so the owner sees every user in the list.
		if err := a.users.Ensure(c.Request.Context(), user.ID); err != nil {
			slog.Error("user details", "error", err)
		}
	}
	a.auth = authapi.New(auth)
	if err := a.auth.Init(); err != nil {
		return err
	}
	if err := a.createAdmin(ctx, auth.AdminEmails); err != nil {
		return err
	}

	a.perms = authperm.New(authperm.Config{
		Router: a.router, Auth: a.auth, DB: a.db.DB, Dialect: a.db.Dialect, VerifyUsers: true,
		Roles: authperm.StandardRoles(), DefaultRole: authperm.RoleUser, Admins: auth.AdminEmails, AdminRole: authperm.RoleRoot,
		UI: authpermui.New(authpermui.Config{Prefix: "/admin/roles", Theme: a.theme, Scale: 1}),
	})
	if err := a.perms.InitContext(ctx); err != nil {
		return err
	}

	a.files = fileapi.New(fileapi.Config{Router: a.router, Auth: a.auth, DB: a.db.DB, Dialect: dialect, Store: fileapi.Disk{Dir: filepath.Join(a.dataDir, "uploads")},
		UI: fileui.New(fileui.Config{Prefix: "/files", Theme: a.theme, Scale: 1})})
	if err := a.files.Init(); err != nil {
		return err
	}
	a.users = userapi.New(userapi.Config{Router: a.router, Auth: a.auth, DB: a.db.DB, Dialect: dialect, Admin: a.perms.Require("users", "manage")})
	if err := a.users.Init(); err != nil {
		return err
	}

	if price := envOr("STRIPE_PRICE", ""); price != "" {
		a.pay = payapi.New(payapi.Config{
			Router: a.router, Auth: a.auth, DB: a.db.DB, Dialect: dialect, Provider: payapi.StripeFromEnv(), ReturnURL: auth.PublicBaseURL + "/billing",
			UI:       payui.New(payui.Config{Prefix: "/billing", Theme: a.theme, Scale: 1}),
			Products: map[string]payapi.Product{"pro": {Price: price, Subscription: true, Title: "Pro", PriceText: envOr("STRIPE_PRICE_TEXT", ""), Features: []string{"Write here what people get"}}},
		})
		if err := a.pay.Init(); err != nil {
			return err
		}
	}

	if err := a.mountNotes(ctx); err != nil {
		return err
	}

	a.jobs = jobapi.New(jobapi.Config{DB: a.db.DB, Dialect: dialect})
	if a.db.Dialect == dbconnector.SQLite {
		a.jobs.Every("backup", 24*time.Hour, a.backup)
	}
	return a.jobs.Init()
}

// newRouter [Private]: creates the router with logs, limits and the health check.
func (a *app) newRouter() error {
	a.router = gin.New()
	if err := a.router.SetTrustedProxies(envList("TRUSTED_PROXIES")); err != nil {
		return fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	a.router.Use(gin.LoggerWithFormatter(func(p gin.LogFormatterParams) string {
		// Without the query, it can hold a secret link.
		return fmt.Sprintf("%s %d %s %s %s\n", p.TimeStamp.Format(time.RFC3339), p.StatusCode, p.Latency, p.Method, p.Request.URL.Path)
	}), gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, err any) {
		slog.Error("panic", "path", c.FullPath(), "error", err, "stack", string(debug.Stack()))
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	// Phones share one address.
	if err := guardapi.New(guardapi.Config{Router: a.router, PerMinute: 1500, Burst: 500,
		MaxBody: maxBody, Uploads: []string{"/api/files"}, BlockAfter: 300, OnBlock: func(_ *gin.Context, key string) { slog.Warn("visitor blocked for 10 minutes", "visitor", key) }}).Init(); err != nil {
		return err
	}
	a.router.GET("/healthz", func(c *gin.Context) {
		if err := a.db.Ping(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return nil
}

// createAdmin [Private]: creates the first admin account from ADMIN_PASSWORD.
func (a *app) createAdmin(ctx context.Context, admins []string) error {
	password := os.Getenv("ADMIN_PASSWORD")
	if len(admins) == 0 || password == "" {
		return nil
	}
	_, err := a.auth.Database.FindUserByEmail(ctx, strings.ToLower(admins[0]))
	if errors.Is(err, authapi.ErrUserNotFound) {
		_, err = a.auth.AdminCreateUser(ctx, admins[0], "admin", password)
	}
	if err != nil {
		return fmt.Errorf("create the admin account: %w", err)
	}
	return nil
}

// deleteUserData [Private]: deletes the data of a user before the account is deleted.
func (a *app) deleteUserData(ctx context.Context, user authapi.User) error {
	if a.pay != nil {
		payments, err := a.pay.Payments(ctx, user.ID)
		if err != nil {
			return err
		}
		for _, payment := range payments {
			if payment.Product == "pro" && payment.Status != payapi.Ended {
				return authapi.DeleteRefused("Cancel the subscription first.")
			}
		}
	}
	files, err := a.files.List(ctx, user.ID)
	if err != nil {
		return err
	}
	for _, file := range files {
		if err := a.files.Delete(ctx, file.ID); err != nil {
			return err
		}
	}
	return errors.Join(a.users.Delete(ctx, user.ID), a.deleteNotes(ctx, user.ID))
}

// close [Private]: waits for open work and closes the database.
func (a *app) close(ctx context.Context) error {
	return errors.Join(a.jobs.Close(ctx), a.auth.Close(ctx), a.db.Close())
}

// newMail [Private]: creates the email sender; without SMTP_HOST emails only go to the log.
func newMail(public bool) (*mailapi.Module, error) {
	config := mailapi.ConfigFromEnv()
	if config.Host == "" {
		if public {
			return nil, errors.New("SMTP_HOST is required for a public https address: sign-up sends a confirm link")
		}
		config.Sender = mailapi.LogSender{}
	}
	mail := mailapi.New(config)
	return mail, mail.Init()
}

// authMail [Private]: sends the emails of auth-api.
type authMail struct{ mail *mailapi.Module }

// SendPasswordReset [Public]: sends the reset link.
func (m authMail) SendPasswordReset(ctx context.Context, msg authapi.PasswordResetMessage) error {
	return m.mail.Send(ctx, mailapi.Message{To: msg.Email, Subject: "Reset your password", Text: notify.ResetText(msg)})
}

// SendEmailConfirm [Public]: sends the confirm link.
func (m authMail) SendEmailConfirm(ctx context.Context, msg authapi.EmailConfirmMessage) error {
	return m.mail.Send(ctx, mailapi.Message{To: msg.Email, Subject: "Confirm your email", Text: notify.ConfirmText(msg)})
}
