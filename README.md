# MaxWebBack

Go backend for `MyHomeWebSite`.

## Run

```powershell
$env:MYSQL_HOST="<your-mysql-host>"
$env:MYSQL_USER="<your-mysql-user>"
$env:MYSQL_PASSWORD="<your-mysql-password>"
$env:MYSQL_DATABASE="<your-mysql-database>"
& 'C:\Soft\nessarysoft\golang\go\bin\go.exe' run .
```

The service listens on `:8080` by default. Override with `MAXWEB_ADDR`.

## APIs

- `GET /api/health`
- `GET /api/tasks`
- `POST /api/tasks`
- `PATCH /api/tasks/status`
- `DELETE /api/tasks`
- `GET /api/comments`
- `POST /api/comments`
- `GET /api/bookmarks`
- `POST /api/bookmarks`

The frontend calls these endpoints through `/api/...`; PHP API paths are not used.
