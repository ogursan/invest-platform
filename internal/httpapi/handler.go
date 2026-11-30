package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/ogursan/invest-platform/internal/storage"
	"github.com/ogursan/invest-platform/internal/webui"
)

type userKey struct{}

// CurrentUser returns the identity loaded from the database by authentication.
func CurrentUser(ctx context.Context) (storage.User, bool) {
	user, ok := ctx.Value(userKey{}).(storage.User)
	return user, ok
}

type Handler struct {
	store *storage.Store
	ui    http.Handler
}

func New(store *storage.Store) http.Handler {
	return &Handler{store: store, ui: webui.New()}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	uiPath := r.URL.Path == "/" || r.URL.Path == "/assets/cabinet.js" || r.URL.Path == "/assets/cabinet.css"
	public := r.Method == http.MethodGet && (r.URL.Path == "/healthz" || r.URL.Path == "/api/users" || uiPath)
	if !public {
		id, role := r.Header.Get("X-User-Id"), r.Header.Get("X-Role")
		if id == "" || role == "" {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Укажите пользователя и роль")
			return
		}
		user, err := h.store.User(r.Context(), id)
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Неизвестный пользователь")
			return
		}
		if err != nil {
			unavailable(w, err)
			return
		}
		if user.Role != role {
			writeError(w, http.StatusForbidden, "role_mismatch", "Роль не соответствует пользователю")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), userKey{}, user))
	}
	switch r.URL.Path {
	case "/healthz", "/api/users", "/api/me", "/", "/assets/cabinet.js", "/assets/cabinet.css":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Метод не поддерживается")
			return
		}
	default:
		if h.serveMatching(w, r) || h.serveFunding(w, r) {
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "Маршрут не найден")
		return
	}
	switch r.URL.Path {
	case "/", "/assets/cabinet.js", "/assets/cabinet.css":
		h.ui.ServeHTTP(w, r)
	case "/healthz":
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if err := h.store.Ping(ctx); err != nil {
			unavailable(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "/api/users":
		users, err := h.store.Users(r.Context())
		if err != nil {
			unavailable(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Items []storage.User `json:"items"`
		}{Items: users})
	case "/api/me":
		user, _ := CurrentUser(r.Context())
		writeJSON(w, http.StatusOK, user)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("write HTTP response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

func unavailable(w http.ResponseWriter, err error) {
	slog.Error("database request failed", "error", err)
	writeError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "База данных временно недоступна")
}
