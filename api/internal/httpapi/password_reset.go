package httpapi

import (
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"newsChat/api/internal/auth"
)

func resetFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrResetCode):
		writeJSON(w, 400, map[string]string{"error": "invalid_reset_code"})
	case errors.Is(err, auth.ErrResetCooldown):
		w.Header().Set("Retry-After", "60")
		writeJSON(w, 429, map[string]string{"error": "reset_cooldown"})
	case errors.Is(err, auth.ErrMailUnavailable):
		log.Printf("Password reset mail: %v", err)
		writeJSON(w, 503, map[string]string{"error": "mail_unavailable"})
	default:
		authFailure(w, err)
	}
}
func (h *authHandlers) requestPasswordReset(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Email string `json:"email"`
	}
	if !readAuthJSON(w, r, &input) {
		return
	}
	email, ok := normalizedEmail(input.Email)
	if !ok {
		writeJSON(w, 400, map[string]string{"error": "invalid_email"})
		return
	}
	token, err := h.service.RequestPasswordReset(r.Context(), email, auth.MailerFromEnv())
	if err != nil {
		resetFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"challenge": token, "expires_in": 300, "retry_after": 60})
}
func (h *authHandlers) verifyPasswordReset(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Challenge string `json:"challenge"`
		Code      string `json:"code"`
	}
	if !readAuthJSON(w, r, &input) {
		return
	}
	grant, err := h.service.VerifyPasswordReset(r.Context(), input.Challenge, input.Code)
	if err != nil {
		resetFailure(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"grant": grant})
}
func (h *authHandlers) completePasswordReset(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Challenge string `json:"challenge"`
		Grant     string `json:"grant"`
		Password  string `json:"password"`
	}
	if !readAuthJSON(w, r, &input) {
		return
	}
	if !validPassword(input.Password) {
		writeJSON(w, 400, map[string]string{"error": "invalid_password"})
		return
	}
	if err := h.service.CompletePasswordReset(r.Context(), input.Challenge, input.Grant, input.Password); err != nil {
		resetFailure(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", HttpOnly: true, Secure: os.Getenv("COOKIE_SECURE") == "true", SameSite: http.SameSiteLaxMode, MaxAge: -1, Expires: time.Unix(1, 0)})
	w.WriteHeader(http.StatusNoContent)
}
