package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/ogursan/invest-platform/internal/storage"
)

func (h *Handler) serveMatching(w http.ResponseWriter, r *http.Request) bool {
	var route, id, allow string
	switch {
	case r.URL.Path == "/api/events":
		route, allow = "events", "GET"
	case r.URL.Path == "/api/problems":
		route, allow = "problems", "GET, POST"
	case strings.HasPrefix(r.URL.Path, "/api/problems/"):
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/problems/"), "/")
		if parts[0] == "" {
			return false
		}
		id = parts[0]
		switch {
		case len(parts) == 1:
			route, allow = "problem", "GET"
		case len(parts) == 2 && parts[1] == "solutions":
			route, allow = "solutions", "GET, POST"
		case len(parts) == 2 && parts[1] == "matches":
			route, allow = "matches", "POST"
		default:
			return false
		}
	default:
		return false
	}
	if !strings.Contains(", "+allow+", ", ", "+r.Method+", ") {
		w.Header().Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Метод не поддерживается")
		return true
	}
	actor, _ := CurrentUser(r.Context())
	allowed := actor.Role != "investor" || route == "events"
	if r.Method == http.MethodPost {
		requiredRole := map[string]string{"problems": "region", "solutions": "technologist", "matches": "expert"}[route]
		allowed = actor.Role == requiredRole
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "Роль не допускается к операции")
		return true
	}
	var result any
	var err error
	status := http.StatusOK
	if r.Method == http.MethodPost {
		fields := []string{"title", "description"}
		if route == "matches" {
			fields = []string{"solution_id"}
		}
		input, ok := decodeStrings(w, r, fields)
		if !ok {
			return true
		}
		status = http.StatusCreated
		switch route {
		case "problems":
			result, err = h.store.CreateProblem(r.Context(), actor, input["title"], input["description"])
		case "solutions":
			result, err = h.store.CreateSolution(r.Context(), actor, id, input["title"], input["description"])
		case "matches":
			result, err = h.store.CreateMatch(r.Context(), actor, id, input["solution_id"])
		}
	} else {
		switch route {
		case "problems":
			items, queryErr := h.store.Problems(r.Context(), actor)
			result, err = map[string]any{"items": items}, queryErr
		case "problem":
			result, err = h.store.Problem(r.Context(), actor, id)
		case "solutions":
			items, queryErr := h.store.Solutions(r.Context(), actor, id)
			result, err = map[string]any{"items": items}, queryErr
		case "events":
			audit, queryErr := h.store.Events(r.Context(), actor, r.URL.Query().Get("problem_id"), r.URL.Query().Get("pool_id"))
			items := make([]any, 0, len(audit))
			for _, event := range audit {
				item, projectionErr := projectEvent(actor, event)
				if projectionErr != nil {
					queryErr = projectionErr
					break
				}
				items = append(items, item)
			}
			result, err = map[string]any{"items": items}, queryErr
		}
	}
	if err != nil {
		operationError(w, err)
	} else {
		writeJSON(w, status, result)
	}
	return true
}

// Read the entire bounded body first, so oversize input is consistently 413,
// including trailing whitespace after an otherwise valid JSON value.
func decodeStrings(w http.ResponseWriter, r *http.Request, fields []string) (map[string]string, bool) {
	raw, ok := decodeObject(w, r, fields)
	if !ok {
		return nil, false
	}
	return validateStrings(w, raw, fields)
}

func decodeObject(w http.ResponseWriter, r *http.Request, fields []string) (map[string]json.RawMessage, bool) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Требуется Content-Type: application/json")
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		var oversized *http.MaxBytesError
		if errors.As(err, &oversized) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Тело превышает 64 KiB")
		} else {
			writeError(w, http.StatusBadRequest, "invalid_json", "Не удалось прочитать JSON")
		}
		return nil, false
	}
	var raw map[string]json.RawMessage
	if !utf8.Valid(body) || json.Unmarshal(body, &raw) != nil || raw == nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "Требуется один JSON-объект")
		return nil, false
	}
	allowed := make(map[string]bool, len(fields))
	for _, field := range fields {
		allowed[field] = true
	}
	for field := range raw {
		if !allowed[field] {
			writeError(w, http.StatusBadRequest, "invalid_json", "Неизвестное поле JSON")
			return nil, false
		}
	}
	return raw, true
}

func validateStrings(w http.ResponseWriter, raw map[string]json.RawMessage, fields []string) (map[string]string, bool) {
	result := make(map[string]string, len(fields))
	for _, field := range fields {
		value, exists := raw[field]
		if !exists || string(value) == "null" {
			writeError(w, http.StatusBadRequest, "validation_error", "Обязательное поле не заполнено: "+field)
			return nil, false
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json", "Поле должно быть строкой: "+field)
			return nil, false
		}
		text = strings.TrimSpace(text)
		length := utf8.RuneCountInString(text)
		if length == 0 || (field == "title" && length > 200) || (field == "description" && length > 4000) {
			writeError(w, http.StatusBadRequest, "validation_error", "Недопустимая длина поля: "+field)
			return nil, false
		}
		result[field] = text
	}
	return result, true
}

func operationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrForbidden):
		writeError(w, 403, "forbidden", "Роль не допускается к операции")
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, 404, "not_found", "Объект не найден")
	case errors.Is(err, storage.ErrProblemMatched):
		writeError(w, 409, "problem_already_matched", "Матч проблемы уже подтверждён")
	case errors.Is(err, storage.ErrSolutionMismatch):
		writeError(w, 409, "solution_problem_mismatch", "Решение относится к другой проблеме")
	case errors.Is(err, storage.ErrInvalidAmount):
		writeError(w, 400, "invalid_amount", "Требуется положительная целая сумма в виде строки в диапазоне int64")
	case errors.Is(err, storage.ErrIdempotencyKeyRequired):
		writeError(w, 400, "idempotency_key_required", "Требуется заголовок Idempotency-Key")
	case errors.Is(err, storage.ErrInvalidIdempotencyKey):
		writeError(w, 400, "invalid_idempotency_key", "Недопустимый ключ повтора")
	case errors.Is(err, storage.ErrMatchNotConfirmed):
		writeError(w, 409, "match_not_confirmed", "Матч не подтверждён")
	case errors.Is(err, storage.ErrPoolAlreadyExists):
		writeError(w, 409, "pool_already_exists", "Пул для матча уже существует")
	case errors.Is(err, storage.ErrPoolClosed):
		writeError(w, 409, "pool_closed", "Набор пула закрыт")
	case errors.Is(err, storage.ErrPoolTargetExceeded):
		writeError(w, 409, "pool_target_exceeded", "Взнос превышает свободный остаток пула")
	case errors.Is(err, storage.ErrPoolNotFunded):
		writeError(w, 409, "pool_not_funded", "Пул ещё не набран")
	case errors.Is(err, storage.ErrAmountOverflow):
		writeError(w, 409, "amount_overflow", "Накопленная сумма превышает диапазон int64")
	case errors.Is(err, storage.ErrIdempotencyConflict):
		writeError(w, 409, "idempotency_conflict", "Ключ уже использован с другой суммой")
	case storage.IsUnavailable(err):
		unavailable(w, err)
	default:
		slog.Error("domain operation failed", "error", err)
		writeError(w, 500, "internal_error", "Внутренняя ошибка сервиса")
	}
}
