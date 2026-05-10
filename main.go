package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

type config struct {
	addr     string
	host     string
	port     string
	user     string
	password string
	database string
}

type app struct {
	db *sql.DB
}

type task struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type comment struct {
	ID      int64   `json:"id"`
	Author  string  `json:"author"`
	Email   string  `json:"email,omitempty"`
	Content string  `json:"content"`
	Time    string  `json:"time"`
	Replies []reply `json:"replies"`
}

type reply struct {
	Author  string `json:"author"`
	Content string `json:"content"`
	Time    string `json:"time"`
}

func main() {
	cfg := loadConfig()

	db, err := openDatabase(cfg)
	if err != nil {
		log.Fatalf("database connection failed: %v", err)
	}
	defer db.Close()

	if err := migrate(context.Background(), db); err != nil {
		log.Fatalf("database migration failed: %v", err)
	}

	a := &app{db: db}
	mux := http.NewServeMux()
	a.routes(mux)

	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           cors(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Printf("MaxWebBack listening on %s", cfg.addr)
	log.Fatal(server.ListenAndServe())
}

func loadConfig() config {
	return config{
		addr:     env("MAXWEB_ADDR", ":8080"),
		host:     mustEnv("MYSQL_HOST"),
		port:     env("MYSQL_PORT", "3306"),
		user:     mustEnv("MYSQL_USER"),
		password: mustEnv("MYSQL_PASSWORD"),
		database: mustEnv("MYSQL_DATABASE"),
	}
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func mustEnv(key string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		log.Fatalf("%s is required", key)
	}
	return value
}

func openDatabase(cfg config) (*sql.DB, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=true&loc=Local&timeout=10s",
		cfg.user, cfg.password, cfg.host, cfg.port, cfg.database)
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS tasks (
			id BIGINT PRIMARY KEY AUTO_INCREMENT,
			name VARCHAR(255) NOT NULL,
			description TEXT NOT NULL,
			status VARCHAR(32) NOT NULL DEFAULT 'pending',
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
			INDEX idx_tasks_status (status)
		) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS comments (
			id BIGINT PRIMARY KEY AUTO_INCREMENT,
			parent_id BIGINT NULL,
			author VARCHAR(120) NOT NULL,
			email VARCHAR(255) NOT NULL DEFAULT '',
			content TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			INDEX idx_comments_parent (parent_id),
			CONSTRAINT fk_comments_parent FOREIGN KEY (parent_id) REFERENCES comments(id) ON DELETE CASCADE
		) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`,
		`CREATE TABLE IF NOT EXISTS bookmark_store (
			id TINYINT PRIMARY KEY,
			data JSON NOT NULL,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
		) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`,
		`INSERT IGNORE INTO bookmark_store (id, data) VALUES (1, JSON_OBJECT())`,
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", a.health)
	mux.HandleFunc("GET /api/tasks", a.getTasks)
	mux.HandleFunc("POST /api/tasks", a.createTask)
	mux.HandleFunc("PATCH /api/tasks/status", a.updateTaskStatus)
	mux.HandleFunc("POST /api/tasks/status", a.updateTaskStatus)
	mux.HandleFunc("DELETE /api/tasks", a.deleteTask)
	mux.HandleFunc("POST /api/tasks/delete", a.deleteTask)
	mux.HandleFunc("GET /api/comments", a.getComments)
	mux.HandleFunc("POST /api/comments", a.createComment)
	mux.HandleFunc("GET /api/bookmarks", a.getBookmarks)
	mux.HandleFunc("POST /api/bookmarks", a.saveBookmarks)
}

func (a *app) health(w http.ResponseWriter, r *http.Request) {
	if err := a.db.PingContext(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (a *app) getTasks(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, name, description, status, created_at, updated_at FROM tasks ORDER BY updated_at DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	tasks := make([]task, 0)
	for rows.Next() {
		var item task
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&item.ID, &item.Name, &item.Description, &item.Status, &createdAt, &updatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		item.CreatedAt = formatTime(createdAt)
		item.UpdatedAt = formatTime(updatedAt)
		tasks = append(tasks, item)
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (a *app) createTask(w http.ResponseWriter, r *http.Request) {
	values, err := readValues(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	name := strings.TrimSpace(values["name"])
	description := strings.TrimSpace(values["description"])
	if name == "" || description == "" {
		writeError(w, http.StatusBadRequest, errors.New("name and description are required"))
		return
	}

	result, err := a.db.ExecContext(r.Context(), `INSERT INTO tasks (name, description, status) VALUES (?, ?, 'pending')`, name, description)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	id, _ := result.LastInsertId()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "status": "success", "id": id})
}

func (a *app) updateTaskStatus(w http.ResponseWriter, r *http.Request) {
	values, err := readValues(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	id := firstNonEmpty(values["task_id"], values["id"])
	status := strings.TrimSpace(values["status"])
	if id == "" || !validStatus(status) {
		writeError(w, http.StatusBadRequest, errors.New("valid task_id and status are required"))
		return
	}

	result, err := a.db.ExecContext(r.Context(), `UPDATE tasks SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	affected, _ := result.RowsAffected()
	writeJSON(w, http.StatusOK, map[string]any{"success": affected > 0, "status": "success", "affected": affected})
}

