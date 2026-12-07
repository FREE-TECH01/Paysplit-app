package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/FREE-TECH01/Paysplit-app/internal/auth"
)

// authRoutes registers registration, verification, session, and profile
// endpoints. It is called only when an auth store and JWT secret are
// configured; the walking-skeleton router without them keeps serving the
// operations endpoints.
func (a *api) authRoutes(router chi.Router) {
	router.Route("/auth", func(r chi.Router) {
		r.Use(a.limitAuth)
		r.Post("/register", a.handleRegister)
		r.Post("/verify-email", a.handleVerify)
		r.Post("/resend-verification", a.handleResend)
		r.Post("/login", a.handleLogin)
		r.Post("/refresh", a.handleRefresh)
		r.Post("/forgot-password", a.handleForgotPassword)
		r.Post("/reset-password", a.handleResetPassword)
		r.With(a.authenticate).Post("/logout", a.handleLogout)
		r.With(a.authenticate).Post("/password", a.handleChangePassword)
	})

	router.Route("/me", func(r chi.Router) {
		r.Use(a.authenticate)
		r.Get("/", a.handleMe)
		r.Patch("/", a.handlePatchMe)
		r.Post("/export", a.handleExport)
	})
}

type authContext struct {
	user    *auth.User
	session *auth.Session
}

type authContextKey struct{}

// authenticate rejects requests without a valid bearer access token bound to
// an active session.
func (a *api) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
			return
		}
		claims, err := auth.ParseAccessToken(a.jwtSecret, token)
		if err != nil {
			WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
			return
		}
		if claims.Role != auth.RoleUser {
			// An admin-scoped token must not become a User session.
			WriteError(w, r, a.logger, Forbidden("This route is for User accounts."))
			return
		}
		session, err := a.store.FindSession(r.Context(), claims.SessionID)
		if err != nil || session.UserID != claims.Subject {
			WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
			return
		}
		user, err := a.store.GetUserByID(r.Context(), session.UserID)
		if err != nil {
			WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
			return
		}
		if user.Role == auth.RoleAdmin {
			WriteError(w, r, a.logger, Forbidden("This route is for User accounts."))
			return
		}
		ctx := context.WithValue(r.Context(), authContextKey{}, authContext{user: user, session: session})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if header == "" {
		return ""
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func authFromContext(ctx context.Context) (authContext, bool) {
	authCtx, ok := ctx.Value(authContextKey{}).(authContext)
	return authCtx, ok && authCtx.user != nil && authCtx.session != nil
}

func userPayload(user *auth.User) map[string]any {
	var verifiedAt any
	if user.EmailVerifiedAt != nil {
		verifiedAt = user.EmailVerifiedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"id":                user.ID,
		"first_name":        user.FirstName,
		"last_name":         user.LastName,
		"email":             user.Email,
		"email_verified_at": verifiedAt,
		"created_at":        user.CreatedAt.UTC().Format(time.RFC3339),
		"updated_at":        user.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		WriteError(w, r, nil, Validation("The request body is invalid."))
		return false
	}
	return true
}

// decodeOptionalBody accepts a request with no body, and rejects one that
// carries an unrecognized payload rather than ignoring it silently.
func decodeOptionalBody(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&struct{}{}); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		WriteError(w, r, nil, Validation("The request body is invalid."))
		return false
	}
	return true
}

type registerRequest struct {
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	Email           string `json:"email"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirm_password"`
}

func (a *api) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Password != req.ConfirmPassword {
		WriteError(w, r, a.logger, Validation("Password and confirm password do not match."))
		return
	}
	user, _, err := a.store.Register(r.Context(), req.FirstName, req.LastName, req.Email, req.Password)
	if err != nil {
		switch {
		case auth.IsConflict(err):
			WriteError(w, r, a.logger, Conflict("An account with this email already exists."))
		case auth.IsValidation(err):
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusCreated, map[string]any{"user": userPayload(user)})
}

type verifyRequest struct {
	Token string `json:"token"`
}

func (a *api) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req verifyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		WriteError(w, r, a.logger, Validation("A verification token is required."))
		return
	}
	user, err := a.store.VerifyEmail(r.Context(), req.Token)
	if err != nil {
		WriteError(w, r, a.logger, BadRequest("The verification link is invalid or has expired."))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": userPayload(user)})
}

type resendRequest struct {
	Email string `json:"email"`
}

// handleResend always responds 202 without revealing whether the email
// exists, so attackers cannot enumerate registered addresses.
func (a *api) handleResend(w http.ResponseWriter, r *http.Request) {
	var req resendRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Email) == "" {
		WriteError(w, r, a.logger, Validation("An email address is required."))
		return
	}
	// The result is intentionally ignored: the response is identical whether
	// or not the account exists, so registered addresses cannot be enumerated.
	_, _ = a.store.ResendVerification(r.Context(), req.Email)
	WriteJSON(w, http.StatusAccepted, map[string]any{
		"message": "If an unverified account exists for this email, a new verification email has been sent.",
	})
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (a *api) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		WriteError(w, r, a.logger, Validation("An email address and password are required."))
		return
	}
	session, user, refresh, err := a.store.Login(r.Context(), req.Email, req.Password)
	if err != nil || user.Role != auth.RoleUser {
		// The admin account signs in only through /admin/auth/login.
		WriteError(w, r, a.logger, Unauthorized("Invalid email or password."))
		return
	}
	access, err := auth.MintAccessToken(a.jwtSecret, user.ID, session.ID, auth.AccessTokenTTL)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    int(auth.AccessTokenTTL.Seconds()),
		"user":          userPayload(user),
	})
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

