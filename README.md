# starter-app: A Go app ready for your idea

A small app with login, passkeys, email check, account page, roles, file uploads, background jobs, error alerts and payments already connected. Copy it, replace the notes example with your own feature, and put it online with one command.

## Configuration

```bash
git clone https://github.com/SORNISITH/starter-app my-app && cd my-app
rm -rf .git && git init
grep -v '^replace ' go.mod > go.tmp && mv go.tmp go.mod && go mod tidy # download the modules
cp .env.example .env # set SESSION_KEY, ADMIN_EMAILS, ADMIN_PASSWORD
go run .             # http://localhost:8080
```

### Config

| Variable | Purpose | Default |
| --- | --- | --- |
| `SESSION_KEY` | 32+ random characters | required |
| `APP_NAME` | name on the pages and in emails | `My app` |
| `TZ` | time of your country, for dates in emails and on invoices | `Asia/Phnom_Penh` |
| `ADMIN_EMAILS` / `ADMIN_PASSWORD` | first admin account | none |
| `DOMAIN` | your domain, used by `compose.yml` | required online |
| `SMTP_*` | email server | log only; required online |
| `ALERT_EMAIL` | gets app errors | off |
| `PHONE_LOGIN` / `HUMAN_CHECK` | `true` = login by phone number, free with `TELEGRAM_BOT_TOKEN` / task for the browser before sign-up | off / on when online |
| `WHATSAPP_*` `TELEGRAM_GATEWAY_TOKEN` | paid codes for the phone login | off |
| `STRIPE_KEY` `STRIPE_WEBHOOK_SECRET` `STRIPE_PRICE` `STRIPE_PRICE_TEXT` | payments; without a price: no `/billing`, but a deleted account still ends its subscription | off |
| `GOOGLE_*` `TELEGRAM_*` | login buttons | off |
| `DATABASE_URL` | PostgreSQL or MySQL | SQLite in `DATA_DIR` |
| `DATA_DIR` | database, uploads, backups | `./data` |
| `THEME` | login pages; `dark` makes every page dark | `light` |

## Custom

| File | Change |
| --- | --- |
| `notes.go` `home.html` | your own feature and pages |
| `app.config` | titles, addresses, limits of the modules: open http://localhost:8080/settings-dev, save, start the app again |
| `go run . settings` | shows every setting for `app.config`, its value now and what it does |
| `go run . check` | says what is wrong in `app.config` and missing in `.env` before you go online |
| `app.go` | which modules, and what they are connected to |
| `deleteUserData` in `app.go` | delete the data of your feature too |

```go
a.Router.GET("/orders", a.Auth.RequireAuth(), a.listOrders)                       // signed in
a.Router.POST("/products", a.Perms.Require("products", "create"), a.addProduct)   // role
a.Router.GET("/report", a.Auth.RequireAuth(), a.pay.Require("pro"), a.report)     // paid, needs STRIPE_PRICE
```

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` | `/` | home page |
| `POST` | `/notes` `/notes/:id/delete` | example feature |
| `GET` | `/login` `/register` `/confirm` `/forget` `/reset` `/account` | account pages |
| `GET` | `/files` `/billing` | uploads; plans and payments |
| `GET` | `/admin/roles` | users and roles, admin only |
| `GET` `PUT` | `/api/users/me` | details of the user: name, phone, photo; own fields in `app.go` |
| `GET` | `/api/users` | all users, owner only |
| `*` | `/api/files` `/api/pay/*` | uploads, payments |
| `GET` | `/healthz` | `200`, or `503` when the database is down |

## Put it online

- A server with Docker, ports 80 and 443 open.
- A domain that points to the server.
- `.env` with `DOMAIN`, `SESSION_KEY`, `SMTP_*`.

```bash
go mod vendor # the modules go into the image
docker compose up -d --build # HTTPS certificate comes by itself
docker compose logs -f app
```

## Backup

- SQLite: a copy every 24 hours in `backups`, the newest 7 stay.
- Without `BACKUP_S3_*` the copies are only on the same server: download them, for example every week.
- Copy of the backups in another place: set `BACKUP_S3_*` and `BACKUP_PASSWORD` in `.env`. Read a copy: `openssl enc -d -aes-256-cbc -pbkdf2 -pass env:BACKUP_PASSWORD -in x.db.gz.enc -out x.db.gz`.
- PostgreSQL or MySQL: use the backup of your database provider.

```bash
docker compose cp app:/data ./my-backup # database, backups and uploads
```

Restore a copy, change the file name in the second line:

```bash
docker compose stop app
docker run --rm --volumes-from "$(docker compose ps -aq app)" alpine sh -c \
  'cd /data && cp backups/app-20260101-000000.db app.db && rm -f app.db-wal app.db-shm && chown 65532:65532 app.db'
docker compose start app
```

## Limits

- Without the other modules next to this folder: `sed -i '/=> \.\.\//d' go.mod && go mod tidy`, then Go downloads the released versions.
- Accounts from `ADMIN_EMAILS` cannot be deleted or change email in the account page.
- One server. For more servers use PostgreSQL and your own `fileapi.Store`.
- Alerts come from the app itself: use an uptime service on `/healthz` to know when the server is down.
- Write your own privacy and terms pages before you open the app.

## License

| Use | Allowed |
| --- | --- |
| Learning, testing, private projects, schools, charities | yes: [PolyForm Noncommercial 1.0.0](LICENSE) |
| Selling it, or using it for a business | only with a paid license: open an issue at <https://github.com/SORNISITH/starter-app/issues> |

- The modules from `github.com/SORNISITH` in `go.mod` keep their own license.