func (a *app) deleteTask(w http.ResponseWriter, r *http.Request) {
	values, err := readValues(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	id := firstNonEmpty(values["task_id"], values["id"])
	if id == "" {
		writeError(w, http.StatusBadRequest, errors.New("task_id is required"))
		return
	}
	result, err := a.db.ExecContext(r.Context(), `DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	affected, _ := result.RowsAffected()
	writeJSON(w, http.StatusOK, map[string]any{"success": affected > 0, "status": "success", "affected": affected})
}

func (a *app) getComments(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, parent_id, author, email, content, created_at FROM comments ORDER BY created_at ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	defer rows.Close()

	parents := make([]comment, 0)
	repliesByParent := make(map[int64][]reply)
	for rows.Next() {
		var id int64
		var parentID sql.NullInt64
		var author, email, content string
		var createdAt time.Time
		if err := rows.Scan(&id, &parentID, &author, &email, &content, &createdAt); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if parentID.Valid {
			repliesByParent[parentID.Int64] = append(repliesByParent[parentID.Int64], reply{
				Author:  author,
				Content: content,
				Time:    formatTime(createdAt),
			})
			continue
		}
		parents = append(parents, comment{
			ID:      id,
			Author:  author,
			Email:   email,
			Content: content,
			Time:    formatTime(createdAt),
			Replies: []reply{},
		})
	}
	for i := range parents {
		if replies := repliesByParent[parents[i].ID]; replies != nil {
			parents[i].Replies = replies
		}
	}
	writeJSON(w, http.StatusOK, parents)
}

func (a *app) createComment(w http.ResponseWriter, r *http.Request) {
	values, err := readValues(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	author := strings.TrimSpace(values["nickname"])
	email := strings.TrimSpace(values["email"])
	content := strings.TrimSpace(values["content"])
	messageID := strings.TrimSpace(values["message_id"])
	if author == "" || content == "" {
		writeError(w, http.StatusBadRequest, errors.New("nickname and content are required"))
		return
	}

	var parent any
	if messageID != "" {
		id, err := strconv.ParseInt(messageID, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("message_id must be numeric"))
			return
		}
		parent = id
	} else {
		parent = nil
	}

	result, err := a.db.ExecContext(r.Context(), `INSERT INTO comments (parent_id, author, email, content) VALUES (?, ?, ?, ?)`, parent, author, email, content)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	id, _ := result.LastInsertId()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "status": "success", "id": id})
}

func (a *app) getBookmarks(w http.ResponseWriter, r *http.Request) {
	var raw []byte
	if err := a.db.QueryRowContext(r.Context(), `SELECT data FROM bookmark_store WHERE id = 1`).Scan(&raw); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (a *app) saveBookmarks(w http.ResponseWriter, r *http.Request) {
	var payload json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !json.Valid(payload) {
		writeError(w, http.StatusBadRequest, errors.New("invalid bookmark json"))
		return
	}
	_, err := a.db.ExecContext(r.Context(), `INSERT INTO bookmark_store (id, data) VALUES (1, CAST(? AS JSON)) ON DUPLICATE KEY UPDATE data = CAST(? AS JSON)`, string(payload), string(payload))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "status": "success"})
}

func readValues(r *http.Request) (map[string]string, error) {
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		var values map[string]any
		if err := json.NewDecoder(r.Body).Decode(&values); err != nil {
			return nil, err
		}
		out := make(map[string]string, len(values))
		for key, value := range values {
			out[key] = fmt.Sprint(value)
		}
		return out, nil
	}

	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(r.Form))
	for key := range r.Form {
		out[key] = r.Form.Get(key)
	}
	return out, nil
}

func validStatus(status string) bool {
	return status == "pending" || status == "in-progress" || status == "completed"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func formatTime(value time.Time) string {
	return value.Local().Format("2006-01-02 15:04:05")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"success": false, "status": "error", "message": err.Error()})
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		} else {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