func (a *api) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.RefreshToken) == "" {
		WriteError(w, r, a.logger, Validation("A refresh token is required."))
		return
	}
	session, next, err := a.store.Refresh(r.Context(), req.RefreshToken)
	if err != nil {
		WriteError(w, r, a.logger, Unauthorized("The refresh token is invalid or has expired."))
		return
	}
	user, err := a.store.GetUserByID(r.Context(), session.UserID)
	if err != nil {
		WriteError(w, r, a.logger, Unauthorized("The refresh token is invalid or has expired."))
		return
	}
	access, err := auth.MintAccessTokenForRole(a.jwtSecret, user.ID, session.ID, user.Role, auth.AccessTokenTTL)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"refresh_token": next,
		"token_type":    "Bearer",
		"expires_in":    int(auth.AccessTokenTTL.Seconds()),
	})
}

func (a *api) handleLogout(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	if err := a.store.Logout(r.Context(), authCtx.session.ID); err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) handleMe(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": userPayload(authCtx.user)})
}

type patchMeRequest struct {
	FirstName *string `json:"first_name"`
	LastName  *string `json:"last_name"`
}

func (a *api) handlePatchMe(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req patchMeRequest
	if !decodeBody(w, r, &req) {
		return
	}
	first := authCtx.user.FirstName
	last := authCtx.user.LastName
	if req.FirstName != nil {
		first = *req.FirstName
	}
	if req.LastName != nil {
		last = *req.LastName
	}
	if req.FirstName == nil && req.LastName == nil {
		WriteError(w, r, a.logger, Validation("Nothing to update. Provide first_name and/or last_name."))
		return
	}
	updated, err := a.store.UpdateProfile(r.Context(), authCtx.user.ID, first, last)
	if err != nil {
		if auth.IsValidation(err) {
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
			return
		}
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": userPayload(updated)})
}

func validationMessage(err error) string {
	message := err.Error()
	if i := strings.Index(message, ": "); i >= 0 {
		if stripped := strings.TrimSpace(message[i+2:]); stripped != "" {
			return stripped
		}
	}
	return "The request is invalid."
}

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

// handleForgotPassword always responds 202 with the same message, whether or
// not the account exists, so registered addresses cannot be enumerated.
func (a *api) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req forgotPasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Email) == "" {
		WriteError(w, r, a.logger, Validation("An email address is required."))
		return
	}
	_, _ = a.store.RequestPasswordReset(r.Context(), req.Email)
	WriteJSON(w, http.StatusAccepted, map[string]any{
		"message": "If an account exists for this email, a password reset email has been sent.",
	})
}

type resetPasswordRequest struct {
	Token           string `json:"token"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirm_password"`
}

func (a *api) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req resetPasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		WriteError(w, r, a.logger, Validation("A reset token is required."))
		return
	}
	if req.Password != req.ConfirmPassword {
		WriteError(w, r, a.logger, Validation("Password and confirm password do not match."))
		return
	}
	if err := a.store.ResetPassword(r.Context(), req.Token, req.Password); err != nil {
		if auth.IsValidation(err) {
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
			return
		}
		WriteError(w, r, a.logger, BadRequest("The reset link is invalid or has expired."))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"message": "Your password has been reset. All sessions were revoked; please log in again.",
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirm_password"`
}

func (a *api) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	var req changePasswordRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.CurrentPassword == "" {
		WriteError(w, r, a.logger, Validation("The current password is required."))
		return
	}
	if req.Password != req.ConfirmPassword {
		WriteError(w, r, a.logger, Validation("Password and confirm password do not match."))
		return
	}
	if err := a.store.ChangePassword(r.Context(), authCtx.user.ID, req.CurrentPassword, req.Password, authCtx.session.ID); err != nil {
		switch {
		case auth.IsInvalidCredentials(err):
			WriteError(w, r, a.logger, Unauthorized("The current password is incorrect."))
		case auth.IsValidation(err):
			WriteError(w, r, a.logger, Validation(validationMessage(err)))
		default:
			WriteError(w, r, a.logger, Internal(err))
		}
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"message": "Your password has been changed. Other sessions were revoked.",
	})
}

func (a *api) handleExport(w http.ResponseWriter, r *http.Request) {
	authCtx, ok := authFromContext(r.Context())
	if !ok {
		WriteError(w, r, a.logger, Unauthorized("Authentication is required."))
		return
	}
	exported, err := a.store.ExportUser(r.Context(), authCtx.user.ID)
	if err != nil {
		WriteError(w, r, a.logger, Internal(err))
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"user": exported})
}
