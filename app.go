package main

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"strings"
	"time"

	appkit "github.com/SORNISITH/app-kit"
	authapi "github.com/SORNISITH/auth-api"
	fileapi "github.com/SORNISITH/file-api"
	fileui "github.com/SORNISITH/file-ui"
	payapi "github.com/SORNISITH/pay-api"
	payui "github.com/SORNISITH/pay-ui"
	settingsapi "github.com/SORNISITH/settings-api"
	userapi "github.com/SORNISITH/user-api"
	"github.com/gin-gonic/gin"
)

//go:embed app.config
var settingsFile []byte

// app [Private]: the connected modules.
type app struct {
	*appkit.Kit
	theme              string // "light" or "dark", for the pages outside auth-ui
	filesPage, payPage string // addresses for the menu
	files              *fileapi.Module
	users              *userapi.Module
	pay                *payapi.Module // nil without STRIPE_KEY and STRIPE_PRICE
}

// newApp [Private]: connects every module, settings come from .env.
func newApp() (*app, error) {
	a := &app{}
	a.theme = "light"
	if appkit.EnvOr("THEME", "") == "dark" {
		a.theme = "dark"
	}
	var err error
	if a.Kit, err = appkit.New(appkit.Config{
		Name: "My app", OnDelete: a.deleteUserData,
		OnLogin: func(c *gin.Context, user authapi.User) {
			// An empty row, so the owner sees every user in the list.
			if err := a.users.Ensure(c.Request.Context(), user.ID); err != nil {
				slog.Error("user details", "error", err)
			}
		},
	}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := a.connect(ctx); err != nil {
		return nil, errors.Join(err, a.Close(ctx))
	}
	return a, nil
}

// connect [Private]: starts the modules of this app and mounts their routes.
func (a *app) connect(ctx context.Context) error {
	db, dialect := a.DB.DB, string(a.DB.Dialect)
	// app.config and /settings-dev change every value below that is not a connection
	settings := settingsapi.New(settingsapi.Config{Router: a.Router, Built: settingsFile, Dev: strings.HasPrefix(a.URL, "http://localhost")})
	filesUI := fileui.Config{Prefix: "/files", Theme: a.theme, Scale: 1}
	files := fileapi.Config{Router: a.Router, Auth: a.Auth, DB: db, Dialect: dialect, Store: a.Store}
	users := userapi.Config{Router: a.Router, Auth: a.Auth, DB: db, Dialect: dialect, Admin: a.Perms.Require("users", "manage")}
	payUI := payui.Config{Prefix: "/billing", Theme: a.theme, Scale: 1}
	if err := errors.Join(settings.Read("file-ui", &filesUI), settings.Read("file-api", &files), settings.Read("user-api", &users), settings.Read("pay-ui", &payUI), settings.Init()); err != nil {
		return err
	}
	if files.Prefix != "" {
		return errors.New("app.config: the address of file-api also needs appkit.Config{Uploads} in app.go")
	}
	a.filesPage, a.payPage = filesUI.Prefix, payUI.Prefix
	files.UI = fileui.New(filesUI)
	a.files = fileapi.New(files)
	if err := a.files.Init(); err != nil {
		return err
	}
	a.users = userapi.New(users)
	if err := a.users.Init(); err != nil {
		return err
	}

	// Also without STRIPE_PRICE: old subscriptions still end with their account.
	if price := appkit.EnvOr("STRIPE_PRICE", ""); price != "" || payapi.StripeFromEnv().Check() == nil {
		products := map[string]payapi.Product{}
		if price != "" {
			products["pro"] = payapi.Product{Price: price, Subscription: true, Title: "Pro", PriceText: appkit.EnvOr("STRIPE_PRICE_TEXT", ""), Features: []string{"Write here what people get"}}
		}
		a.pay = payapi.New(payapi.Config{
			Router: a.Router, Auth: a.Auth, DB: db, Dialect: dialect, Provider: payapi.StripeFromEnv(), ReturnURL: a.URL + payUI.Prefix,
			UI:       payui.New(payUI),
			Products: products, DisableUI: price == "",
		})
		if err := a.pay.Init(); err != nil {
			return err
		}
	}

	if err := a.mountNotes(ctx); err != nil {
		return err
	}
	return a.Start(a.files)
}

// deleteUserData [Private]: stops the subscription and deletes the data of a user before the account is deleted.
func (a *app) deleteUserData(ctx context.Context, user authapi.User) error {
	if a.pay != nil { // first, so nobody pays for a deleted account
		if err := a.pay.DeleteUser(ctx, user.ID); err != nil {
			return err
		}
	}
	return errors.Join(a.files.DeleteUser(ctx, user.ID), a.users.Delete(ctx, user.ID), a.deleteNotes(ctx, user.ID))
}
