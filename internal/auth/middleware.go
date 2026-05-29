package auth

import (
	"context"
	"net/http"
	"strings"
	"time"

	"llmproxy/internal/apierr"
)

type contextKey string

const APIKeyContextKey contextKey = "apiKey"

func APIKeyFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(APIKeyContextKey).(string); ok {
		return v
	}
	return ""
}

func ExtractAPIKey(h http.Header, customHeaders []string) string {
	headers := []string{"Authorization", "X-API-Key"}
	if len(customHeaders) > 0 {
		headers = customHeaders
	}

	for _, name := range headers {
		val := h.Get(name)
		if val == "" {
			continue
		}
		if name == "Authorization" {
			if len(val) > 7 && strings.HasPrefix(val, "Bearer ") {
				return strings.TrimSpace(val[7:])
			}
		} else {
			return val
		}
	}
	return ""
}

func Middleware(executor *Executor, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if executor.ShouldSkip(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		apiKey := ExtractAPIKey(r.Header, executor.GetHeaderNames())
		if apiKey == "" {
			apierr.WriteJSON(w, http.StatusUnauthorized, "MISSING_API_KEY", "缺少 API Key")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		result, err := executor.Execute(ctx, apiKey)
		if err != nil {
			apierr.WriteJSON(w, http.StatusInternalServerError, "AUTH_ERROR", "鉴权服务异常")
			return
		}

		if !result.Allow {
			apierr.WriteJSON(w, result.HTTPStatusCode(), result.StatusName, result.Message)
			return
		}

		r = r.WithContext(context.WithValue(r.Context(), APIKeyContextKey, apiKey))

		if result.Metadata != nil {
			if userID, ok := result.Metadata["user_id"].(string); ok {
				r.Header.Set("X-API-Key-UserID", userID)
			}
			if name, ok := result.Metadata["name"].(string); ok {
				r.Header.Set("X-API-Key-Name", name)
			}
		}

		next.ServeHTTP(w, r)
	})
}
